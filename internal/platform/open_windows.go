package platform

import (
	"os/exec"
	"syscall"
)

// OpenBrowser opens url in the default browser.
func OpenBrowser(url string) error {
	// rundll32 avoids cmd.exe, which would interpret '&' in the URL's query string.
	cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Start()
}
