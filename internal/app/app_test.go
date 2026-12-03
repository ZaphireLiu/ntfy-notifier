package app

import (
	"strings"
	"testing"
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
