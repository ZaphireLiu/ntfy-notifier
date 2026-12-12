package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadDefaults(t *testing.T) {
	path := writeConfig(t, `
[server]
base_url = "https://ntfy.example.com/"
token = "tk_test"

[[topic]]
name = "sms"
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.BaseURL != "https://ntfy.example.com" {
		t.Fatalf("base_url not normalized: %q", cfg.Server.BaseURL)
	}
	if cfg.App.Scheme != "ntfy-notifier" {
		t.Fatalf("default scheme: %q", cfg.App.Scheme)
	}
	if cfg.Notify.MaxPerMin != 10 || cfg.Notify.LongBodyLimit != 300 {
		t.Fatalf("defaults not applied: %+v", cfg.Notify)
	}
	if cfg.Notify.MaxMessageAge.Std() != 5*time.Minute {
		t.Fatalf("max_message_age default: %v", cfg.Notify.MaxMessageAge.Std())
	}
	if cfg.Scripts.Timeout.Std() != 200*time.Millisecond {
		t.Fatalf("timeout default: %v", cfg.Scripts.Timeout.Std())
	}
	if got := cfg.Topics[0].ScriptPath("/s"); got != "/s/sms.lua" {
		t.Fatalf("script path: %q", got)
	}
}

func TestUnknownKeyRejected(t *testing.T) {
	path := writeConfig(t, `
[server]
base_url = "https://ntfy.example.com"
token = "x"
typo_key = true

[[topic]]
name = "sms"
`)
	if _, err := Load(path); err == nil {
		t.Fatal("expected unknown key error")
	}
}

func TestInvalidTopicName(t *testing.T) {
	path := writeConfig(t, `
[server]
base_url = "https://ntfy.example.com"
token = "x"

[[topic]]
name = "bad/topic"
`)
	if _, err := Load(path); err == nil {
		t.Fatal("expected invalid topic error")
	}
}

func TestCaseCollision(t *testing.T) {
	path := writeConfig(t, `
[server]
base_url = "https://ntfy.example.com"
token = "x"

[[topic]]
name = "SMS"

[[topic]]
name = "sms"
`)
	if _, err := Load(path); err == nil {
		t.Fatal("expected case collision error")
	}
}

func TestQuietHours(t *testing.T) {
	q, err := ParseQuietHours("23:30-08:00")
	if err != nil {
		t.Fatal(err)
	}
	at := func(h, m int) time.Time {
		return time.Date(2026, 11, 25, h, m, 0, 0, time.Local)
	}
	cases := []struct {
		h, m int
		want bool
	}{
		{23, 0, false},
		{23, 45, true},
		{0, 30, true},
		{7, 59, true},
		{8, 0, false},
		{12, 0, false},
	}
	for _, c := range cases {
		if got := q.Contains(at(c.h, c.m)); got != c.want {
			t.Errorf("%02d:%02d = %v, want %v", c.h, c.m, got, c.want)
		}
	}
	if _, err := ParseQuietHours("25:00-08:00"); err == nil {
		t.Fatal("expected invalid hour error")
	}
	if _, err := ParseQuietHours("08:00-08:00"); err == nil {
		t.Fatal("expected identical range error")
	}
}

func TestMaxMessageAge(t *testing.T) {
	path := writeConfig(t, `
[server]
base_url = "https://ntfy.example.com"
token = "x"

[notify]
max_message_age = "90s"

[[topic]]
name = "sms"
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Notify.MaxMessageAge.Std(); got != 90*time.Second {
		t.Fatalf("max_message_age = %v", got)
	}
}

func TestNegativeMaxMessageAgeRejected(t *testing.T) {
	path := writeConfig(t, `
[server]
base_url = "https://ntfy.example.com"
token = "x"

[notify]
max_message_age = "-1s"

[[topic]]
name = "sms"
`)
	if _, err := Load(path); err == nil {
		t.Fatal("expected negative max_message_age error")
	}
}

func TestTopicLimit(t *testing.T) {
	zero := 0
	cfg := Default()
	cfg.Topics = []Topic{{Name: "sms", MaxPerMin: &zero}}
	if got := cfg.Topics[0].MaxPerMin; got == nil || *got != 0 {
		t.Fatal("explicit zero limit lost")
	}
}

func TestWatchdogDefault(t *testing.T) {
	path := writeConfig(t, `
[server]
base_url = "https://ntfy.example.com"
token = "x"

[[topic]]
name = "sms"
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Server.Watchdog.Std(); got != 90*time.Second {
		t.Fatalf("watchdog default = %v", got)
	}
}

func TestWatchdogOverride(t *testing.T) {
	path := writeConfig(t, `
[server]
base_url = "https://ntfy.example.com"
token = "x"
watchdog = "75s"

[[topic]]
name = "sms"
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Server.Watchdog.Std(); got != 75*time.Second {
		t.Fatalf("watchdog = %v", got)
	}
}

func TestTopicMaxMessageAge(t *testing.T) {
	path := writeConfig(t, `
[server]
base_url = "https://ntfy.example.com"
token = "x"

[[topic]]
name = "sms"
max_message_age = "0s"

[[topic]]
name = "agent"
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Topics[0].MaxMessageAge == nil || cfg.Topics[0].MaxMessageAge.Std() != 0 {
		t.Fatalf("topic max_message_age = %v, want explicit 0", cfg.Topics[0].MaxMessageAge)
	}
	if cfg.Topics[1].MaxMessageAge != nil {
		t.Fatalf("agent should inherit the global value, got %v", cfg.Topics[1].MaxMessageAge)
	}
}

func TestNegativeTopicMaxMessageAgeRejected(t *testing.T) {
	path := writeConfig(t, `
[server]
base_url = "https://ntfy.example.com"
token = "x"

[[topic]]
name = "sms"
max_message_age = "-1s"
`)
	if _, err := Load(path); err == nil {
		t.Fatal("expected negative topic max_message_age error")
	}
}

func TestAlertSoundDefaultOff(t *testing.T) {
	path := writeConfig(t, `
[server]
base_url = "https://ntfy.example.com"
token = "x"

[[topic]]
name = "sms"
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.AlertSoundForTopic("sms"); got != "" {
		t.Fatalf("default alert sound = %q, want disabled", got)
	}
}

func TestAlertSoundInheritanceAndOverrides(t *testing.T) {
	path := writeConfig(t, `
[server]
base_url = "https://ntfy.example.com"
token = "x"

[notify]
alert_sound = "reminder"

[[topic]]
name = "inherit"

[[topic]]
name = "custom"
alert_sound = 'C:\Sounds\done.wav'

[[topic]]
name = "off"
alert_sound = "off"
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.AlertSoundForTopic("inherit"); got != "reminder" {
		t.Fatalf("inherited alert sound = %q", got)
	}
	if got := cfg.AlertSoundForTopic("custom"); got != `C:\Sounds\done.wav` {
		t.Fatalf("custom alert sound = %q", got)
	}
	if got := cfg.AlertSoundForTopic("off"); got != "" {
		t.Fatalf("topic alert sound should be disabled, got %q", got)
	}
}

func TestAlertSoundUnknownNameRejected(t *testing.T) {
	path := writeConfig(t, `
[server]
base_url = "https://ntfy.example.com"
token = "x"

[notify]
alert_sound = "ding"

[[topic]]
name = "sms"
`)
	if _, err := Load(path); err == nil {
		t.Fatal("expected unknown alert_sound error")
	}
}

func TestAlertSoundPathMustBeWav(t *testing.T) {
	path := writeConfig(t, `
[server]
base_url = "https://ntfy.example.com"
token = "x"

[[topic]]
name = "sms"
alert_sound = 'C:\Sounds\done.mp3'
`)
	if _, err := Load(path); err == nil {
		t.Fatal("expected non-wav alert_sound error")
	}
}

func TestAlertSoundRelativePathResolved(t *testing.T) {
	path := writeConfig(t, `
[server]
base_url = "https://ntfy.example.com"
token = "x"

[notify]
alert_sound = "assets/global.wav"

[[topic]]
name = "custom"
alert_sound = "assets/topic.wav"
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.AlertSoundForTopic("custom"); got != filepath.Join(filepath.Dir(path), "assets/topic.wav") {
		t.Fatalf("topic alert sound = %q", got)
	}

	cfg.Notify.AlertSound = "assets/global.wav"
	cfg.Topics[0].AlertSound = nil
	cfg.resolveAlertSoundPaths(filepath.Dir(path))
	if got := cfg.AlertSoundForTopic("custom"); got != filepath.Join(filepath.Dir(path), "assets/global.wav") {
		t.Fatalf("global alert sound = %q", got)
	}
}

func TestAlertSoundsMapping(t *testing.T) {
	path := writeConfig(t, `
[server]
base_url = "https://ntfy.example.com"
token = "x"

[[topic]]
name = "opencode"

[topic.alert_sounds]
done = "assets/done.wav"
Error = "mail"
waiting = "off"

[[topic]]
name = "other"
alert_sound = "reminder"
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		key  string
		want string
	}{
		{"done", filepath.Join(filepath.Dir(path), "assets", "done.wav")},
		{"ERROR", "mail"},
		{"waiting", "off"},
	}
	for _, c := range cases {
		got, ok := cfg.AlertSoundForKey("opencode", c.key)
		if !ok || got != c.want {
			t.Fatalf("AlertSoundForKey(%q) = %q, %v; want %q, true", c.key, got, ok, c.want)
		}
	}
	if _, ok := cfg.AlertSoundForKey("opencode", "missing"); ok {
		t.Fatal("missing key should not resolve")
	}
	if got := cfg.AlertSoundForTopic("other"); got != "reminder" {
		t.Fatalf("following topic alert sound = %q, want reminder", got)
	}
}

func TestAlertSoundsValidation(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{
			name: "reserved key",
			body: "done = \"mail\"\nmail = \"mail\"",
		},
		{
			name: "bad key",
			body: "\"bad key\" = \"mail\"",
		},
		{
			name: "bad value",
			body: "done = \"ding\"",
		},
		{
			name: "non-wav value",
			body: "done = \"done.mp3\"",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := writeConfig(t, `
[server]
base_url = "https://ntfy.example.com"
token = "x"

[[topic]]
name = "opencode"

[topic.alert_sounds]
`+c.body+`
`)
			if _, err := Load(path); err == nil {
				t.Fatal("expected alert_sounds validation error")
			}
		})
	}
}

func TestDurationInheritanceAndOverrides(t *testing.T) {
	path := writeConfig(t, `
[server]
base_url = "https://ntfy.example.com"
token = "x"

[notify]
duration = "LONG"

[[topic]]
name = "inherit"

[[topic]]
name = "custom"
duration = "short"

[[topic]]
name = "priority"
duration = ""
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Notify.Duration != "long" {
		t.Fatalf("notify.duration not normalized: %q", cfg.Notify.Duration)
	}
	if got := cfg.DurationForTopic("inherit"); got != "long" {
		t.Fatalf("inherited duration = %q, want long", got)
	}
	if got := cfg.DurationForTopic("custom"); got != "short" {
		t.Fatalf("topic duration = %q, want short", got)
	}
	if got := cfg.DurationForTopic("priority"); got != "" {
		t.Fatalf("empty topic duration = %q, want priority fallback", got)
	}
	if got := cfg.DurationForTopic("unknown"); got != "long" {
		t.Fatalf("unknown topic duration = %q, want global", got)
	}
}

func TestInvalidDurationRejected(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{
			name: "global",
			body: `
[server]
base_url = "https://ntfy.example.com"
token = "x"

[notify]
duration = "forever"

[[topic]]
name = "sms"
`,
		},
		{
			name: "topic",
			body: `
[server]
base_url = "https://ntfy.example.com"
token = "x"

[[topic]]
name = "sms"
duration = "5s"
`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := Load(writeConfig(t, c.body)); err == nil {
				t.Fatal("expected duration validation error")
			}
		})
	}
}
