# winrt-toast

> Local fork used by ntfy-notifier. See `FORK.md` for the added Tag/Group and
> ToastNotificationHistory APIs. Upstream: `github.com/mtunjic/winrt-toast`.

[![CI](https://github.com/mtunjic/winrt-toast/actions/workflows/ci.yml/badge.svg)](https://github.com/mtunjic/winrt-toast/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/mtunjic/winrt-toast.svg)](https://pkg.go.dev/github.com/mtunjic/winrt-toast)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

Native Windows toast notifications for Go. Calls `Windows.UI.Notifications`
directly over COM — no PowerShell subprocess, no CGO, no third-party
dependencies beyond `golang.org/x/sys`.

Most Go toast libraries shell out to `powershell.exe`, which is slow and
fragile. winrt-toast talks to the Windows Runtime through `combase.dll`
syscalls instead. [Compare with go-toast, beeep, winrt-go](docs/comparison.md).

## Install

```bash
go get github.com/mtunjic/winrt-toast
```

## Quick start

```go
package main

import (
    "log"

    "github.com/mtunjic/winrt-toast"
)

func main() {
    if err := toast.Notify("Build finished", "All 42 tests passed"); err != nil {
        log.Fatal(err)
    }
}
```

With buttons, an icon, and a custom sound:

```go
err := toast.Push(toast.Notification{
    Title:    "New connection",
    Message:  "app.exe -> 1.2.3.4:443/udp",
    Icon:     `C:\Program Files\MyApp\icon.png`,
    Audio:    toast.AudioMail,
    Duration: toast.DurationLong,
    Actions: []toast.Action{
        {Label: "Allow", Arguments: "http://127.0.0.1:8765/decide?action=allow&id=abc"},
        {Label: "Block", Arguments: "http://127.0.0.1:8765/decide?action=block&id=abc"},
    },
})
```

## Command line

A small CLI ships alongside the library, for shell scripts and for trying it
without writing Go:

```bash
go install github.com/mtunjic/winrt-toast/cmd/winrt-toast@latest
```

```bash
winrt-toast "Build finished" "All 42 tests passed"
winrt-toast -duration long -audio silent "Deploy" "Rolled out to prod"
winrt-toast -action "Allow=http://127.0.0.1:8765/allow" \
            -action "Block=http://127.0.0.1:8765/block" \
            "New connection" "app.exe -> 1.2.3.4:443"
```

Prebuilt `windows/amd64` and `windows/arm64` binaries are attached to each
[release](https://github.com/mtunjic/winrt-toast/releases). Run
`winrt-toast -h` for all flags. It exits 0 on success, 1 on error, and 2 on
bad usage.

## API

| Function | Purpose |
|---|---|
| `Push(Notification) error` | Show a toast. |
| `Notify(title, message string) error` | Shorthand for a title-and-message toast. |
| `Notification.Validate() error` | Check a notification without showing it. |
| `RegisterAppID(appID, displayName string) error` | Register a per-user AUMID so toasts carry your app name. |
| `UnregisterAppID(appID string) error` | Remove that registration. No-op if absent. |

`Push` validates before doing any COM work, so a malformed `Notification`
costs nothing. Validation failures wrap `ErrInvalidNotification`; every
function returns `ErrUnsupported` on non-Windows platforms.

```go
if errors.Is(err, toast.ErrInvalidNotification) {
    // bad input — inspect err for the offending field
}
```

## Buttons

Buttons are `activationType="protocol"` actions: clicking one opens its
`Arguments` URI. A Go process cannot receive the click directly without AUMID
registration plus a COM activation handler, so buttons typically point at a
local HTTP server that applies the decision.

## App identity

Toasts require an AppUserModelID. `Notification.AppID` defaults to
`DefaultAppID` — PowerShell's AUMID, which needs no registration but displays
"Windows PowerShell" as the app name and shows no custom icon.

To use your own name, register once:

```go
toast.RegisterAppID("com.example.myapp", "My App")
toast.Push(toast.Notification{AppID: "com.example.myapp", Title: "hi"})
```

This writes a per-user registry `DisplayName`. A Start-menu shortcut is not
required to *display* toasts — only to receive click-activation callbacks.

## Security

Text fields (`Title`, `Message`, `Icon`, action labels) are sanitized and
escaped: hostile text in them cannot alter the toast XML.

`ActivationArguments` and `Action.Arguments` are the exception. They are
validated only as absolute URIs, and a click passes them to the shell, which
launches whatever handler is registered for the scheme. **Treat those two
fields as trusted input.** Full details and reporting instructions are in
[SECURITY.md](SECURITY.md).

## Requirements

- Windows 10 or 11 to display toasts. Other platforms compile and return
  `ErrUnsupported`, so cross-platform builds need no build tags.
- Go 1.25.12 or newer.

## Credits

COM technique based on [valinet's plain-C toast](https://gist.github.com/valinet/3283c79ba35fc8f103c747c8adbb6b23).
Interface GUIDs come from the Windows SDK headers.

## License

MIT — see [LICENSE](LICENSE).
