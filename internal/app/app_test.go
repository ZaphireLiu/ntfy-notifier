package app

import (
	"strings"
	"testing"

	"github.com/ZaphireLiu/ntfy-notifier/internal/config"
	"github.com/ZaphireLiu/ntfy-notifier/internal/model"
)

func TestNotificationKey(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", "default"},
		{"short ascii", "sms", "sms"},
		{"exactly 16", "abcdefghijklmnop", "abcdefghijklmnop"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := notificationKey(c.in); got != c.want {
				t.Fatalf("notificationKey(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}

	long := strings.Repeat("a", 17)
	got := notificationKey(long)
	if len(got) != 16 {
		t.Fatalf("long key = %q, length %d, want 16", got, len(got))
	}
	if again := notificationKey(long); again != got {
		t.Fatalf("notificationKey is not stable: %q != %q", got, again)
	}
	if unicode := notificationKey("验证码"); len(unicode) != 16 || unicode == "验证码" {
		t.Fatalf("unicode key = %q, want a 16-character hash", unicode)
	}
}

func TestResolveDuration(t *testing.T) {
	cases := []struct {
		name     string
		script   string
		config   string
		priority int
		want     string
	}{
		{"priority high", "", "", 5, "long"},
		{"priority low", "", "", 3, "short"},
		{"config long beats priority", "", "long", 1, "long"},
		{"config short beats priority", "", "short", 5, "short"},
		{"script long beats config", "long", "short", 1, "long"},
		{"script short beats config", "short", "long", 5, "short"},
		{"script case and spaces", "  LONG ", "", 1, "long"},
		{"invalid script falls back to short", "forever", "long", 5, "short"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := resolveDuration(c.script, c.config, c.priority); got != c.want {
				t.Fatalf("resolveDuration(%q, %q, %d) = %q, want %q", c.script, c.config, c.priority, got, c.want)
			}
		})
	}
}

func TestNormalizeSpecAppliesConfigDuration(t *testing.T) {
	short := "short"
	cfg := &config.Config{}
	cfg.Notify.Duration = "long"
	cfg.Notify.LongBodyLimit = 300
	cfg.Topics = []config.Topic{
		{Name: "inherit"},
		{Duration: &short, Name: "short"},
	}
	a := &App{cfg: cfg, titles: map[string]string{}}

	cases := []struct {
		name     string
		topic    string
		priority int
		script   string
		want     string
	}{
		{"global long", "inherit", 3, "", "long"},
		{"topic override", "short", 5, "", "short"},
		{"script wins", "short", 5, "long", "long"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			spec := &model.Spec{Duration: c.script}
			a.normalizeSpec(spec, model.Message{Topic: c.topic, Priority: c.priority, Message: "hi"})
			if spec.Duration != c.want {
				t.Fatalf("duration = %q, want %q", spec.Duration, c.want)
			}
		})
	}

	cfg.Notify.Duration = ""
	spec := &model.Spec{}
	a.normalizeSpec(spec, model.Message{Topic: "inherit", Priority: 5, Message: "hi"})
	if spec.Duration != "long" {
		t.Fatalf("unconfigured high priority duration = %q, want long", spec.Duration)
	}
}
