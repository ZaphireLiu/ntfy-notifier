//go:build windows

package toast

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// WinRT interface IDs and vtable layouts (after IUnknown slots 0-2 and
// IInspectable slots 3-5, interface methods start at slot 6).
// Reference: valinet, "Send a toast notification in Windows 10 ... in PLAIN C"
// (MIT); interface GUIDs from the Windows SDK headers.
var (
	iidToastManagerStatics  = mustGUID("{50AC103F-D235-4598-BBEF-98FE4D1A3AD4}")
	iidToastManagerStatics2 = mustGUID("{7AB93C52-0E48-4750-BA9D-1A4113981847}")
	iidToastFactory         = mustGUID("{04124B20-82C6-4229-B109-FD9ED4662B53}")
	iidToastNotification2   = mustGUID("{9DFB9FD1-143A-490E-90BF-B9FBA7132DE7}")
	iidXMLDocumentIO        = mustGUID("{6CD0E74E-EE65-4489-9EBF-CA43E87BA637}")
)

func mustGUID(s string) windows.GUID {
	g, err := windows.GUIDFromString(s)
	if err != nil {
		panic("toast: bad interface GUID " + s)
	}
	return g
}

const (
	slotQueryInterface = 0
	slotRelease        = 2

	// Slot 6 is the first interface-specific method; it means a different
	// method on each interface below.
	slotLoadXML                 = 6 // IXmlDocumentIO.LoadXml(HSTRING)
	slotCreateToastNotification = 6 // IToastNotificationFactory.CreateToastNotification(IXmlDocument, **IToastNotification)
	slotShow                    = 6 // IToastNotifier.Show(IToastNotification)

	// IToastNotificationManagerStatics:
	//   slot 6 = CreateToastNotifier()
	//   slot 7 = CreateToastNotifierWithId(HSTRING)
	slotCreateToastNotifierWithID = 7

	// IToastNotification2 (IInspectable slots 0-5 precede these):
	//   slot 6 = put_Tag(HSTRING)
	//   slot 7 = get_Tag()
	//   slot 8 = put_Group(HSTRING)
	slotPutTag   = 6
	slotPutGroup = 8

	// IToastNotificationManagerStatics2:
	//   slot 6 = get_History()
	slotGetHistory = 6

	// IToastNotificationHistory:
	//   slot 6 = RemoveGroup(HSTRING)
	//   slot 7 = RemoveGroupWithId(HSTRING, HSTRING)
	//   slot 8 = RemoveGroupedTagWithId(HSTRING, HSTRING, HSTRING)
	//   slot 9 = RemoveGroupedTag(HSTRING, HSTRING)
	//   slot 10 = Remove(HSTRING)
	//   slot 11 = Clear()
	//   slot 12 = ClearWithId(HSTRING)
	slotRemoveGroupWithID      = 7
	slotRemoveGroupedTagWithID = 8
	slotClearWithID            = 12
)

// vtblFn returns the function pointer at slot in obj's vtable.
func vtblFn(obj unsafe.Pointer, slot uint32) uintptr {
	vtbl := *(*unsafe.Pointer)(obj)
	return *(*uintptr)(unsafe.Add(vtbl, uintptr(slot)*unsafe.Sizeof(uintptr(0))))
}

func comOp(slot uint32) string {
	return fmt.Sprintf("COM call at vtable slot %d", slot)
}

// call invokes a vtable method taking only by-value arguments.
//
// Methods with out-parameters must use callOut instead: the unsafe.Pointer to
// uintptr conversion has to appear syntactically inside the syscall.SyscallN
// argument list, otherwise the compiler neither keeps the pointee alive nor
// pins it, and a stack growth in between would leave the callee writing
// through a stale address.
func call(obj unsafe.Pointer, slot uint32, args ...uintptr) error {
	all := make([]uintptr, 0, len(args)+1)
	all = append(all, uintptr(obj))
	all = append(all, args...)
	r, _, _ := syscall.SyscallN(vtblFn(obj, slot), all...)
	return checkHR(comOp(slot), r)
}

// callOut invokes a vtable method whose final argument is an out-pointer that
// receives a COM interface pointer.
func callOut(obj unsafe.Pointer, slot uint32, arg uintptr, out *unsafe.Pointer) error {
	r, _, _ := syscall.SyscallN(vtblFn(obj, slot),
		uintptr(obj),
		arg,
		uintptr(unsafe.Pointer(out)), // #nosec G103 -- audited COM out-pointer, converted in place
	)
	return checkHR(comOp(slot), r)
}

// callGet invokes a getter whose only argument is an out-pointer.
func callGet(obj unsafe.Pointer, slot uint32, out *unsafe.Pointer) error {
	r, _, _ := syscall.SyscallN(vtblFn(obj, slot),
		uintptr(obj),
		uintptr(unsafe.Pointer(out)), // #nosec G103 -- audited COM out-pointer, converted in place
	)
	return checkHR(comOp(slot), r)
}

// putHString creates a temporary HSTRING and passes it to a property setter.
func putHString(obj unsafe.Pointer, slot uint32, value string) error {
	h, err := newHString(value)
	if err != nil {
		return err
	}
	defer h.delete()
	return call(obj, slot, uintptr(h))
}

func qi(obj unsafe.Pointer, iid *windows.GUID) (unsafe.Pointer, error) {
	var out unsafe.Pointer
	r, _, _ := syscall.SyscallN(vtblFn(obj, slotQueryInterface),
		uintptr(obj),
		uintptr(unsafe.Pointer(iid)),  // #nosec G103 -- audited: package-level GUID
		uintptr(unsafe.Pointer(&out)), // #nosec G103 -- audited COM out-pointer, converted in place
	)
	if err := checkHR("QueryInterface", r); err != nil {
		return nil, err
	}
	return out, nil
}

func release(obj unsafe.Pointer) {
	if obj != nil {
		_ = call(obj, slotRelease)
	}
}

// Push shows the toast natively via WinRT COM (no PowerShell subprocess).
//
// Push pins its goroutine to the current OS thread for the duration of the
// call: WinRT apartment state is per-thread, so letting the scheduler migrate
// the goroutine mid-sequence would leave the later COM calls running on an
// uninitialized thread.
func Push(n Notification) error {
	if err := winrtAvailable(); err != nil {
		return err
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if err := roInitialize(); err != nil {
		return err
	}

	// buildXML validates n.
	xml, err := buildXML(n)
	if err != nil {
		return err
	}
	xmlH, err := newHString(xml)
	if err != nil {
		return fmt.Errorf("toast: NewHString: %w", err)
	}
	defer xmlH.delete()
	appIDH, err := newHString(n.appID())
	if err != nil {
		return fmt.Errorf("toast: NewHString: %w", err)
	}
	defer appIDH.delete()

	// Windows.Data.Xml.Dom.XmlDocument -> IXmlDocumentIO.LoadXml
	doc, err := roActivateInstance("Windows.Data.Xml.Dom.XmlDocument")
	if err != nil {
		return err
	}
	defer release(doc)
	docIO, err := qi(doc, &iidXMLDocumentIO)
	if err != nil {
		return fmt.Errorf("toast: QI IXmlDocumentIO: %w", err)
	}
	defer release(docIO)
	if err := call(docIO, slotLoadXML, uintptr(xmlH)); err != nil {
		return fmt.Errorf("toast: LoadXml: %w", err)
	}

	// ToastNotificationManager statics -> CreateToastNotifierWithId
	statics, err := roGetActivationFactory("Windows.UI.Notifications.ToastNotificationManager", &iidToastManagerStatics)
	if err != nil {
		return err
	}
	defer release(statics)
	var notifier unsafe.Pointer
	if err := callOut(statics, slotCreateToastNotifierWithID, uintptr(appIDH), &notifier); err != nil {
		return fmt.Errorf("toast: CreateToastNotifierWithId: %w", err)
	}
	defer release(notifier)

	// ToastNotification factory -> CreateToastNotification(xml, &toast)
	factory, err := roGetActivationFactory("Windows.UI.Notifications.ToastNotification", &iidToastFactory)
	if err != nil {
		return err
	}
	defer release(factory)
	var toastObj unsafe.Pointer
	if err := callOut(factory, slotCreateToastNotification, uintptr(doc), &toastObj); err != nil {
		return fmt.Errorf("toast: CreateToastNotification: %w", err)
	}
	defer release(toastObj)

	// Tag and Group are properties on ToastNotification, not XML attributes.
	if n.Tag != "" || n.Group != "" {
		toast2, err := qi(toastObj, &iidToastNotification2)
		if err != nil {
			return fmt.Errorf("toast: QI IToastNotification2: %w", err)
		}
		defer release(toast2)
		if n.Tag != "" {
			if err := putHString(toast2, slotPutTag, n.Tag); err != nil {
				return fmt.Errorf("toast: set Tag: %w", err)
			}
		}
		if n.Group != "" {
			if err := putHString(toast2, slotPutGroup, n.Group); err != nil {
				return fmt.Errorf("toast: set Group: %w", err)
			}
		}
	}

	// ToastNotifier.Show
	if err := call(notifier, slotShow, uintptr(toastObj)); err != nil {
		return fmt.Errorf("toast: Show: %w", err)
	}
	return nil
}

// Remove deletes the notification identified by tag and group from Action
// Center. appID must be the same AppUserModelID used to show the toast.
func Remove(tag, group, appID string) error {
	if tag == "" || group == "" || appID == "" {
		return invalidf("Remove requires non-empty tag, group, and appID")
	}
	if err := winrtAvailable(); err != nil {
		return err
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := roInitialize(); err != nil {
		return err
	}

	statics, err := roGetActivationFactory("Windows.UI.Notifications.ToastNotificationManager", &iidToastManagerStatics2)
	if err != nil {
		return err
	}
	defer release(statics)

	var history unsafe.Pointer
	if err := callGet(statics, slotGetHistory, &history); err != nil {
		return fmt.Errorf("toast: get History: %w", err)
	}
	defer release(history)

	tagH, err := newHString(tag)
	if err != nil {
		return err
	}
	defer tagH.delete()
	groupH, err := newHString(group)
	if err != nil {
		return err
	}
	defer groupH.delete()
	appH, err := newHString(appID)
	if err != nil {
		return err
	}
	defer appH.delete()

	if err := call(history, slotRemoveGroupedTagWithID, uintptr(tagH), uintptr(groupH), uintptr(appH)); err != nil {
		return fmt.Errorf("toast: Remove: %w", err)
	}
	return nil
}

// RemoveGroup deletes every notification in group from Action Center.
func RemoveGroup(group, appID string) error {
	if group == "" || appID == "" {
		return invalidf("RemoveGroup requires non-empty group and appID")
	}
	if err := winrtAvailable(); err != nil {
		return err
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := roInitialize(); err != nil {
		return err
	}

	statics, err := roGetActivationFactory("Windows.UI.Notifications.ToastNotificationManager", &iidToastManagerStatics2)
	if err != nil {
		return err
	}
	defer release(statics)

	var history unsafe.Pointer
	if err := callGet(statics, slotGetHistory, &history); err != nil {
		return fmt.Errorf("toast: get History: %w", err)
	}
	defer release(history)

	groupH, err := newHString(group)
	if err != nil {
		return err
	}
	defer groupH.delete()
	appH, err := newHString(appID)
	if err != nil {
		return err
	}
	defer appH.delete()

	if err := call(history, slotRemoveGroupWithID, uintptr(groupH), uintptr(appH)); err != nil {
		return fmt.Errorf("toast: RemoveGroup: %w", err)
	}
	return nil
}

// Clear deletes all notifications for appID from Action Center.
func Clear(appID string) error {
	if appID == "" {
		return invalidf("Clear requires non-empty appID")
	}
	if err := winrtAvailable(); err != nil {
		return err
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := roInitialize(); err != nil {
		return err
	}

	statics, err := roGetActivationFactory("Windows.UI.Notifications.ToastNotificationManager", &iidToastManagerStatics2)
	if err != nil {
		return err
	}
	defer release(statics)

	var history unsafe.Pointer
	if err := callGet(statics, slotGetHistory, &history); err != nil {
		return fmt.Errorf("toast: get History: %w", err)
	}
	defer release(history)

	appH, err := newHString(appID)
	if err != nil {
		return err
	}
	defer appH.delete()

	if err := call(history, slotClearWithID, uintptr(appH)); err != nil {
		return fmt.Errorf("toast: Clear: %w", err)
	}
	return nil
}

// RegisterAppID registers an AppUserModelID with a display name so toasts can
// be shown under your own app name instead of the PowerShell fallback. It
// writes the per-user registry DisplayName; a Start-menu shortcut is NOT
// required to display toasts (only to receive click-activation callbacks).
func RegisterAppID(appID, displayName string) error {
	if strings.TrimSpace(appID) == "" {
		return invalidf("AppID is empty")
	}
	if displayName == "" {
		displayName = appID
	}
	key, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Classes\AppUserModelId\`+appID, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("toast: creating AppUserModelId registry key: %w", err)
	}
	defer func() { _ = key.Close() }()
	if err := key.SetStringValue("DisplayName", displayName); err != nil {
		return fmt.Errorf("toast: setting DisplayName: %w", err)
	}
	return nil
}

// UnregisterAppID removes the per-user registry registration for appID. It is
// a no-op when the key does not exist.
func UnregisterAppID(appID string) error {
	err := registry.DeleteKey(registry.CURRENT_USER, `Software\Classes\AppUserModelId\`+appID)
	if errors.Is(err, registry.ErrNotExist) || errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("toast: removing AppUserModelId registry key: %w", err)
	}
	return nil
}
