# Changelog

All notable changes to this project are documented here. Format follows
[Keep a Changelog](https://keepachangelog.com/en/1.0.0/).

## [v1.2.0] - 2026-08-07

### Added
- **`cmd/winrt-toast`**: a CLI wrapper over the library, for shell scripts and
  for trying it without writing Go. Supports title/message, `-icon`, `-audio`,
  `-duration`, repeatable `-action Label=URI`, `-launch`, `-app-id`, and
  `-register`/`-unregister`. Exits 0 on success, 1 on error, 2 on bad usage.
  Install with `go install github.com/mtunjic/winrt-toast/cmd/winrt-toast@latest`.
- CI builds `windows/amd64` and `windows/arm64` binaries on tag pushes and
  attaches them, with a checksums file, to the GitHub release. The job also
  fills in release notes from this changelog, using the workflow's own
  `GITHUB_TOKEN` rather than a personal access token.

### Fixed
- Added `.gitattributes` (`* text=auto eol=lf`). Without it, Windows CI
  checkouts converted every file to CRLF, which `gofmt` reports as unformatted
  — the formatting job failed on `windows-latest` for all `.go` files,
  including untouched ones. Pre-existing; it first surfaced when CI ran for
  v1.1.0.

## [v1.1.0] - 2026-08-07

Hardening release from a full review of the Go sources. No API was removed, but
`Validate` is stricter (see **Changed**), so this is a minor bump.

### Security
- **Fixed attribute injection via `Duration`.** `buildXML` sanitized the
  `duration` value but, unlike every other attribute, never escaped it before
  writing it into the `<toast>` tag. Because `Duration` is an exported string
  type, a caller could put any value in it: `Duration("short\" launch=\"...")`
  closed the attribute and injected a second one, letting an attacker who
  controls that field set an arbitrary `launch` protocol target. Exploiting it
  requires the application to route untrusted data into `Duration`, which is an
  unlikely shape for a display-time field — so real-world impact is low — but
  the payload was fully unescaped. `duration` now goes through `xmlEscape`, and
  `Validate` rejects out-of-schema values outright.
- Closed the test gap that hid it: `FuzzBuildXML` and `TestInjectionInert`
  covered `Title`, `Message`, `Icon` and action fields, but never `Duration` or
  `Audio`. Both are now fuzzed.
- `combase.dll` is loaded with `windows.NewLazySystemDLL` instead of
  `syscall.NewLazyDLL`, restricting resolution to System32 and removing the
  application directory from the DLL search path.
- Documented the trust boundary in the package docs: `ActivationArguments` and
  `Action.Arguments` are validated only as absolute URIs and are handed to the
  shell on click, so any registered protocol handler can be launched. Callers
  relaying untrusted URIs must apply their own scheme allowlist.

### Fixed
- **`Push` now pins its goroutine with `runtime.LockOSThread`.** WinRT apartment
  state is per-OS-thread, but nothing stopped the scheduler from migrating the
  goroutine between `RoInitialize` and the later COM calls, which would leave
  them running on an uninitialized thread and fail with `CO_E_NOTINITIALIZED`.
  This was an intermittent, load-dependent failure.
- **`Push` works from STA threads.** `RoInitialize` returns `RPC_E_CHANGED_MODE`
  when the calling thread is already a single-threaded apartment — the norm in
  any GUI application — and that was treated as fatal, so `Push` failed for
  every GUI consumer. `RPC_E_CHANGED_MODE` and `S_FALSE` are now accepted.
- **`unsafe.Pointer` to `uintptr` conversions moved inside the syscall
  expression.** COM out-pointers were converted in the caller and passed through
  a `[]uintptr`, violating rule 5 of the `unsafe` package: the compiler neither
  kept the pointee alive nor pinned it, and a stack growth inside the wrapper
  would have left the callee writing through a stale address. Added `callOut`
  and rewrote `qi` plus the `combase` wrappers to convert in place.
- A missing WinRT export no longer panics inside `LazyProc`. Entry points are
  resolved once and reported as an error wrapping `ErrUnsupported`, so Windows 7
  and Wine fail the way the platform contract promises.
- `UnregisterAppID` matches the not-found case with `errors.Is` rather than an
  `==` comparison against `syscall.ERROR_FILE_NOT_FOUND`.

### Added
- `ErrInvalidNotification`: every validation failure now wraps it, so callers
  can use `errors.Is` instead of matching error strings.
- `Validate` checks `Duration` (must be `DurationShort` or `DurationLong`),
  `Audio` (must be `AudioSilent` or an `ms-winsoundevent:` URI), and `Icon`
  (must be an absolute Windows path or a URI).
- COM failures return an error unwrapping to `windows.Errno`, so specific
  HRESULTs are matchable with `errors.Is` and render with the OS message text.

### Changed
- **Stricter validation.** Values that previously passed silently now return an
  error: out-of-schema `Duration` and `Audio`, and relative `Icon` paths.
  The `Icon` check is the most likely to surface existing bugs — Windows
  silently ignores a relative image `src`, so those toasts were already
  rendering without a logo. Icon path rules are spelled out rather than taken
  from `path/filepath`, so validation behaves identically on every `GOOS`.
- `FuzzBuildXML` takes a second fuzzed argument; the two seed corpus entries in
  `testdata/fuzz/FuzzBuildXML` gained a matching second value.
- `slotFirstMethod` split into `slotLoadXML`, `slotCreateToastNotification` and
  `slotShow` (all still slot 6, on three different interfaces).
- Removed the redundant `Validate` call in `Push`; `buildXML` already validates.
- `xmlEscape`'s `strings.Replacer` is built once at package level.
- Corrected the package doc, which still credited `github.com/go-ole/go-ole`
  after v0.3.0 removed that dependency.

## [v1.0.0] - 2026-08-06

First stable release. The public API is frozen and committed to under semantic
versioning; breaking changes will require v2.

- No change to the API surface since v0.3.0.
- Added `SECURITY.md` (reporting policy + threat model).
- Dependency posture: only `golang.org/x/sys`; govulncheck clean under the
  patched toolchain.

## [v0.3.0] - 2026-08-06

### Changed
- **Removed the `go-ole` dependency.** WinRT activation/HSTRING helpers are
  now implemented directly via `combase.dll` syscalls
  (`winrt_windows.go`); the library has no third-party dependencies other
  than `golang.org/x/sys`. Fixes `newHString`'s NUL-terminator length bug
  that broke `RoActivateInstance`.
- Bumped `go` directive to 1.25.12 (patched `net/url` + `os` stdlib) and
  `x/sys` to v0.44.0 (GO-2026-5024); govulncheck is fully clean.

## [v0.2.0] - 2026-08-06

### Added
- `RegisterAppID(appID, displayName)` / `UnregisterAppID(appID)`: register a
  per-user AUMID (registry `DisplayName`) so toasts show your app name instead
  of the PowerShell fallback. No Start-menu shortcut required for display.
  `ErrUnsupported` on non-Windows.

## [v0.1.1] - 2026-08-06

### Changed
- Lowered `go` directive to Go 1.25 and pinned `x/sys` v0.42.0 (matches
  netblocker) so consumers aren't forced onto Go 1.26.
- Added CI: test matrix (linux/windows/macos), cross-compile (6 targets),
  and a security job (gosec + govulncheck).

## [v0.1.0] - 2026-08-06

### Added
- Native Windows toasts via WinRT COM (`go-ole`), no PowerShell subprocess.
- `toast.Push` / `toast.Notify`, action buttons, icon, audio, duration.
- `ErrUnsupported` on non-Windows platforms.
- Security hardening: UTF-8/XML sanitization, CDATA + attribute escaping,
  absolute-URI validation, `FuzzBuildXML` + injection tests, gosec-clean
  raw-COM audit.

[v0.1.0]: https://github.com/mtunjic/winrt-toast/compare/v0.1.0
[v0.1.1]: https://github.com/mtunjic/winrt-toast/compare/v0.1.0...v0.1.1
[v0.2.0]: https://github.com/mtunjic/winrt-toast/compare/v0.1.1...v0.2.0
[v0.3.0]: https://github.com/mtunjic/winrt-toast/compare/v0.2.0...v0.3.0
[v1.0.0]: https://github.com/mtunjic/winrt-toast/compare/v0.3.0...v1.0.0
[v1.1.0]: https://github.com/mtunjic/winrt-toast/compare/v1.0.0...v1.1.0
[v1.2.0]: https://github.com/mtunjic/winrt-toast/compare/v1.1.0...v1.2.0
