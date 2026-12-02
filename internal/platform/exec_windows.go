package platform

import (
	"os/exec"
	"syscall"
)

// HideConsole stops a console child process (ffmpeg, ffprobe) from opening its own
// console window. The release build is a GUI app without a console, so otherwise
// Windows creates a new, flashing console window for every child.
func HideConsole(cmd *exec.Cmd) {
	const createNoWindow = 0x08000000
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}
