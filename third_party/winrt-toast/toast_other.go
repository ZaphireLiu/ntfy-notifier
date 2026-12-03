//go:build !windows

package toast

// Push is unsupported on non-Windows platforms.
func Push(n Notification) error {
	return ErrUnsupported
}

// RegisterAppID is unsupported on non-Windows platforms.
func RegisterAppID(string, string) error { return ErrUnsupported }

// UnregisterAppID is unsupported on non-Windows platforms.
func UnregisterAppID(string) error { return ErrUnsupported }

// Remove is unsupported on non-Windows platforms.
func Remove(string, string, string) error { return ErrUnsupported }

// RemoveGroup is unsupported on non-Windows platforms.
func RemoveGroup(string, string) error { return ErrUnsupported }

// Clear is unsupported on non-Windows platforms.
func Clear(string) error { return ErrUnsupported }
