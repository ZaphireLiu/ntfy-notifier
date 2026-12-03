//go:build windows

package toast

import (
	"errors"
	"os"
	"runtime"
	"testing"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// TestPushSmoke fires a real toast end-to-end (validates the COM vtable calls
// still work). Opt-in so `go test` and CI don't spam the desktop:
//
//	TOAST_SMOKE=1 go test -run TestPushSmoke ./...
func TestPushSmoke(t *testing.T) {
	if os.Getenv("TOAST_SMOKE") == "" {
		t.Skip("set TOAST_SMOKE=1 to fire a real toast")
	}
	err := Push(Notification{
		Title:   "winrt-toast smoke",
		Message: "if you can read this, the native COM toast works",
		Actions: []Action{{Label: "Open", Arguments: "http://127.0.0.1:8765/"}},
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestSTAThreadCompatible covers the case of a caller whose thread is already
// in a single-threaded apartment, as in any GUI app. RoInitialize then returns
// RPC_E_CHANGED_MODE, which is not a real failure and must not abort Push.
func TestSTAThreadCompatible(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// RPC_E_CHANGED_MODE here means the thread is already in the *other*
	// apartment (an earlier test in this binary may have left it MTA, since
	// nothing calls RoUninitialize). Either outcome puts us on a thread whose
	// mode differs from what roInitialize asks for, which is the point.
	err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED)
	if err != nil && !errors.Is(err, windows.Errno(rpcEChangedMode)) {
		t.Fatalf("CoInitializeEx(STA): %v", err)
	}
	if err == nil {
		defer windows.CoUninitialize()
	}

	if err := roInitialize(); err != nil {
		t.Fatalf("roInitialize must tolerate an STA thread, got: %v", err)
	}

	if os.Getenv("TOAST_SMOKE") == "" {
		t.Skip("set TOAST_SMOKE=1 to also fire a real toast from the STA thread")
	}
	if err := Push(Notification{Title: "winrt-toast STA", Message: "pushed from an STA thread"}); err != nil {
		t.Fatalf("Push from STA thread: %v", err)
	}
}

// TestWinRTAvailable checks the combase entry points resolve, so Push reports
// a missing WinRT as an error instead of panicking inside LazyProc.
func TestWinRTAvailable(t *testing.T) {
	if err := winrtAvailable(); err != nil {
		t.Fatalf("winrtAvailable: %v", err)
	}
}

// TestRegisterAppIDInvalid checks the sentinel is reachable from the Windows
// entry points too.
func TestRegisterAppIDInvalid(t *testing.T) {
	err := RegisterAppID("  ", "x")
	if !errors.Is(err, ErrInvalidNotification) {
		t.Fatalf("RegisterAppID(\"  \") = %v, want ErrInvalidNotification", err)
	}
}

// TestRegisterAppIDRoundTrip writes and reads back a per-user AUMID DisplayName,
// then removes it.
func TestRegisterAppIDRoundTrip(t *testing.T) {
	const appID = "nb-regtest-unit"
	if err := RegisterAppID(appID, "NB Unit Test"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := UnregisterAppID(appID); err != nil {
			t.Error(err)
		}
	}()

	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Classes\AppUserModelId\`+appID, registry.QUERY_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = k.Close() }()
	v, _, err := k.GetStringValue("DisplayName")
	if err != nil || v != "NB Unit Test" {
		t.Fatalf("DisplayName = %q, err=%v", v, err)
	}
}

// TestUnregisterAppIDMissing is a no-op for a key that does not exist.
func TestUnregisterAppIDMissing(t *testing.T) {
	if err := UnregisterAppID("nb-definitely-not-registered"); err != nil {
		t.Fatal(err)
	}
}
