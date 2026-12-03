package toast

import (
	"encoding/xml"
	"fmt"
	"io"
	"strings"
	"testing"
)

// parseToastXML verifies the toast payload is well-formed and contains no
// elements beyond the expected set. encoding/xml also errors on duplicate
// attributes, catching attribute-injection escapes.
func parseToastXML(x string) error {
	allowed := map[string]bool{
		"toast": true, "visual": true, "binding": true, "text": true,
		"image": true, "audio": true, "actions": true, "action": true,
	}
	dec := xml.NewDecoder(strings.NewReader(x))
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("malformed XML: %w", err)
		}
		if se, ok := tok.(xml.StartElement); ok && !allowed[se.Name.Local] {
			return fmt.Errorf("unexpected element %q", se.Name.Local)
		}
	}
}

// TestInjectionInert feeds hostile payloads through every string field and
// asserts the produced XML stays well-formed with no injected elements or
// attributes.
func TestInjectionInert(t *testing.T) {
	payloads := []string{
		`<script>alert(1)</script>`,
		`</text><action content="injected"/>`,
		`</toast><toast activationType="foreground">`,
		`" onload="alert(1)`,
		`&amp;&lt;&gt;&quot;'`,
		"a=1&b=2",
		"\x00\x01\x02\x1f",
		"\x7f",
		"日本語😀",
		strings.Repeat("A", 4096),
	}
	for _, p := range payloads {
		n := Notification{
			Title:   p,
			Message: p,
			// Prefixed with a valid absolute path so the payload reaches the
			// escaper instead of being turned away by Icon validation.
			Icon:                `C:\icons\` + p,
			ActivationArguments: "http://127.0.0.1:8765/",
			Audio:               Audio("ms-winsoundevent:" + p),
			Actions: []Action{
				{Label: `a" content="evil` + p, Arguments: "http://x/?a=1&b=2"},
			},
		}
		x, err := buildXML(n)
		if err != nil {
			t.Fatalf("payload %q: buildXML: %v", p, err)
		}
		// The real check: well-formed XML, no injected elements/attributes.
		// (A literal "<script>" inside CDATA is inert text, which is fine.)
		if err := parseToastXML(x); err != nil {
			t.Fatalf("payload %q: %v\n%s", p, err, x)
		}
	}
}

// FuzzBuildXML: hostile data in every field must never produce malformed XML
// or injected elements/attributes.
func FuzzBuildXML(f *testing.F) {
	seeds := []string{
		"", "hello", "<script>alert(1)</script>", "]]>", `" onload="x`,
		"&", "a=1&b=2", "http://x/?a=1&b=2", "tel:123", "file:///etc/passwd",
		"\x00\x01\x02", "\x1f", "日本語😀", "a\x00b",
	}
	for _, s := range seeds {
		for _, d := range []string{"", "short", "long", `short" launch="file:///evil`} {
			f.Add(s, d)
		}
	}
	// dur is fuzzed separately because Duration and Audio are exported string
	// types: callers can put arbitrary values in them, so they are attacker
	// surface just like Title and Message.
	f.Fuzz(func(t *testing.T, s, dur string) {
		n := Notification{
			Title:               s,
			Message:             s,
			Icon:                `C:\icons\` + s,
			ActivationArguments: "http://127.0.0.1:8765/?q=" + s,
			Duration:            Duration(dur),
			Audio:               Audio("ms-winsoundevent:" + s),
			Actions:             []Action{{Label: "L" + s, Arguments: "http://x/?a=" + s}},
		}
		x, err := buildXML(n)
		if err != nil {
			t.Skip() // validation rejected the input
		}
		if err := parseToastXML(x); err != nil {
			t.Fatalf("malformed/injected XML for input %q/%q: %v\n%s", s, dur, err, x)
		}
	})
}
