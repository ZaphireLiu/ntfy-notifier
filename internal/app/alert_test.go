package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZaphireLiu/ntfy-notifier/internal/config"
	"github.com/ZaphireLiu/ntfy-notifier/internal/logx"
	"github.com/ZaphireLiu/ntfy-notifier/internal/luaengine"
	"github.com/ZaphireLiu/ntfy-notifier/internal/model"
	"github.com/ZaphireLiu/ntfy-notifier/internal/router"
)

type recordingNotifier struct {
	notified []model.Notification
}

func (r *recordingNotifier) Notify(_ context.Context, n model.Notification) error {
	r.notified = append(r.notified, n)
	return nil
}
func (r *recordingNotifier) Remove(string, string) error { return nil }
func (r *recordingNotifier) RemoveGroup(string) error    { return nil }
func (r *recordingNotifier) Close() error                { return nil }

type recordingPlayer struct {
	played []string
}

func (r *recordingPlayer) Play(sound string) error {
	r.played = append(r.played, sound)
	return nil
}

func alertTestConfig(alert string) *config.Config {
	return &config.Config{
		App: config.App{Name: "test", AppID: "com.example.test", Scheme: "ntfy-test"},
		Notify: config.Notify{
			MaxPerMin:     0,
			QuietAction:   "silent",
			LongBodyLimit: 300,
			AlertSound:    alert,
		},
		Scripts: config.Scripts{Dir: "scripts", Timeout: config.Duration(200 * time.Millisecond)},
		Topics:  []config.Topic{{Name: "alert-test"}},
	}
}

func newAlertTestApp(t *testing.T, cfg *config.Config) (*App, *recordingNotifier, *recordingPlayer) {
	t.Helper()
	ntf := &recordingNotifier{}
	pl := &recordingPlayer{}
	dir := t.TempDir()
	engine := luaengine.New(cfg.EnabledTopics(), dir, time.Second, nil, logx.Nop())
	t.Cleanup(engine.Close)
	a := &App{
		cfg:        cfg,
		log:        logx.Nop(),
		notifier:   ntf,
		player:     pl,
		engine:     engine,
		limiter:    router.NewLimiter(0),
		limits:     map[string]int{"alert-test": 0},
		titles:     map[string]string{},
		lastMsg:    map[string]time.Time{},
		ctx:        context.Background(),
		cfgDir:     dir,
		scriptDir:  dir,
		scriptDirs: map[string]string{"alert-test": dir},
	}
	return a, ntf, pl
}

func testMessage() model.Message {
	return model.Message{
		ID:       "1",
		Topic:    "alert-test",
		Message:  "hello",
		Priority: 3,
	}
}

func TestAlertSoundPlaysAndSilencesToast(t *testing.T) {
	cfg := alertTestConfig("reminder")
	a, ntf, pl := newAlertTestApp(t, cfg)

	a.HandleMessage(testMessage())

	if len(ntf.notified) != 1 {
		t.Fatalf("notified %d times, want 1", len(ntf.notified))
	}
	if ntf.notified[0].Sound != "silent" {
		t.Fatalf("toast sound = %q, want silent to avoid double sound", ntf.notified[0].Sound)
	}
	if len(pl.played) != 1 || pl.played[0] != "reminder" {
		t.Fatalf("played = %v, want [reminder]", pl.played)
	}
}

func TestAlertSoundDisabledKeepsToastSound(t *testing.T) {
	cfg := alertTestConfig("")
	a, ntf, pl := newAlertTestApp(t, cfg)

	a.HandleMessage(testMessage())

	if len(ntf.notified) != 1 {
		t.Fatalf("notified %d times, want 1", len(ntf.notified))
	}
	if ntf.notified[0].Sound != "default" {
		t.Fatalf("toast sound = %q, want default", ntf.notified[0].Sound)
	}
	if len(pl.played) != 0 {
		t.Fatalf("played = %v, want none", pl.played)
	}
}

func TestAlertSoundRespectsQuietHours(t *testing.T) {
	cfg := alertTestConfig("reminder")
	q, err := config.ParseQuietHours("00:00-23:59")
	if err != nil {
		t.Fatal(err)
	}
	a, ntf, pl := newAlertTestApp(t, cfg)
	a.quiet = q

	a.HandleMessage(testMessage())

	if len(pl.played) != 0 {
		t.Fatalf("played = %v, want none during quiet hours", pl.played)
	}
	if len(ntf.notified) != 1 || ntf.notified[0].Sound != "silent" {
		t.Fatalf("toast should be silent during quiet hours: %+v", ntf.notified)
	}
}

func TestAlertSoundRespectsScriptSilent(t *testing.T) {
	cfg := alertTestConfig("reminder")
	dir := t.TempDir()
	script := `function on_message(m) return { title = "t", body = "b", sound = "silent" } end`
	if err := os.WriteFile(filepath.Join(dir, "alert-test.lua"), []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	engine := luaengine.New(cfg.EnabledTopics(), dir, time.Second, nil, logx.Nop())
	t.Cleanup(engine.Close)

	a, ntf, pl := newAlertTestApp(t, cfg)
	a.engine = engine

	a.HandleMessage(testMessage())

	if len(pl.played) != 0 {
		t.Fatalf("played = %v, want none when the script returns silent", pl.played)
	}
	if len(ntf.notified) != 1 || ntf.notified[0].Sound != "silent" {
		t.Fatalf("toast should stay silent: %+v", ntf.notified)
	}
}

func writeAlertScript(t *testing.T, a *App, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(a.scriptDir, "alert-test.lua"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeAsset(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("test"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestScriptAlertSoundPathOverridesConfig(t *testing.T) {
	cfg := alertTestConfig("reminder")
	a, ntf, pl := newAlertTestApp(t, cfg)
	sound := filepath.Join(a.scriptDir, "assets", "done.wav")
	writeAsset(t, sound)
	writeAlertScript(t, a, `function on_message(m)
  return { title = "t", body = "b", alert_sound = "assets/done.wav" }
end`)

	a.HandleMessage(testMessage())

	if len(pl.played) != 1 || pl.played[0] != sound {
		t.Fatalf("played = %v, want [%s]", pl.played, sound)
	}
	if len(ntf.notified) != 1 || ntf.notified[0].Sound != "silent" {
		t.Fatalf("toast should be silent when the app plays a sound: %+v", ntf.notified)
	}
}

func TestScriptAlertSoundStateMapping(t *testing.T) {
	cfg := alertTestConfig("reminder")
	cfg.Topics[0].AlertSounds = map[string]string{"done": "mail"}
	a, ntf, pl := newAlertTestApp(t, cfg)
	writeAlertScript(t, a, `function on_message(m)
  return { title = "t", body = "b", alert_sound = "DONE" }
end`)

	a.HandleMessage(testMessage())

	if len(pl.played) != 1 || pl.played[0] != "mail" {
		t.Fatalf("played = %v, want [mail]", pl.played)
	}
	if len(ntf.notified) != 1 || ntf.notified[0].Sound != "silent" {
		t.Fatalf("toast should be silent: %+v", ntf.notified)
	}
}

func TestScriptAlertSoundName(t *testing.T) {
	cfg := alertTestConfig("reminder")
	a, ntf, pl := newAlertTestApp(t, cfg)
	writeAlertScript(t, a, `function on_message(m)
  return { title = "t", body = "b", alert_sound = "mail" }
end`)

	a.HandleMessage(testMessage())

	if len(pl.played) != 1 || pl.played[0] != "mail" {
		t.Fatalf("played = %v, want [mail]", pl.played)
	}
	if len(ntf.notified) != 1 || ntf.notified[0].Sound != "silent" {
		t.Fatalf("toast should be silent: %+v", ntf.notified)
	}
}

func TestScriptAlertSoundOffKeepsToastSound(t *testing.T) {
	cfg := alertTestConfig("reminder")
	cfg.Topics[0].AlertSounds = map[string]string{"idle": "off"}
	a, ntf, pl := newAlertTestApp(t, cfg)
	writeAlertScript(t, a, `function on_message(m)
  return { title = "t", body = "b", alert_sound = "idle" }
end`)

	a.HandleMessage(testMessage())

	if len(pl.played) != 0 {
		t.Fatalf("played = %v, want none", pl.played)
	}
	if len(ntf.notified) != 1 || ntf.notified[0].Sound != "default" {
		t.Fatalf("toast should keep its native sound: %+v", ntf.notified)
	}
}

func TestScriptAlertSoundMissingFallsBackToConfig(t *testing.T) {
	cfg := alertTestConfig("reminder")
	a, ntf, pl := newAlertTestApp(t, cfg)
	writeAlertScript(t, a, `function on_message(m)
  return { title = "t", body = "b", alert_sound = "assets/missing.wav" }
end`)

	a.HandleMessage(testMessage())

	if len(pl.played) != 1 || pl.played[0] != "reminder" {
		t.Fatalf("played = %v, want the configured fallback [reminder]", pl.played)
	}
	if len(ntf.notified) != 1 || ntf.notified[0].Sound != "silent" {
		t.Fatalf("toast should be silent: %+v", ntf.notified)
	}
}

func TestScriptIconRelativeAndCrop(t *testing.T) {
	cfg := alertTestConfig("")
	a, ntf, _ := newAlertTestApp(t, cfg)
	icon := filepath.Join(a.scriptDir, "assets", "done.png")
	writeAsset(t, icon)
	writeAlertScript(t, a, `function on_message(m)
  return { title = "t", body = "b", icon = "assets/done.png", icon_crop = "none" }
end`)

	a.HandleMessage(testMessage())

	if len(ntf.notified) != 1 {
		t.Fatalf("notified %d times, want 1", len(ntf.notified))
	}
	if got := ntf.notified[0].Icon; got != icon {
		t.Fatalf("icon = %q, want %q", got, icon)
	}
	if got := ntf.notified[0].IconCrop; got != "none" {
		t.Fatalf("icon crop = %q, want none", got)
	}
}

func TestScriptIconMissingFallsBackToAppIcon(t *testing.T) {
	cfg := alertTestConfig("")
	a, ntf, _ := newAlertTestApp(t, cfg)
	appIcon := filepath.Join(a.cfgDir, "app.png")
	writeAsset(t, appIcon)
	a.iconPath = appIcon
	writeAlertScript(t, a, `function on_message(m)
  return { title = "t", body = "b", icon = "assets/missing.png", icon_crop = "none" }
end`)

	a.HandleMessage(testMessage())

	if len(ntf.notified) != 1 {
		t.Fatalf("notified %d times, want 1", len(ntf.notified))
	}
	if got := ntf.notified[0].Icon; got != appIcon {
		t.Fatalf("icon = %q, want app icon %q", got, appIcon)
	}
	if got := ntf.notified[0].IconCrop; got != "" {
		t.Fatalf("fallback icon should keep the default crop, got %q", got)
	}
}

func TestScriptIconCropUnknownUsesDefault(t *testing.T) {
	cfg := alertTestConfig("")
	a, ntf, _ := newAlertTestApp(t, cfg)
	icon := filepath.Join(a.scriptDir, "assets", "done.png")
	writeAsset(t, icon)
	writeAlertScript(t, a, `function on_message(m)
  return { title = "t", body = "b", icon = "assets/done.png", icon_crop = "square" }
end`)

	a.HandleMessage(testMessage())

	if len(ntf.notified) != 1 {
		t.Fatalf("notified %d times, want 1", len(ntf.notified))
	}
	if got := ntf.notified[0].IconCrop; got != "" {
		t.Fatalf("unknown crop = %q, want default", got)
	}
}
