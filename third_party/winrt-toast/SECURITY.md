# Security Policy

## Reporting a vulnerability

Please **do not** open a public issue for security bugs.

Report privately to <marko.tunjic@live.com>, or open a
[private advisory](https://github.com/mtunjic/winrt-toast/security/advisories/new).
Include a minimal reproducer and the affected versions. You can expect an
initial response within a few days.

## Supported versions

| Version | Supported |
|---|---|
| 1.1.x | Yes |
| < 1.1 | No |

Only the latest release line receives fixes.

## Threat model

**Displaying a toast is inert.** Rendering executes no code, touches no files,
and changes no privileges. The primary input is the XML payload handed to the
Windows notification platform, so the main risk is a caller-supplied string
escaping its context and rewriting that payload.

**Clicking a toast is not inert.** Toasts use `activationType="protocol"`, so a
click hands the relevant URI to the shell, which starts whatever handler is
registered for its scheme.

### Trust boundary

| Field | Handling |
|---|---|
| `Title`, `Message` | Sanitized, wrapped in CDATA (`]]>` rejected). Safe for untrusted text. |
| `Icon`, action `Label` | Sanitized and attribute-escaped. Safe for untrusted text. |
| `Duration`, `Audio` | Validated against the toast schema, then escaped. |
| `ActivationArguments`, `Action.Arguments` | **Validated only as absolute URIs. Any scheme is accepted, and a click passes the value to the shell.** |

Treat `ActivationArguments` and `Action.Arguments` as trusted input. If your
application relays URIs from an untrusted source, check the scheme against your
own allowlist before assigning it. Keep remote-derived strings such as
hostnames in `Title` or `Message`, where they are fully neutralized.

### Hardening

**Payload construction**

- All strings are normalized to valid UTF-8, and runes illegal in XML 1.0 are
  replaced (`sanitizeXMLString`).
- `Title` and `Message` are emitted as CDATA; the `]]>` sequence is rejected.
- Every attribute value is XML-escaped.
- `Duration`, `Audio`, and `Icon` are validated rather than trusted. Their Go
  types are plain strings, so a caller can set them to anything.

**Native interop**

- No untrusted data ever becomes a pointer.
- Every `unsafe.Pointer`-to-`uintptr` conversion happens inside the
  `syscall.SyscallN` argument list, as rule 5 of the `unsafe` package requires,
  so the runtime keeps and pins the referenced memory across the call.
- `combase.dll` is loaded via `windows.NewLazySystemDLL`, restricting
  resolution to System32 and removing the application directory from the DLL
  search path.
- Raw-COM `unsafe` usage is annotated and reviewed under gosec.

**Verification**

- `FuzzBuildXML` and `TestInjectionInert` assert the generated XML is always
  well-formed with no injected elements or attributes, across every
  caller-settable string field.
- CI runs `go vet`, the test suite (which includes the fuzz seed corpus) on
  Linux, Windows, and macOS, a six-target cross-compile, plus gosec and
  govulncheck. Extended fuzzing is run manually:

  ```bash
  go test -run FuzzBuildXML -fuzz FuzzBuildXML -fuzztime 5m .
  ```

### Known limitations

- Windows-only. Every entry point returns `ErrUnsupported` elsewhere.
- The library does not restrict protocol schemes in `Arguments` — see
  **Trust boundary**.
- A Go process cannot receive a button click directly without AppUserModelID
  registration plus a COM activation handler, which is why buttons are
  protocol actions.
- The fallback AppID displays "Windows PowerShell" as the app name. That is the
  AUMID's display name, not a PowerShell process.
- `RegisterAppID` writes to `HKCU\Software\Classes\AppUserModelId`. It needs no
  elevation and affects only the current user.
- Dependencies are limited to `golang.org/x/sys`. The `go` directive and
  `x/sys` are kept on patched versions so govulncheck reports nothing.

## Past advisories

### v1.1.0 — attribute injection via `Duration`

The `duration` attribute was sanitized but not XML-escaped before being written
into the `<toast>` element. Because `Duration` is an exported string type, a
caller-controlled value could close the attribute and inject another one,
including an arbitrary `launch` protocol target.

- **Affected:** v0.1.0 through v1.0.0. **Fixed in:** v1.1.0.
- **Impact:** Low. Reachable only by an application that routes untrusted data
  into `Duration`, an unusual shape for a display-time field.
- **Fix:** the value is now escaped, and `Validate` rejects anything other than
  `DurationShort` or `DurationLong`. `Duration` and `Audio` were not covered by
  the fuzz target at the time; both are now.
