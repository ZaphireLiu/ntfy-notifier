package config

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Duration is a time.Duration that unmarshals from TOML strings like "200ms".
type Duration time.Duration

func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

func (d Duration) MarshalText() ([]byte, error) {
	return []byte(time.Duration(d).String()), nil
}

func (d Duration) Std() time.Duration { return time.Duration(d) }

// Config is the root of config.toml.
type Config struct {
	App     App     `toml:"app"`
	Server  Server  `toml:"server"`
	Notify  Notify  `toml:"notify"`
	Actions Actions `toml:"actions"`
	Scripts Scripts `toml:"scripts"`
	Topics  []Topic `toml:"topic"`
}

type App struct {
	Name      string `toml:"name"`
	AppID     string `toml:"app_id"`
	Scheme    string `toml:"scheme"`
	Autostart bool   `toml:"autostart"`
	Icon      string `toml:"icon"`
}

type Server struct {
	BaseURL            string   `toml:"base_url"`
	Token              string   `toml:"token"`
	Username           string   `toml:"username"`
	Password           string   `toml:"password"`
	TLSCA              string   `toml:"tls_ca"`
	InsecureSkipVerify bool     `toml:"insecure_skip_verify"`
	Mode               string   `toml:"mode"` // stream | poll
	Proxy              string   `toml:"proxy"`
	InitialSince       string   `toml:"initial_since"`
	PollInterval       Duration `toml:"poll_interval"`
	// Watchdog reconnects a stream that has been silent for this long. ntfy
	// sends a keepalive every 45s, so the default of 90s tolerates one loss.
	Watchdog Duration `toml:"watchdog"`
}

type Notify struct {
	MaxPerMin     int      `toml:"max_per_min"`
	QuietHours    string   `toml:"quiet_hours"`
	QuietAction   string   `toml:"quiet_action"` // silent | drop
	LongBodyLimit int      `toml:"long_body_limit"`
	MaxMessageAge Duration `toml:"max_message_age"` // 0 disables the check
	// Duration is the toast banner duration, "short" or "long". Empty follows
	// the message priority (>= 5 uses long). Windows only offers these two
	// values, roughly 7s and 25s.
	Duration string `toml:"duration"`
	// AlertSound is a sound played by the app itself, so it keeps working when
	// Windows Focus Assist / Do Not Disturb silences toasts. Empty disables the
	// feature and keeps the native toast sound.
	AlertSound string `toml:"alert_sound"`
}

type Actions struct {
	AllowOpen      []string `toml:"allow_open"`
	AllowHTTP      bool     `toml:"allow_http"`
	HTTPAllowHosts []string `toml:"http_allow_hosts"`
	AllowRun       bool     `toml:"allow_run"`
	PendingTTL     Duration `toml:"pending_ttl"`
}

type Scripts struct {
	Dir     string   `toml:"dir"`
	Timeout Duration `toml:"timeout"`
}

type Topic struct {
	Name      string `toml:"name"`
	MaxPerMin *int   `toml:"max_per_min"`
	Script    string `toml:"script"`
	Enabled   *bool  `toml:"enabled"`
	Title     string `toml:"title"`
	// MaxMessageAge overrides notify.max_message_age for this topic. A zero
	// duration disables the stale check, which is what verification-code
	// topics want: a reconnect should deliver the code even if it is old.
	MaxMessageAge *Duration `toml:"max_message_age"`
	// Duration overrides notify.duration. nil inherits the global value; an
	// empty string follows the message priority.
	Duration *string `toml:"duration"`
	// AlertSound overrides notify.alert_sound. nil inherits the global value;
	// an empty string or "off" disables the alert for this topic.
	AlertSound *string `toml:"alert_sound"`
	// AlertSounds maps a state key returned by the Lua script to a sound. Keys
	// are matched case-insensitively and must not collide with a built-in sound
	// name or an "off" alias. Values accept the same forms as AlertSound.
	AlertSounds map[string]string `toml:"alert_sounds"`
}

func (t Topic) IsEnabled() bool {
	return t.Enabled == nil || *t.Enabled
}

// ScriptPath returns the Lua script path for this topic. An explicit script
// setting wins; otherwise scripts/<topic>.lua is used.
func (t Topic) ScriptPath(scriptsDir string) string {
	if t.Script != "" {
		return t.Script
	}
	return filepath.Join(scriptsDir, t.Name+".lua")
}

var (
	topicRe         = regexp.MustCompile(`^[-_A-Za-z0-9]{1,64}$`)
	schemeRe        = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*$`)
	alertSoundKeyRe = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
)

// Default returns a Config pre-filled with defaults. Load decodes on top of it
// so omitted fields keep sensible values.
func Default() *Config {
	return &Config{
		App: App{
			Name:   "ntfy Notifier",
			AppID:  "com.example.ntfynotifier",
			Scheme: "ntfy-notifier",
		},
		Server: Server{
			Mode:         "stream",
			PollInterval: Duration(30 * time.Second),
			Watchdog:     Duration(90 * time.Second),
		},
		Notify: Notify{
			MaxPerMin:     10,
			QuietAction:   "silent",
			LongBodyLimit: 300,
			MaxMessageAge: Duration(5 * time.Minute),
		},
		Actions: Actions{
			AllowOpen:  []string{"http", "https"},
			AllowHTTP:  true,
			PendingTTL: Duration(10 * time.Minute),
		},
		Scripts: Scripts{
			Dir:     "scripts",
			Timeout: Duration(200 * time.Millisecond),
		},
	}
}

// Load reads and validates a TOML config file.
func Load(path string) (*Config, error) {
	cfg := Default()
	md, err := toml.DecodeFile(path, cfg)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, 0, len(undecoded))
		for _, k := range undecoded {
			keys = append(keys, k.String())
		}
		return nil, fmt.Errorf("config %s: unknown keys: %s", path, strings.Join(keys, ", "))
	}
	cfg.normalize()
	// Resolve relative asset paths against the config file even when the CLI
	// passed a relative --config path.
	cfgDir := filepath.Dir(path)
	if abs, err := filepath.Abs(path); err == nil {
		cfgDir = filepath.Dir(abs)
	}
	cfg.resolveAlertSoundPaths(cfgDir)
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	return cfg, nil
}

func (c *Config) normalize() {
	c.Server.BaseURL = strings.TrimRight(strings.TrimSpace(c.Server.BaseURL), "/")
	c.Server.Mode = strings.ToLower(strings.TrimSpace(c.Server.Mode))
	c.App.Scheme = strings.ToLower(strings.TrimSpace(c.App.Scheme))
	c.Notify.QuietAction = strings.ToLower(strings.TrimSpace(c.Notify.QuietAction))
	c.Notify.Duration = strings.ToLower(strings.TrimSpace(c.Notify.Duration))
	c.Notify.AlertSound = strings.TrimSpace(c.Notify.AlertSound)
	for i := range c.Actions.AllowOpen {
		c.Actions.AllowOpen[i] = strings.ToLower(strings.TrimSpace(c.Actions.AllowOpen[i]))
	}
	for i := range c.Actions.HTTPAllowHosts {
		c.Actions.HTTPAllowHosts[i] = strings.ToLower(strings.TrimSpace(c.Actions.HTTPAllowHosts[i]))
	}
	for i := range c.Topics {
		if c.Topics[i].Duration != nil {
			v := strings.ToLower(strings.TrimSpace(*c.Topics[i].Duration))
			c.Topics[i].Duration = &v
		}
		if c.Topics[i].AlertSound != nil {
			v := strings.TrimSpace(*c.Topics[i].AlertSound)
			c.Topics[i].AlertSound = &v
		}
		if len(c.Topics[i].AlertSounds) > 0 {
			m := make(map[string]string, len(c.Topics[i].AlertSounds))
			for k, v := range c.Topics[i].AlertSounds {
				m[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
			}
			c.Topics[i].AlertSounds = m
		}
	}
	if c.Server.PollInterval <= 0 {
		c.Server.PollInterval = Duration(30 * time.Second)
	}
	if c.Server.Watchdog <= 0 {
		c.Server.Watchdog = Duration(90 * time.Second)
	}
}

// Validate checks the config for mistakes that would otherwise surface at
// runtime.
func (c *Config) Validate() error {
	var errs []error

	if strings.TrimSpace(c.App.Name) == "" {
		errs = append(errs, errors.New("app.name must not be empty"))
	}
	if strings.TrimSpace(c.App.AppID) == "" {
		errs = append(errs, errors.New("app.app_id must not be empty"))
	}
	if !schemeRe.MatchString(c.App.Scheme) {
		errs = append(errs, fmt.Errorf("app.scheme %q is not a valid URI scheme", c.App.Scheme))
	}

	if c.Server.BaseURL == "" {
		errs = append(errs, errors.New("server.base_url is required"))
	} else if u, err := url.Parse(c.Server.BaseURL); err != nil {
		errs = append(errs, fmt.Errorf("server.base_url: %w", err))
	} else if u.Scheme != "http" && u.Scheme != "https" {
		errs = append(errs, fmt.Errorf("server.base_url must be http(s), got %q", u.Scheme))
	} else if u.Host == "" {
		errs = append(errs, errors.New("server.base_url has no host"))
	}
	if c.Server.Mode != "stream" && c.Server.Mode != "poll" {
		errs = append(errs, fmt.Errorf("server.mode must be stream or poll, got %q", c.Server.Mode))
	}
	if c.Server.PollInterval <= 0 {
		errs = append(errs, errors.New("server.poll_interval must be positive"))
	}

	if c.Notify.MaxPerMin < 0 {
		errs = append(errs, errors.New("notify.max_per_min must be >= 0"))
	}
	if c.Notify.LongBodyLimit < 0 {
		errs = append(errs, errors.New("notify.long_body_limit must be >= 0"))
	}
	if c.Notify.MaxMessageAge < 0 {
		errs = append(errs, errors.New("notify.max_message_age must be >= 0"))
	}
	if c.Notify.QuietAction != "silent" && c.Notify.QuietAction != "drop" {
		errs = append(errs, fmt.Errorf("notify.quiet_action must be silent or drop, got %q", c.Notify.QuietAction))
	}
	if strings.TrimSpace(c.Notify.QuietHours) != "" {
		if _, err := ParseQuietHours(c.Notify.QuietHours); err != nil {
			errs = append(errs, fmt.Errorf("notify.quiet_hours: %w", err))
		}
	}
	if !validAlertSound(c.Notify.AlertSound) {
		errs = append(errs, fmt.Errorf("notify.alert_sound %q must be off, a known sound name, or a .wav path", c.Notify.AlertSound))
	}
	if !validDuration(c.Notify.Duration) {
		errs = append(errs, fmt.Errorf("notify.duration %q must be short or long (empty follows priority)", c.Notify.Duration))
	}

	if c.Actions.PendingTTL <= 0 {
		errs = append(errs, errors.New("actions.pending_ttl must be positive"))
	}
	if c.Scripts.Timeout <= 0 {
		errs = append(errs, errors.New("scripts.timeout must be positive"))
	}
	if strings.TrimSpace(c.Scripts.Dir) == "" {
		errs = append(errs, errors.New("scripts.dir must not be empty"))
	}

	if len(c.Topics) == 0 {
		errs = append(errs, errors.New("at least one [[topic]] is required"))
	}
	seen := make(map[string]string, len(c.Topics))
	enabled := 0
	for i, t := range c.Topics {
		if !topicRe.MatchString(t.Name) {
			errs = append(errs, fmt.Errorf("topic[%d] name %q must match [-_A-Za-z0-9]{1,64}", i, t.Name))
		}
		lower := strings.ToLower(t.Name)
		if prev, ok := seen[lower]; ok {
			errs = append(errs, fmt.Errorf("topic[%d] %q collides with %q on a case-insensitive filesystem", i, t.Name, prev))
		}
		seen[lower] = t.Name
		if t.MaxPerMin != nil && *t.MaxPerMin < 0 {
			errs = append(errs, fmt.Errorf("topic %q max_per_min must be >= 0", t.Name))
		}
		if t.MaxMessageAge != nil && *t.MaxMessageAge < 0 {
			errs = append(errs, fmt.Errorf("topic %q max_message_age must be >= 0", t.Name))
		}
		if t.Duration != nil && !validDuration(*t.Duration) {
			errs = append(errs, fmt.Errorf("topic %q duration %q must be short or long (empty follows priority)", t.Name, *t.Duration))
		}
		if t.AlertSound != nil && !validAlertSound(*t.AlertSound) {
			errs = append(errs, fmt.Errorf("topic %q alert_sound %q must be off, a known sound name, or a .wav path", t.Name, *t.AlertSound))
		}
		for key, sound := range t.AlertSounds {
			if !alertSoundKeyRe.MatchString(key) {
				errs = append(errs, fmt.Errorf("topic %q alert_sounds key %q must match [a-z0-9_-]{1,32}", t.Name, key))
				continue
			}
			if validAlertSound(key) {
				errs = append(errs, fmt.Errorf("topic %q alert_sounds key %q collides with a built-in sound name", t.Name, key))
			}
			if !validAlertSound(sound) {
				errs = append(errs, fmt.Errorf("topic %q alert_sounds[%q] %q must be off, a known sound name, or a .wav path", t.Name, key, sound))
			}
		}
		if t.IsEnabled() {
			enabled++
		}
	}
	if enabled == 0 {
		errs = append(errs, errors.New("at least one topic must be enabled"))
	}

	return errors.Join(errs...)
}

// EnabledTopics returns the topics that should be subscribed.
func (c *Config) EnabledTopics() []Topic {
	out := make([]Topic, 0, len(c.Topics))
	for _, t := range c.Topics {
		if t.IsEnabled() {
			out = append(out, t)
		}
	}
	return out
}

// ResolveScriptsDir resolves a relative scripts dir against the config dir.
func (c *Config) ResolveScriptsDir(configPath string) string {
	if strings.TrimSpace(c.Scripts.Dir) == "" {
		return ""
	}
	if filepath.IsAbs(c.Scripts.Dir) || filepath.VolumeName(c.Scripts.Dir) != "" {
		return c.Scripts.Dir
	}
	return filepath.Join(filepath.Dir(configPath), c.Scripts.Dir)
}

// alertSoundNames are the built-in sounds the player knows how to resolve.
// Keep this in sync with internal/notify/audio_windows.go.
var alertSoundNames = func() map[string]bool {
	m := map[string]bool{
		"default":      true,
		"notification": true,
		"mail":         true,
		"email":        true,
		"reminder":     true,
		"calendar":     true,
		"sms":          true,
		"message":      true,
		"alarm":        true,
	}
	for i := 1; i <= 10; i++ {
		m[fmt.Sprintf("alarm%d", i)] = true
	}
	return m
}()

// DurationForTopic returns the configured toast duration for a topic: the
// topic override when set, otherwise notify.duration. An empty result means
// the message priority picks between short and long.
func (c *Config) DurationForTopic(topic string) string {
	for i := range c.Topics {
		if c.Topics[i].Name != topic {
			continue
		}
		if c.Topics[i].Duration != nil {
			return strings.TrimSpace(*c.Topics[i].Duration)
		}
		break
	}
	return strings.TrimSpace(c.Notify.Duration)
}

// AlertSoundForTopic returns the effective alert sound for a topic. An empty
// result means the feature is disabled for that topic.
func (c *Config) AlertSoundForTopic(topic string) string {
	for i := range c.Topics {
		if c.Topics[i].Name != topic {
			continue
		}
		if c.Topics[i].AlertSound != nil {
			if isAlertSoundOff(*c.Topics[i].AlertSound) {
				return ""
			}
			return strings.TrimSpace(*c.Topics[i].AlertSound)
		}
		break
	}
	if isAlertSoundOff(c.Notify.AlertSound) {
		return ""
	}
	return strings.TrimSpace(c.Notify.AlertSound)
}

// AlertSoundForKey resolves a state key returned by a topic script through its
// alert_sounds table. Keys are case-insensitive.
func (c *Config) AlertSoundForKey(topic, key string) (string, bool) {
	key = strings.ToLower(strings.TrimSpace(key))
	for i := range c.Topics {
		if c.Topics[i].Name != topic {
			continue
		}
		sound, ok := c.Topics[i].AlertSounds[key]
		return sound, ok
	}
	return "", false
}

// IsAlertSoundOff reports whether s disables the app-played alert sound.
func IsAlertSoundOff(s string) bool { return isAlertSoundOff(s) }

// IsAlertSoundName reports whether s is a built-in sound name.
func IsAlertSoundName(s string) bool {
	_, ok := alertSoundNames[strings.ToLower(strings.TrimSpace(s))]
	return ok
}

// IsAbsoluteSoundPath reports whether s is an absolute POSIX, Windows drive,
// or UNC path. It is exported so the app can accept the same forms as config.
func IsAbsoluteSoundPath(s string) bool { return isAbsoluteSoundPath(s) }

func isAlertSoundOff(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "off", "none", "silent", "false":
		return true
	default:
		return false
	}
}

func validAlertSound(s string) bool {
	s = strings.TrimSpace(s)
	if isAlertSoundOff(s) {
		return true
	}
	if alertSoundNames[strings.ToLower(s)] {
		return true
	}
	return isAbsoluteSoundPath(s) && strings.EqualFold(filepath.Ext(s), ".wav")
}

// validDuration reports whether s is a toast duration Windows understands.
// An empty string means "follow the message priority" and is allowed.
func validDuration(s string) bool {
	switch s {
	case "", "short", "long":
		return true
	}
	return false
}

// resolveAlertSoundPaths makes relative .wav paths in config relative to the
// config file, matching app.icon. Names and "off" aliases are left untouched.
func (c *Config) resolveAlertSoundPaths(dir string) {
	c.Notify.AlertSound = resolveAlertSoundPath(dir, c.Notify.AlertSound)
	for i := range c.Topics {
		if c.Topics[i].AlertSound != nil {
			v := resolveAlertSoundPath(dir, *c.Topics[i].AlertSound)
			c.Topics[i].AlertSound = &v
		}
		for key, v := range c.Topics[i].AlertSounds {
			c.Topics[i].AlertSounds[key] = resolveAlertSoundPath(dir, v)
		}
	}
}

func resolveAlertSoundPath(dir, s string) string {
	s = strings.TrimSpace(s)
	if isAlertSoundOff(s) || alertSoundNames[strings.ToLower(s)] || isAbsoluteSoundPath(s) {
		return s
	}
	return filepath.Join(dir, s)
}

// isAbsoluteSoundPath accepts POSIX, Windows drive-letter and Windows UNC
// paths so config validation behaves the same on the Linux CI and on Windows.
func isAbsoluteSoundPath(s string) bool {
	if filepath.IsAbs(s) {
		return true
	}
	if len(s) >= 3 && s[1] == ':' && (s[2] == '\\' || s[2] == '/') {
		c := s[0]
		return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
	}
	return strings.HasPrefix(s, `\\`)
}
