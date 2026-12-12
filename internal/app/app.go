package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/ZaphireLiu/ntfy-notifier/internal/action"
	"github.com/ZaphireLiu/ntfy-notifier/internal/activate"
	"github.com/ZaphireLiu/ntfy-notifier/internal/config"
	"github.com/ZaphireLiu/ntfy-notifier/internal/luaengine"
	"github.com/ZaphireLiu/ntfy-notifier/internal/model"
	"github.com/ZaphireLiu/ntfy-notifier/internal/netwatch"
	"github.com/ZaphireLiu/ntfy-notifier/internal/notify"
	"github.com/ZaphireLiu/ntfy-notifier/internal/paths"
	"github.com/ZaphireLiu/ntfy-notifier/internal/router"
	"github.com/ZaphireLiu/ntfy-notifier/internal/store"
	"github.com/ZaphireLiu/ntfy-notifier/internal/subscribe"
)

// App wires config, storage, scripts, subscriptions and notifications together.
type App struct {
	cfgPath  string
	cfgDir   string
	iconPath string
	cfg      *config.Config
	log      *slog.Logger

	store      *store.Store
	pending    *activate.Pending
	exec       *action.Executor
	notifier   notify.Notifier
	player     notify.SoundPlayer
	engine     *luaengine.Engine
	router     *router.Router
	subs       []*subscribe.Subscriber
	limiter    *router.Limiter
	quiet      *config.QuietHours
	limits     map[string]int
	titles     map[string]string
	scriptDir  string
	scriptDirs map[string]string

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	statusMu  sync.Mutex
	status    subscribe.Status
	statusErr error
	lastMsg   map[string]time.Time

	warnMu sync.Mutex
	warned map[string]bool

	pausedUntil atomic.Int64

	stats    Stats
	recentMu sync.Mutex
	recent   []string
}

// Stats are monotonic counters exposed in the tray tooltip.
type Stats struct {
	Received   atomic.Int64
	Notified   atomic.Int64
	Suppressed atomic.Int64
	Dropped    atomic.Int64
	Paused     atomic.Int64
	Quiet      atomic.Int64
	Stale      atomic.Int64
	Errors     atomic.Int64
}

func New(cfgPath string, log *slog.Logger) (*App, error) {
	if log == nil {
		log = slog.Default()
	}
	st, err := store.Open(paths.StateFile())
	if err != nil {
		log.Warn("state load failed, starting empty", "err", err)
	}
	return newApp(cfgPath, log, st)
}

// NewForTest builds an App that reads state but never writes it. The one-shot
// --test-* commands use it so they can run while the tray instance owns
// state.json.
func NewForTest(cfgPath string, log *slog.Logger) (*App, error) {
	if log == nil {
		log = slog.Default()
	}
	st, err := store.OpenReadOnly(paths.StateFile())
	if err != nil {
		log.Warn("state load failed, starting empty", "err", err)
	}
	return newApp(cfgPath, log, st)
}

func newApp(cfgPath string, log *slog.Logger, st *store.Store) (*App, error) {
	if abs, err := filepath.Abs(cfgPath); err == nil {
		cfgPath = abs
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return nil, err
	}
	cfgDir := filepath.Dir(cfgPath)
	// An explicit relative script path is relative to the config file. Resolve
	// it before the engine captures the path, so relative icons and sounds are
	// looked up next to the script that actually runs.
	for i := range cfg.Topics {
		if s := strings.TrimSpace(cfg.Topics[i].Script); s != "" && !isAbsAssetPath(s) {
			cfg.Topics[i].Script = filepath.Join(cfgDir, s)
		}
	}
	scriptDir := cfg.ResolveScriptsDir(cfgPath)
	if scriptDir != "" {
		if err := os.MkdirAll(scriptDir, 0o755); err != nil {
			return nil, fmt.Errorf("scripts dir: %w", err)
		}
	}
	scriptDirs := make(map[string]string, len(cfg.Topics))
	for _, t := range cfg.Topics {
		scriptDirs[t.Name] = filepath.Dir(t.ScriptPath(scriptDir))
	}
	iconPath := cfg.App.Icon
	if iconPath != "" && !filepath.IsAbs(iconPath) {
		iconPath = filepath.Join(cfgDir, iconPath)
	}
	if cfg.Server.TLSCA != "" && !filepath.IsAbs(cfg.Server.TLSCA) {
		cfg.Server.TLSCA = filepath.Join(cfgDir, cfg.Server.TLSCA)
	}

	pending, err := activate.NewPending(paths.PendingDir(), cfg.Actions.PendingTTL.Std(), log)
	if err != nil {
		return nil, fmt.Errorf("pending dir: %w", err)
	}
	ex := action.New(cfg.Actions, log)
	ntf, err := notify.New(cfg.App.AppID, cfg.App.Name, log)
	if err != nil {
		return nil, fmt.Errorf("notifier: %w", err)
	}
	engine := luaengine.New(cfg.EnabledTopics(), scriptDir, cfg.Scripts.Timeout.Std(), st, log)
	quiet, err := config.ParseQuietHours(cfg.Notify.QuietHours)
	if err != nil {
		return nil, err
	}

	limits := make(map[string]int, len(cfg.Topics))
	titles := make(map[string]string, len(cfg.Topics))
	for _, t := range cfg.Topics {
		if t.MaxPerMin != nil {
			limits[t.Name] = *t.MaxPerMin
		} else {
			limits[t.Name] = cfg.Notify.MaxPerMin
		}
		titles[t.Name] = t.Title
	}

	a := &App{
		cfgPath:    cfgPath,
		cfgDir:     cfgDir,
		iconPath:   iconPath,
		cfg:        cfg,
		log:        log,
		store:      st,
		pending:    pending,
		exec:       ex,
		notifier:   ntf,
		player:     notify.NewSoundPlayer(log),
		engine:     engine,
		limiter:    router.NewLimiter(cfg.Notify.MaxPerMin),
		quiet:      quiet,
		limits:     limits,
		titles:     titles,
		scriptDir:  scriptDir,
		scriptDirs: scriptDirs,
		ctx:        context.Background(),
		lastMsg:    map[string]time.Time{},
	}
	return a, nil
}

// Start begins subscriptions and script watching.
func (a *App) Start(parent context.Context) error {
	a.ctx, a.cancel = context.WithCancel(parent)

	topics := make([]string, 0, len(a.cfg.Topics))
	maxAgeByTopic := make(map[string]time.Duration)
	for _, t := range a.cfg.EnabledTopics() {
		topics = append(topics, t.Name)
		if t.MaxMessageAge != nil {
			maxAgeByTopic[t.Name] = t.MaxMessageAge.Std()
		}
	}
	dedupe := router.NewDeduper(1000, 10*time.Minute)
	if a.store != nil {
		// A restart replays the last cached message because the cursor only
		// moves back a few seconds. Remember that message so the replay is
		// discarded instead of producing a duplicate toast.
		for _, t := range topics {
			if id := a.store.LastID(t); id != "" {
				dedupe.Seed(t + "/" + id)
			}
		}
	}
	a.router = router.New(a.ctx, topics, a.process, dedupe, 100)
	a.router.Start()

	if a.scriptDir != "" {
		if err := a.engine.StartWatcher(a.ctx, a.scriptDir); err != nil {
			a.log.Warn("script watcher disabled", "err", err)
		}
	}

	sub, err := subscribe.New(subscribe.Options{
		Server:          a.cfg.Server,
		Topics:          topics,
		State:           a.store,
		Logger:          a.log,
		OnMessage:       a.router.Dispatch,
		OnMessageDelete: a.dismissMessage,
		OnMessageClear:  a.dismissTopic,
		OnStatus:        a.onStatus,
		Watchdog:        a.cfg.Server.Watchdog.Std(),
		MaxAge:          a.cfg.Notify.MaxMessageAge.Std(),
		MaxAgeByTopic:   maxAgeByTopic,
		NetworkChange:   netwatch.Watch(a.ctx, netwatch.DefaultInterval),
		OnStale: func(m model.Message, age time.Duration) {
			a.stats.Stale.Add(1)
			a.log.Info("stale message dropped",
				"topic", m.Topic, "id", m.ID, "age", age.Truncate(time.Second))
		},
	})
	if err != nil {
		a.router.Close()
		return err
	}
	a.subs = append(a.subs, sub)
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		sub.Run(a.ctx)
	}()
	a.log.Info("started", "topics", topics, "mode", a.cfg.Server.Mode)
	return nil
}

func (a *App) Stop() {
	if a.cancel != nil {
		a.cancel()
	}
	a.wg.Wait()
	if a.router != nil {
		a.router.Close()
	}
	a.engine.Close()
	if a.store != nil {
		_ = a.store.Close()
	}
	if a.notifier != nil {
		_ = a.notifier.Close()
	}
}

// HandleMessage runs a message through the pipeline synchronously. It is used
// by --test-message and by tests.
func (a *App) HandleMessage(m model.Message) {
	a.process(m)
}

func (a *App) onStatus(st subscribe.Status, err error) {
	a.statusMu.Lock()
	prev := a.status
	a.status = st
	a.statusErr = err
	a.statusMu.Unlock()

	if st != prev {
		switch st {
		case subscribe.StatusConnected:
			a.log.Info("subscribed")
			a.addRecent("连接成功")
		case subscribe.StatusUnauthorized:
			a.log.Error("ntfy authentication failed", "err", err)
			a.addRecent("认证失败")
		case subscribe.StatusError:
			a.log.Warn("subscription error", "err", err)
		}
	}
}

func (a *App) process(m model.Message) {
	a.stats.Received.Add(1)
	now := time.Now()
	a.statusMu.Lock()
	a.lastMsg[m.Topic] = now
	a.statusMu.Unlock()

	if a.Paused() {
		a.stats.Paused.Add(1)
		return
	}

	spec, handled, err := a.engine.Handle(m.Topic, m)
	if err != nil {
		a.stats.Errors.Add(1)
		a.log.Warn("script error, falling back to default mapping", "topic", m.Topic, "id", m.ID, "err", err)
		a.addRecent(m.Topic + ": 脚本错误")
	}
	if handled && spec == nil {
		a.stats.Suppressed.Add(1)
		return
	}
	// An explicit silent from the script also opts out of the configured alert
	// sound; the default priority mapping does not.
	scriptSilent := handled && spec != nil && strings.EqualFold(spec.Sound, "silent")
	if !handled {
		spec = a.defaultSpec(m)
	}
	a.normalizeSpec(spec, m)
	n := a.buildNotification(spec)
	if n == nil {
		return
	}

	alertSound := a.alertSoundFor(spec, m.Topic)
	playAlert := alertSound != "" && !scriptSilent
	if playAlert {
		// The app plays the sound itself so that it survives Do Not Disturb.
		// Silence the toast to avoid a double sound when DND is off.
		n.Sound = "silent"
	}

	if a.quiet != nil && a.quiet.Contains(now) {
		if strings.EqualFold(a.cfg.Notify.QuietAction, "drop") {
			a.stats.Quiet.Add(1)
			return
		}
		n.Sound = "silent"
		playAlert = false
	}

	perMin, ok := a.limits[m.Topic]
	if !ok {
		perMin = a.cfg.Notify.MaxPerMin
	}
	if !a.limiter.Allow(m.Topic, perMin, now) {
		a.stats.Dropped.Add(1)
		a.log.Debug("rate limited", "topic", m.Topic)
		return
	}
	notifyErr := a.notifier.Notify(a.ctx, *n)
	if playAlert && a.player != nil {
		if err := a.player.Play(alertSound); err != nil {
			a.log.Warn("alert sound failed", "topic", m.Topic, "sound", alertSound, "err", err)
		}
	}
	if notifyErr != nil {
		a.stats.Errors.Add(1)
		return
	}
	a.stats.Notified.Add(1)
	a.addRecent(fmt.Sprintf("%s: %s", m.Topic, n.Title))
}

func (a *App) dismissMessage(m model.Message) {
	if m.Topic == "" || m.ID == "" {
		return
	}
	if err := a.notifier.Remove(notificationKey(m.ID), notificationKey(m.Topic)); err != nil {
		a.log.Debug("toast remove failed", "topic", m.Topic, "id", m.ID, "err", err)
	}
}

func (a *App) dismissTopic(m model.Message) {
	if m.Topic == "" {
		return
	}
	if err := a.notifier.RemoveGroup(notificationKey(m.Topic)); err != nil {
		a.log.Debug("toast group remove failed", "topic", m.Topic, "err", err)
	}
}

func (a *App) defaultSpec(m model.Message) *model.Spec {
	title := m.Title
	if strings.TrimSpace(title) == "" {
		title = a.titles[m.Topic]
	}
	if strings.TrimSpace(title) == "" {
		title = "[" + m.Topic + "]"
	}
	spec := &model.Spec{
		Title:    title,
		Body:     m.Message,
		Priority: m.Priority,
		Sound:    soundForPriority(m.Priority),
		Click:    m.Click,
	}
	for _, ra := range m.Actions {
		if !strings.EqualFold(ra.Action, "view") || ra.URL == "" {
			continue
		}
		label := ra.Label
		if label == "" {
			label = "打开"
		}
		spec.Buttons = append(spec.Buttons, model.Button{
			Label:  label,
			Action: model.Action{Type: model.ActionOpen, URL: ra.URL},
		})
		if len(spec.Buttons) >= 3 {
			break
		}
	}
	return spec
}

func (a *App) normalizeSpec(spec *model.Spec, m model.Message) {
	if spec.Priority <= 0 {
		spec.Priority = m.Priority
	}
	if spec.Priority <= 0 {
		spec.Priority = 3
	}
	if spec.Title == "" {
		spec.Title = m.Title
	}
	if spec.Title == "" {
		spec.Title = a.titles[m.Topic]
	}
	if spec.Title == "" {
		spec.Title = "[" + m.Topic + "]"
	}
	if spec.Body == "" {
		spec.Body = m.Message
	}
	if spec.Sound == "" {
		spec.Sound = soundForPriority(spec.Priority)
	}
	switch spec.Sound {
	case "default", "mail", "silent":
	default:
		spec.Sound = "default"
	}
	spec.Duration = resolveDuration(spec.Duration, a.cfg.DurationForTopic(m.Topic), spec.Priority)
	spec.Icon = a.resolveIconPath(spec.Icon, m.Topic)
	switch spec.IconCrop {
	case "", "circle":
		spec.IconCrop = ""
	case "none":
	default:
		a.warnOnce("icon_crop:"+m.Topic+":"+spec.IconCrop,
			"unknown script icon_crop, using default crop",
			"topic", m.Topic, "icon_crop", spec.IconCrop)
		spec.IconCrop = ""
	}
	if spec.Click != "" && a.exec.Validate(model.Action{Type: model.ActionOpen, URL: spec.Click}) != nil {
		spec.Click = ""
	}
	if spec.Tag == "" {
		spec.Tag = m.ID
	}
	if spec.Tag == "" {
		spec.Tag = "message"
	}
	if spec.Group == "" {
		spec.Group = m.Topic
	}
	spec.Tag = notificationKey(spec.Tag)
	spec.Group = notificationKey(spec.Group)
	spec.Title = strings.ReplaceAll(spec.Title, "]]>", "]] >")
	spec.Body = strings.ReplaceAll(spec.Body, "]]>", "]] >")
	spec.Title = truncateRunes(spec.Title, 120)
	spec.Body = truncateRunes(spec.Body, a.cfg.Notify.LongBodyLimit)
}

func (a *App) buildNotification(spec *model.Spec) *model.Notification {
	icon, iconCrop := a.pickIcon(spec.Icon, spec.IconCrop)
	n := &model.Notification{
		Title:    spec.Title,
		Body:     spec.Body,
		Sound:    spec.Sound,
		Duration: spec.Duration,
		Icon:     icon,
		IconCrop: iconCrop,
		Tag:      spec.Tag,
		Group:    spec.Group,
	}

	onClickLaunched := false
	if spec.OnClick != nil {
		if uri, ok := a.materialize(*spec.OnClick); ok {
			n.Launch = uri
			onClickLaunched = true
		}
	}
	if n.Launch == "" && spec.Click != "" {
		n.Launch = spec.Click
	}

	for _, b := range spec.Buttons {
		if len(n.Actions) >= 5 {
			break
		}
		uri, ok := a.materialize(b.Action)
		if !ok {
			continue
		}
		n.Actions = append(n.Actions, model.ToastAction{Label: b.Label, Launch: uri})
	}
	if onClickLaunched && spec.Click != "" && len(n.Actions) < 5 {
		n.Actions = append(n.Actions, model.ToastAction{Label: "打开链接", Launch: spec.Click})
	}
	if n.Title == "" && n.Body == "" {
		return nil
	}
	return n
}

// materialize turns an action into a launch URI. Open actions point directly at
// the URL; everything else goes through the pending store.
func (a *App) materialize(act model.Action) (string, bool) {
	if err := a.exec.Validate(act); err != nil {
		a.log.Warn("action rejected", "type", act.Type, "err", err)
		return "", false
	}
	if act.Type == model.ActionOpen {
		return act.URL, true
	}
	id, err := a.pending.Put(act)
	if err != nil {
		a.log.Warn("pending action write failed", "err", err)
		return "", false
	}
	return activate.URI(a.cfg.App.Scheme, id), true
}

// pickIcon returns the icon to display and the crop mode that applies to it.
// The script icon has already been resolved to an absolute path by
// normalizeSpec. The crop is only kept when the script icon is actually used;
// falling back to the app icon keeps the previous appearance.
func (a *App) pickIcon(specIcon, specCrop string) (string, string) {
	if specIcon != "" && fileExists(specIcon) {
		return specIcon, specCrop
	}
	if a.iconPath != "" && fileExists(a.iconPath) {
		return a.iconPath, ""
	}
	return "", ""
}

// resolveIconPath resolves a script icon against the script, scripts and config
// directories. An unknown icon falls back to the configured app icon.
func (a *App) resolveIconPath(icon, topic string) string {
	icon = strings.TrimSpace(icon)
	if icon == "" {
		return ""
	}
	path, ok := a.resolveAsset(icon, topic)
	if !ok {
		a.warnOnce("icon:"+topic+":"+icon,
			"script icon not found, falling back to app icon",
			"topic", topic, "icon", icon)
		return ""
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg":
	default:
		a.warnOnce("icon-ext:"+topic+":"+path,
			"script icon has an unusual extension; Windows may not display it",
			"topic", topic, "icon", path)
	}
	return path
}

// alertSoundFor picks the sound for one message: script state/direct value
// first, then the topic/global config fallback. An invalid script value falls
// back instead of silencing the notification.
func (a *App) alertSoundFor(spec *model.Spec, topic string) string {
	fallback := a.cfg.AlertSoundForTopic(topic)
	value := ""
	if spec != nil {
		value = strings.TrimSpace(spec.AlertSound)
	}
	if value == "" {
		return fallback
	}
	if mapped, ok := a.cfg.AlertSoundForKey(topic, value); ok {
		value = strings.TrimSpace(mapped)
	}
	if config.IsAlertSoundOff(value) {
		return ""
	}
	resolved, ok := a.resolveScriptAlertSound(value, topic)
	if !ok {
		return fallback
	}
	return resolved
}

func (a *App) resolveScriptAlertSound(sound, topic string) (string, bool) {
	sound = strings.TrimSpace(sound)
	if sound == "" || config.IsAlertSoundOff(sound) {
		return "", true
	}
	if config.IsAlertSoundName(sound) {
		return sound, true
	}
	path, ok := a.resolveAsset(sound, topic)
	if !ok {
		a.warnOnce("alert-sound:"+topic+":"+sound,
			"script alert sound not found, keeping the configured fallback",
			"topic", topic, "sound", sound)
		return "", false
	}
	if !strings.EqualFold(filepath.Ext(path), ".wav") {
		a.warnOnce("alert-sound-ext:"+topic+":"+path,
			"script alert sound must be a .wav file, keeping the configured fallback",
			"topic", topic, "sound", path)
		return "", false
	}
	return path, true
}

// resolveAsset resolves an icon/sound path. Absolute paths are used as-is;
// relative paths are tried against the script directory, the scripts directory
// and finally the config directory.
func (a *App) resolveAsset(name, topic string) (string, bool) {
	if isAbsAssetPath(name) {
		return name, fileExists(name)
	}
	seen := make(map[string]bool, 3)
	for _, dir := range []string{a.scriptDirFor(topic), a.scriptDir, a.cfgDir} {
		if dir == "" || seen[dir] {
			continue
		}
		seen[dir] = true
		path := filepath.Join(dir, name)
		if fileExists(path) {
			return path, true
		}
	}
	return "", false
}

func (a *App) scriptDirFor(topic string) string {
	if dir, ok := a.scriptDirs[topic]; ok {
		return dir
	}
	return a.scriptDir
}

func (a *App) warnOnce(key, msg string, args ...any) {
	a.warnMu.Lock()
	if a.warned == nil {
		a.warned = make(map[string]bool)
	}
	if a.warned[key] {
		a.warnMu.Unlock()
		return
	}
	a.warned[key] = true
	a.warnMu.Unlock()
	a.log.Warn(msg, args...)
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

// isAbsAssetPath accepts POSIX, Windows drive-letter and UNC paths so tests on
// Linux and the Windows build behave the same.
func isAbsAssetPath(p string) bool { return config.IsAbsoluteSoundPath(p) }

func (a *App) Pause(d time.Duration) {
	a.pausedUntil.Store(time.Now().Add(d).Unix())
	a.addRecent("暂停通知")
}

func (a *App) Resume() {
	a.pausedUntil.Store(0)
	a.addRecent("恢复通知")
}

func (a *App) Paused() bool {
	until := a.pausedUntil.Load()
	return until > time.Now().Unix()
}

func (a *App) ReloadScripts() {
	a.engine.ReloadAll()
	a.addRecent("已重载脚本")
}

func (a *App) StatusText() string {
	if a.Paused() {
		return "已暂停"
	}
	if len(a.engine.Errors()) > 0 {
		return "脚本错误"
	}
	a.statusMu.Lock()
	st := a.status
	a.statusMu.Unlock()
	switch st {
	case subscribe.StatusConnected:
		return "已连接"
	case subscribe.StatusConnecting:
		return "连接中…"
	case subscribe.StatusUnauthorized:
		return "认证失败"
	case subscribe.StatusError:
		return "重连中…"
	default:
		return "已停止"
	}
}

func (a *App) StatusDetail() string {
	a.statusMu.Lock()
	st := a.status
	serr := a.statusErr
	last := make(map[string]time.Time, len(a.lastMsg))
	for k, v := range a.lastMsg {
		last[k] = v
	}
	a.statusMu.Unlock()

	var b strings.Builder
	fmt.Fprintf(&b, "状态: %s", st)
	if serr != nil {
		fmt.Fprintf(&b, " (%v)", serr)
	}
	fmt.Fprintf(&b, "\n收到 %d / 通知 %d / 抑制 %d / 丢弃 %d / 过期 %d",
		a.stats.Received.Load(), a.stats.Notified.Load(), a.stats.Suppressed.Load(),
		a.stats.Dropped.Load(), a.stats.Stale.Load())

	keys := make([]string, 0, len(last))
	for k := range last {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "\n%s: %s 前", k, time.Since(last[k]).Truncate(time.Second))
	}
	errs := a.engine.Errors()
	if len(errs) > 0 {
		errKeys := make([]string, 0, len(errs))
		for k := range errs {
			errKeys = append(errKeys, k)
		}
		sort.Strings(errKeys)
		for _, k := range errKeys {
			fmt.Fprintf(&b, "\n%s: %s", k, errs[k])
		}
	}
	return b.String()
}

func (a *App) Recent() []string {
	a.recentMu.Lock()
	defer a.recentMu.Unlock()
	out := make([]string, len(a.recent))
	copy(out, a.recent)
	return out
}

func (a *App) addRecent(s string) {
	a.recentMu.Lock()
	defer a.recentMu.Unlock()
	a.recent = append(a.recent, s)
	if len(a.recent) > 8 {
		a.recent = a.recent[len(a.recent)-8:]
	}
}

func (a *App) Scheme() string         { return a.cfg.App.Scheme }
func (a *App) ConfigPath() string     { return a.cfgPath }
func (a *App) ConfigDir() string      { return a.cfgDir }
func (a *App) ScriptDir() string      { return a.scriptDir }
func (a *App) LogDir() string         { return filepath.Dir(paths.LogFile()) }
func (a *App) AutostartEnabled() bool { return a.cfg.App.Autostart }

// TestToast sends a toast whose body click copies a short test string.
func (a *App) TestToast() error {
	act := model.Action{Type: model.ActionCopy, Text: "ntfy-notifier test", Sensitive: true}
	id, err := a.pending.Put(act)
	if err != nil {
		return err
	}
	icon, _ := a.pickIcon("", "")
	n := model.Notification{
		Title:    a.cfg.App.Name,
		Body:     "测试通知：点击复制文本",
		Sound:    "default",
		Duration: resolveDuration("", a.cfg.Notify.Duration, 3),
		Icon:     icon,
		Launch:   activate.URI(a.cfg.App.Scheme, id),
		Tag:      "test-toast",
		Group:    "ntfy-test",
	}
	return a.notifier.Notify(a.ctx, n)
}

// notificationKey keeps Toast tags and groups within the 16-character limit
// used by older Windows 10 builds. Short ASCII keys stay readable; everything
// else is reduced to a stable 16-character SHA-256 prefix.
func notificationKey(s string) string {
	if s == "" {
		return "default"
	}
	if len(s) <= 16 && isSafeNotificationKey(s) {
		return s
	}
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

func isSafeNotificationKey(s string) bool {
	for _, r := range s {
		if r < 0x20 || r > 0x7e {
			return false
		}
	}
	return true
}

func truncateRunes(s string, limit int) string {
	if limit <= 0 || utf8.RuneCountInString(s) <= limit {
		return s
	}
	r := []rune(s)
	return string(r[:limit]) + "…"
}

func soundForPriority(p int) string {
	switch {
	case p <= 2:
		return "silent"
	case p == 4:
		return "mail"
	default:
		return "default"
	}
}

func durationForPriority(p int) string {
	if p >= 5 {
		return "long"
	}
	return "short"
}

// resolveDuration picks the toast duration. Precedence: the value returned by
// the Lua script, then config (topic override, then notify.duration), then the
// ntfy priority. Windows only understands short and long, so anything else
// degrades to short.
func resolveDuration(scriptValue, configured string, priority int) string {
	d := strings.ToLower(strings.TrimSpace(scriptValue))
	if d == "" {
		d = strings.ToLower(strings.TrimSpace(configured))
	}
	if d == "" {
		d = durationForPriority(priority)
	}
	if d != "long" {
		return "short"
	}
	return "long"
}
