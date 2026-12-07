//go:build !windows

package platform

import "errors"

// ShortcutsSupported reports whether CreateShortcut works on this OS.
const ShortcutsSupported = false

// CreateShortcut is Windows-only for now.
func CreateShortcut(string) (string, error) {
	return "", errors.New("shortcuts are only supported on Windows")
}
