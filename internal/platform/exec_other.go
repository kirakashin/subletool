//go:build !windows

package platform

import "os/exec"

// HideConsole is a no-op outside Windows: child processes never get their own window.
func HideConsole(*exec.Cmd) {}
