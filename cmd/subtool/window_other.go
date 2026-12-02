//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// The native window is Windows-only for now; elsewhere SubTool runs in the browser.
const windowSupported = false

func runWindow(string) error { return errors.New("app window is not supported on this OS yet") }

func attachParentConsole() bool { return true }

func showError(title, text string) { fmt.Fprintf(os.Stderr, "%s: %s\n", title, text) }

func appDataDir() string {
	if d, err := os.UserConfigDir(); err == nil {
		return filepath.Join(d, "SubTool")
	}
	return filepath.Join(os.TempDir(), "SubTool")
}
