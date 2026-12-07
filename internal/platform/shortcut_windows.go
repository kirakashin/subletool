package platform

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ShortcutsSupported reports whether CreateShortcut works on this OS.
const ShortcutsSupported = true

// CreateShortcut creates (or updates) a "SubLETool" shortcut to the running executable
// in the Start menu ("startmenu") or on the desktop ("desktop") and returns its path.
// It uses the WScript.Shell COM object via PowerShell; paths travel in environment
// variables, never inside the script text.
func CreateShortcut(where string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	var folder string
	switch where {
	case "startmenu":
		folder = `[Environment]::GetFolderPath('Programs')`
	case "desktop":
		folder = `[Environment]::GetFolderPath('Desktop')` // follows OneDrive redirection
	default:
		return "", fmt.Errorf("unknown shortcut location %q", where)
	}
	return createShortcut(folder, exe)
}

// createShortcut writes SubLETool.lnk → exe into the folder given as a PowerShell expression.
func createShortcut(folderExpr, exe string) (string, error) {
	script := `$ErrorActionPreference = 'Stop'
$lnk = Join-Path (` + folderExpr + `) 'SubLETool.lnk'
$s = (New-Object -ComObject WScript.Shell).CreateShortcut($lnk)
$s.TargetPath = $env:SUBLETOOL_EXE
$s.WorkingDirectory = Split-Path $env:SUBLETOOL_EXE
$s.IconLocation = $env:SUBLETOOL_EXE + ',0'
$s.Description = 'SubLETool — subtitle translator'
$s.Save()
Write-Output $lnk`
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Env = append(os.Environ(), "SUBLETOOL_EXE="+exe)
	HideConsole(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("shortcut: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}
