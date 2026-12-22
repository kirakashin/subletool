//go:build !windows && !darwin

package main

import (
	"errors"
	"fmt"
	"os"
)

// No native window here yet: SubLETool runs in the browser.
const windowSupported = false

const selfUpdateSupported = false

// windowHint tells how to get the window when it could not be opened.
const windowHint = ""

func runWindow(string, func() bool) error {
	return errors.New("app window is not supported on this OS yet")
}

func activateExisting() bool { return false }

func closeWindow() {}

func relaunch(string, []string) error { return errUnsupported }

func attachParentConsole() bool { return true }

func showError(title, text string) { fmt.Fprintf(os.Stderr, "%s: %s\n", title, text) }

// appDataBase is the per-user folder that holds the app's data folder (~/.config).
func appDataBase() string {
	if d, err := os.UserConfigDir(); err == nil {
		return d
	}
	return os.TempDir()
}
