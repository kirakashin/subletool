//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os"
)

// The native window is Windows-only for now; elsewhere SubLETool runs in the browser.
const windowSupported = false

func runWindow(string, func() bool) error {
	return errors.New("app window is not supported on this OS yet")
}

func activateExisting() bool { return false }

func closeWindow() {}

func relaunch(string, []string) error { return errors.ErrUnsupported }

func attachParentConsole() bool { return true }

func showError(title, text string) { fmt.Fprintf(os.Stderr, "%s: %s\n", title, text) }

// appDataBase is the per-user folder that holds the app's data folder (~/.config, ~/Library/Application Support).
func appDataBase() string {
	if d, err := os.UserConfigDir(); err == nil {
		return d
	}
	return os.TempDir()
}
