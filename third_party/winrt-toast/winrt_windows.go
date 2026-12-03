//go:build windows

package toast

import (
	"fmt"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Minimal WinRT helpers via combase.dll, so winrt-toast has no third-party
// dependency for activation/HSTRING work.
//
// NewLazySystemDLL (not syscall.NewLazyDLL) resolves combase.dll from System32
// only, taking the application directory out of the DLL search path.
var (
	modcombase                 = windows.NewLazySystemDLL("combase.dll")
	procRoInitialize           = modcombase.NewProc("RoInitialize")
	procRoActivateInstance     = modcombase.NewProc("RoActivateInstance")
	procRoGetActivationFactory = modcombase.NewProc("RoGetActivationFactory")
	procWindowsCreateString    = modcombase.NewProc("WindowsCreateString")
	procWindowsDeleteString    = modcombase.NewProc("WindowsDeleteString")
)

// HRESULTs we treat specially, kept in their unsigned form to avoid
// hand-computed two's-complement constants.
const (
	sFalse          uint32 = 0x00000001 // already initialized on this thread
	rpcEChangedMode uint32 = 0x80010106 // thread is already in a different apartment

	roInitMultithread = 1 // RO_INIT_MULTITHREADED
)

// winrtAvailable reports whether every combase entry point we need resolved.
// LazyProc.Addr panics when the export is missing, so this is checked once up
// front and reported as an ordinary error instead (Windows 7, Wine, etc.).
var winrtAvailable = sync.OnceValue(func() error {
	for _, p := range []*windows.LazyProc{
		procRoInitialize, procRoActivateInstance, procRoGetActivationFactory,
		procWindowsCreateString, procWindowsDeleteString,
	} {
		if err := p.Find(); err != nil {
			return fmt.Errorf("toast: %w: combase.dll!%s: %w", ErrUnsupported, p.Name, err)
		}
	}
	return nil
})

// hresultError is a failed HRESULT. It unwraps to a windows.Errno so callers
// can match specific COM failures with errors.Is.
type hresultError struct {
	op string
	hr int32
}

func (e *hresultError) Error() string {
	// #nosec G115 -- HRESULT is a 32-bit signed value; re-widening for display
	return fmt.Sprintf("toast: %s: 0x%08X: %v", e.op, uint32(e.hr), e.Unwrap())
}

func (e *hresultError) Unwrap() error {
	return windows.Errno(uint32(e.hr)) // #nosec G115 -- HRESULT is a 32-bit signed value
}

// checkHR converts a syscall return value into an error when the HRESULT
// indicates failure.
func checkHR(op string, r uintptr) error {
	if hr := int32(r); hr < 0 { // #nosec G115 -- HRESULT is a 32-bit signed value
		return &hresultError{op: op, hr: hr}
	}
	return nil
}

// hstring is a Windows HSTRING handle.
type hstring uintptr

func newHString(s string) (hstring, error) {
	u, err := windows.UTF16FromString(s)
	if err != nil {
		return 0, fmt.Errorf("toast: WindowsCreateString: %w", err)
	}
	// windows.UTF16FromString appends a terminating NUL; WindowsCreateString's
	// length is the number of UTF-16 code units excluding the NUL.
	length := len(u) - 1
	var h hstring
	// The unsafe.Pointer -> uintptr conversions must stay inside this call
	// expression so the compiler keeps u and h alive and pins them across it.
	r, _, _ := syscall.SyscallN(procWindowsCreateString.Addr(),
		uintptr(unsafe.Pointer(&u[0])), // #nosec G103 -- audited: local UTF-16 buffer
		uintptr(length),
		uintptr(unsafe.Pointer(&h)), // #nosec G103 -- audited: local out-slot
	)
	if err := checkHR("WindowsCreateString", r); err != nil {
		return 0, err
	}
	return h, nil
}

func (h hstring) delete() {
	if h != 0 {
		//nolint:errcheck // deletion cannot meaningfully fail or be handled
		_, _, _ = syscall.SyscallN(procWindowsDeleteString.Addr(), uintptr(h))
	}
}

// roInitialize initializes the Windows Runtime on the current thread as
// multithreaded. The caller must already hold the thread via
// runtime.LockOSThread, since apartment state is per-thread.
func roInitialize() error {
	r, _, _ := syscall.SyscallN(procRoInitialize.Addr(), roInitMultithread)
	// S_FALSE means this thread was already initialized. RPC_E_CHANGED_MODE
	// means it is already in a single-threaded apartment - normal inside GUI
	// apps, and still perfectly usable for showing a toast.
	if hr := uint32(r); hr == sFalse || hr == rpcEChangedMode { // #nosec G115 -- HRESULT is a 32-bit value
		return nil
	}
	return checkHR("RoInitialize", r)
}

// roActivateInstance returns the activated instance as an IInspectable pointer.
func roActivateInstance(classID string) (unsafe.Pointer, error) {
	h, err := newHString(classID)
	if err != nil {
		return nil, err
	}
	defer h.delete()

	var instance unsafe.Pointer
	r, _, _ := syscall.SyscallN(procRoActivateInstance.Addr(),
		uintptr(h),
		uintptr(unsafe.Pointer(&instance)), // #nosec G103 -- audited COM out-pointer
	)
	if err := checkHR("RoActivateInstance("+classID+")", r); err != nil {
		return nil, err
	}
	return instance, nil
}

// roGetActivationFactory returns the activation factory for the given
// interface ID.
func roGetActivationFactory(classID string, iid *windows.GUID) (unsafe.Pointer, error) {
	h, err := newHString(classID)
	if err != nil {
		return nil, err
	}
	defer h.delete()

	var factory unsafe.Pointer
	r, _, _ := syscall.SyscallN(procRoGetActivationFactory.Addr(),
		uintptr(h),
		uintptr(unsafe.Pointer(iid)),      // #nosec G103 -- audited GUID pointer
		uintptr(unsafe.Pointer(&factory)), // #nosec G103 -- audited COM out-pointer
	)
	if err := checkHR("RoGetActivationFactory("+classID+")", r); err != nil {
		return nil, err
	}
	return factory, nil
}
