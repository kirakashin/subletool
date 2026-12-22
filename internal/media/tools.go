package media

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// bundledDir is the folder next to the program that holds ffmpeg/ffprobe in the "_full" archives.
const bundledDir = "ffmpeg"

// exeDir is the folder of the running program ("" if unknown); replaced in tests.
var exeDir = func() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return filepath.Dir(exe)
}

// findTool returns the path of ffmpeg/ffprobe: the copy shipped with SubLETool, else the one in PATH.
// The error carries install instructions.
func findTool(name string) (string, error) {
	if dir := exeDir(); dir != "" {
		file := name
		if runtime.GOOS == "windows" {
			file += ".exe"
		}
		p := filepath.Join(dir, bundledDir, file)
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			return p, nil
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	var hint string
	switch runtime.GOOS {
	case "windows":
		hint = "download the SubLETool archive with \"_full\" in its name (ffmpeg included), or run: winget install ffmpeg"
	case "darwin":
		hint = "brew install ffmpeg"
	default:
		hint = "sudo apt install ffmpeg (or your distro's package manager)"
	}
	return "", fmt.Errorf("%s not found — %s, then restart SubLETool", name, hint)
}
