package toast

import (
	"errors"
	"strings"
	"testing"
)

func TestValidate(t *testing.T) {
	cases := []struct {
		name    string
		n       Notification
		wantErr bool
	}{
		{"empty", Notification{}, true},
		{"title only", Notification{Title: "hello"}, false},
		{"message only", Notification{Message: "hi"}, false},
		{"cdatas", Notification{Title: "a]]>b"}, true},
		{"empty action label", Notification{Title: "x", Actions: []Action{{Label: " "}}}, true},
		{"good action", Notification{Title: "x", Actions: []Action{{Label: "Allow", Arguments: "http://x"}}}, false},
		{"bad activation uri", Notification{Title: "x", ActivationArguments: "notauri"}, true},
		{"good activation uri", Notification{Title: "x", ActivationArguments: "http://127.0.0.1:8765/"}, false},
		{"bad action uri", Notification{Title: "x", Actions: []Action{{Label: "L", Arguments: "garbage"}}}, true},
		{"empty action uri ok", Notification{Title: "x", Actions: []Action{{Label: "L"}}}, false},
		{"duration long ok", Notification{Title: "x", Duration: DurationLong}, false},
		{"bad duration", Notification{Title: "x", Duration: Duration("forever")}, true},
		{"duration injection", Notification{Title: "x", Duration: Duration(`short" launch="file:///C:/evil.exe`)}, true},
		{"audio silent ok", Notification{Title: "x", Audio: AudioSilent}, false},
		{"audio custom event ok", Notification{Title: "x", Audio: Audio("ms-winsoundevent:Notification.Reminder")}, false},
		{"bad audio", Notification{Title: "x", Audio: Audio("http://evil/x.wav")}, true},
		{"icon abs path ok", Notification{Title: "x", Icon: `C:\icons\a.png`}, false},
		{"icon abs fwdslash ok", Notification{Title: "x", Icon: "C:/icons/a.png"}, false},
		{"icon unc ok", Notification{Title: "x", Icon: `\\host\share\a.png`}, false},
		{"icon uri ok", Notification{Title: "x", Icon: "file:///C:/icons/a.png"}, false},
		{"icon relative", Notification{Title: "x", Icon: `assets\a.png`}, true},
		{"icon bare name", Notification{Title: "x", Icon: "a.png"}, true},
		{"icon crop none ok", Notification{Title: "x", Icon: `C:\icons\a.png`, IconCrop: "none"}, false},
		{"icon crop circle ok", Notification{Title: "x", Icon: `C:\icons\a.png`, IconCrop: "circle"}, false},
		{"icon crop invalid", Notification{Title: "x", Icon: `C:\icons\a.png`, IconCrop: "square"}, true},
		{"tag group ok", Notification{Title: "x", Tag: "t", Group: "g"}, false},
		{"tag too long", Notification{Title: "x", Tag: strings.Repeat("a", 65)}, true},
		{"group too long", Notification{Title: "x", Group: strings.Repeat("a", 65)}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.n.Validate()
			if (err != nil) != c.wantErr {
				t.Fatalf("Validate() = %v, wantErr %v", err, c.wantErr)
			}
			if err != nil && !errors.Is(err, ErrInvalidNotification) {
				t.Fatalf("Validate() = %v, want it to wrap ErrInvalidNotification", err)
			}
		})
	}
}

// TestDurationNotInjectable is the regression test for an unescaped Duration
// breaking out of its attribute and injecting a second launch target.
func TestDurationNotInjectable(t *testing.T) {
	hostile := Duration(`short" launch="file:///C:/Windows/System32/calc.exe`)

	// Validate rejects it outright.
	if err := (Notification{Title: "x", Duration: hostile}).Validate(); err == nil {
		t.Fatal("Validate accepted a hostile Duration")
	}

	// And even if validation were bypassed, the value is escaped, not injected.
	got := xmlEscape(sanitizeXMLString(string(hostile)))
	if strings.Contains(got, `"`) {
		t.Fatalf("escaped Duration still contains a raw quote: %s", got)
	}
}

func TestBuildXML(t *testing.T) {
	n := Notification{
		Title:               "t&<>",
		Message:             "m",
		Actions:             []Action{{Label: `Allow & Go`, Arguments: `http://x/?a=1&b=2`}},
		ActivationArguments: "http://127.0.0.1:8765/",
		Duration:            DurationLong,
	}
	x, err := buildXML(n)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`<toast activationType="protocol"`,
		`launch="http://127.0.0.1:8765/"`,
		`duration="long"`,
		`<![CDATA[t&<>]]>`,
		`<action activationType="protocol" content="Allow &amp; Go" arguments="http://x/?a=1&amp;b=2"/>`,
	} {
		if !strings.Contains(x, want) {
			t.Fatalf("buildXML missing %q in:\n%s", want, x)
		}
	}
}

func TestBuildXMLIconCrop(t *testing.T) {
	n := Notification{
		Title:    "t",
		Icon:     `C:\icons\a.png`,
		IconCrop: "none",
	}
	x, err := buildXML(n)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(x, `<image placement="appLogoOverride" src="C:\icons\a.png" hint-crop="none"/>`) {
		t.Fatalf("buildXML missing uncropped image in:\n%s", x)
	}

	n.IconCrop = ""
	x, err = buildXML(n)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(x, "hint-crop") {
		t.Fatalf("default crop should not emit hint-crop:\n%s", x)
	}
}

func TestDefaults(t *testing.T) {
	n := Notification{Title: "x"}
	if n.appID() != DefaultAppID {
		t.Fatalf("appID = %q", n.appID())
	}
	if n.audio() != AudioDefault {
		t.Fatalf("audio = %q", n.audio())
	}
	if n.duration() != DurationShort {
		t.Fatalf("duration = %q", n.duration())
	}
	if n.AppID = "Custom"; n.appID() != "Custom" {
		t.Fatalf("appID override failed")
	}
}
