// Package toast displays native Windows toast notifications by calling the
// Windows Runtime directly over COM through combase.dll — no PowerShell
// subprocess and no third-party dependencies.
//
// Toasts are Windows-only; on any other platform Push returns ErrUnsupported.
//
// Action buttons are "protocol" actions: because there is no way to receive a
// button choice back in a Go process without AUMID registration plus a COM
// activation handler, clicking a button opens its Arguments URI (for example
// a URL on a local HTTP server that applies the decision).
//
// # Trust boundary
//
// Title, Message, Icon and action labels are fully sanitized and escaped, so
// hostile text in them cannot alter the toast XML. ActivationArguments and
// Action.Arguments are different: they are validated only to be absolute URIs,
// and clicking passes them to the shell, which launches whatever handler is
// registered for the scheme. Treat those two fields as trusted input. If you
// relay URIs from an untrusted source, check the scheme against your own
// allowlist before assigning it.
package toast

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// ErrUnsupported is returned by Push on platforms that cannot show toasts.
var ErrUnsupported = errors.New("toast notifications are only supported on Windows")

// ErrInvalidNotification is returned by Validate, and by Push via Validate,
// when a Notification is malformed. Every validation failure wraps it, so
// callers can match with errors.Is.
var ErrInvalidNotification = errors.New("toast: invalid notification")

// invalidf builds a validation error wrapping ErrInvalidNotification.
func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidNotification, fmt.Sprintf(format, args...))
}

// DefaultAppID is the AppUserModelID used when Notification.AppID is empty:
// the Windows PowerShell AUMID, which requires no Start-menu registration.
// Toasts display, but show no custom icon.
const DefaultAppID = "{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\\WindowsPowerShell\\v1.0\\powershell.exe"

// Action is a button on the toast.
type Action struct {
	Label string // button text
	// Arguments is the URI opened when the button is clicked. Treat as trusted
	// input; see the package "Trust boundary" section.
	Arguments string
}

// Audio is a toast sound.
type Audio string

// Sound constants.
const (
	AudioDefault Audio = "ms-winsoundevent:Notification.Default"
	AudioMail    Audio = "ms-winsoundevent:Notification.Mail"
	AudioSilent  Audio = "silent"
)

// Duration is how long a toast stays visible.
type Duration string

// Duration constants.
const (
	DurationShort Duration = "short"
	DurationLong  Duration = "long"
)

// Notification describes a toast to display.
type Notification struct {
	// AppID is the AppUserModelID to raise the toast under. Empty uses
	// DefaultAppID.
	AppID string
	// Title is the heading (CDATA; cannot contain "]]>").
	Title string
	// Message is the body (CDATA; cannot contain "]]>").
	Message string
	// Icon is an optional absolute path to a PNG shown as the app logo.
	// Relative paths are rejected, because Windows would silently ignore them.
	Icon string
	// IconCrop controls the app-logo crop. Empty keeps the Windows default
	// (circle); "none" shows the image uncropped.
	IconCrop string
	// Actions are protocol buttons shown below the message.
	Actions []Action
	// ActivationArguments is a URI opened when the toast body is clicked.
	// Treat as trusted input; see the package "Trust boundary" section.
	ActivationArguments string
	// Audio is the sound; empty uses AudioDefault. Must be AudioSilent or an
	// "ms-winsoundevent:" URI.
	Audio Audio
	// Duration is the display time; empty uses DurationShort. Must be
	// DurationShort or DurationLong.
	Duration Duration
	// Tag identifies the notification within Group. Empty leaves it unset.
	// Windows allows 16 characters before Windows 10 1703 and 64 afterwards.
	Tag string
	// Group groups related notifications for replacement and removal. Empty
	// leaves it unset. Windows allows 16 characters before Windows 10 1703 and
	// 64 afterwards.
	Group string
}

func (n Notification) appID() string {
	if n.AppID != "" {
		return n.AppID
	}
	return DefaultAppID
}

func (n Notification) audio() Audio {
	if n.Audio == "" {
		return AudioDefault
	}
	return n.Audio
}

func (n Notification) duration() Duration {
	if n.Duration == "" {
		return DurationShort
	}
	return n.Duration
}

// Validate checks a Notification before display. Every error it returns wraps
// ErrInvalidNotification.
func (n Notification) Validate() error {
	if strings.TrimSpace(n.Title) == "" && strings.TrimSpace(n.Message) == "" {
		return invalidf("Title and Message are both empty")
	}
	if strings.Contains(n.Title, "]]>") || strings.Contains(n.Message, "]]>") {
		return invalidf("Title and Message cannot contain ']]>'")
	}
	if len([]rune(n.Tag)) > 64 {
		return invalidf("Tag exceeds 64 characters")
	}
	if len([]rune(n.Group)) > 64 {
		return invalidf("Group exceeds 64 characters")
	}
	// Duration and Audio land in XML attributes, so restrict them to the values
	// the toast schema actually accepts rather than trusting the string types.
	switch n.duration() {
	case DurationShort, DurationLong:
	default:
		return invalidf("Duration %q is not %q or %q", n.Duration, DurationShort, DurationLong)
	}
	if a := n.audio(); a != AudioSilent && !strings.HasPrefix(string(a), "ms-winsoundevent:") {
		return invalidf("Audio %q is not %q or an \"ms-winsoundevent:\" URI", n.Audio, AudioSilent)
	}
	if err := validateIcon(n.Icon); err != nil {
		return err
	}
	switch n.IconCrop {
	case "", "circle", "none":
	default:
		return invalidf("IconCrop %q is not empty, %q, or %q", n.IconCrop, "circle", "none")
	}
	if err := validateURI("ActivationArguments", n.ActivationArguments); err != nil {
		return err
	}
	for _, a := range n.Actions {
		if strings.TrimSpace(a.Label) == "" {
			return invalidf("action label is empty")
		}
		if err := validateURI("action Arguments", a.Arguments); err != nil {
			return err
		}
	}
	return nil
}

// validateIcon requires a set Icon to be an absolute Windows path or a URI.
// Windows silently drops a relative image src, so catching it here turns a
// toast that mysteriously renders without a logo into an error at the call
// site. The path rules are spelled out rather than taken from path/filepath so
// validation behaves identically on every GOOS.
func validateIcon(s string) error {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	if isWindowsAbsPath(s) {
		return nil
	}
	// A single leading letter followed by ':' is a drive, not a scheme, so
	// require a scheme of at least two characters.
	if u, err := url.Parse(s); err == nil && len(u.Scheme) > 1 {
		return nil
	}
	return invalidf("Icon %q is not an absolute path or a URI", s)
}

func isWindowsAbsPath(s string) bool {
	if strings.HasPrefix(s, `\\`) { // UNC
		return true
	}
	if len(s) < 3 || s[1] != ':' || (s[2] != '\\' && s[2] != '/') {
		return false
	}
	c := s[0] | 0x20 // ASCII-lowercase
	return c >= 'a' && c <= 'z'
}

// validateURI requires that a set URI is absolute (has a scheme), which keeps
// hostile strings out of protocol/launch attributes.
//
// Any scheme is accepted, so a click hands the URI to the shell and can start
// whatever handler is registered for it. See the package documentation on
// treating these fields as trusted input.
func validateURI(field, s string) error {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme == "" {
		return invalidf("%s %q is not an absolute URI", field, s)
	}
	return nil
}

// Notify shows a simple toast with a title and message.
func Notify(title, message string) error {
	return Push(Notification{Title: title, Message: message})
}

// buildXML renders the toast XML payload. All user strings are sanitized and
// escaped so hostile input cannot break out of CDATA blocks or attributes.
func buildXML(n Notification) (string, error) {
	if err := n.Validate(); err != nil {
		return "", err
	}
	title := sanitizeXMLString(n.Title)
	message := sanitizeXMLString(n.Message)
	icon := sanitizeXMLString(n.Icon)
	launch := xmlEscape(sanitizeXMLString(n.ActivationArguments))
	duration := xmlEscape(sanitizeXMLString(string(n.duration())))

	var b strings.Builder
	b.WriteString(`<toast activationType="protocol" launch="`)
	b.WriteString(launch)
	b.WriteString(`" duration="`)
	b.WriteString(duration)
	b.WriteString(`"><visual><binding template="ToastGeneric">`)
	if icon != "" {
		b.WriteString(`<image placement="appLogoOverride" src="`)
		b.WriteString(xmlEscape(icon))
		b.WriteString(`"`)
		if n.IconCrop != "" {
			b.WriteString(` hint-crop="`)
			b.WriteString(xmlEscape(sanitizeXMLString(n.IconCrop)))
			b.WriteString(`"`)
		}
		b.WriteString(`/>`)
	}
	if title != "" {
		fmt.Fprintf(&b, `<text><![CDATA[%s]]></text>`, title)
	}
	if message != "" {
		fmt.Fprintf(&b, `<text><![CDATA[%s]]></text>`, message)
	}
	b.WriteString(`</binding></visual>`)
	if n.audio() == AudioSilent {
		b.WriteString(`<audio silent="true"/>`)
	} else {
		b.WriteString(`<audio src="`)
		b.WriteString(xmlEscape(sanitizeXMLString(string(n.audio()))))
		b.WriteString(`"/>`)
	}
	if len(n.Actions) > 0 {
		b.WriteString(`<actions>`)
		for _, a := range n.Actions {
			b.WriteString(`<action activationType="protocol" content="`)
			b.WriteString(xmlEscape(sanitizeXMLString(a.Label)))
			b.WriteString(`" arguments="`)
			b.WriteString(xmlEscape(sanitizeXMLString(a.Arguments)))
			b.WriteString(`"/>`)
		}
		b.WriteString(`</actions>`)
	}
	b.WriteString(`</toast>`)
	return b.String(), nil
}

// sanitizeXMLString makes a string safe to embed in toast XML. It normalizes
// invalid UTF-8 (XML must be well-formed UTF-8) and replaces any rune that is
// not a valid XML 1.0 character (control chars, U+FFFE/U+FFFF, etc.) with the
// replacement character.
func sanitizeXMLString(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	if strings.IndexFunc(s, func(r rune) bool { return !xmlValidRune(r) }) < 0 {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if !xmlValidRune(r) {
			b.WriteRune('\uFFFD')
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// xmlValidRune reports whether r is permitted in XML 1.0 character data.
func xmlValidRune(r rune) bool {
	return r == 0x9 || r == 0xA || r == 0xD ||
		(r >= 0x20 && r <= 0xD7FF) ||
		(r >= 0xE000 && r <= 0xFFFD) ||
		(r >= 0x10000 && r <= 0x10FFFF)
}

// xmlEscaper is built once; strings.NewReplacer does non-trivial setup and
// xmlEscape runs several times per toast.
var xmlEscaper = strings.NewReplacer(
	"&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;",
)

func xmlEscape(s string) string {
	return xmlEscaper.Replace(s)
}
