package main

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"

	"github.com/kirakashin/subtool/internal/platform"
)

// The WebView2 window must be created and run on the same OS thread.
func init() { runtime.LockOSThread() }

const windowSupported = true

var errNoWebView2 = errors.New("Microsoft Edge WebView2 Runtime is not available")

// runWindow shows the UI at url in a native window and blocks until it is closed.
func runWindow(url string) error {
	width, height := windowSize()
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		AutoFocus: true,
		DataPath:  filepath.Join(appDataDir(), "WebView2"),
		WindowOptions: webview2.WindowOptions{
			Title:  "SubTool",
			Width:  width,
			Height: height,
			IconId: 1, // go-winres stores the app icon as group icon #1
			Center: true,
		},
	})
	if w == nil {
		return errNoWebView2
	}
	defer w.Destroy()
	platform.SetDialogOwner(uintptr(w.Window())) // file dialogs become modal to this window
	w.Navigate(url)
	w.Run()
	return nil
}

// appDataDir is %LOCALAPPDATA%\SubTool (WebView2 profile, log file).
func appDataDir() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "SubTool")
}

var (
	kernel32                  = syscall.NewLazyDLL("kernel32.dll")
	procAttachConsole         = kernel32.NewProc("AttachConsole")
	user32                    = syscall.NewLazyDLL("user32.dll")
	procMessageBoxW           = user32.NewProc("MessageBoxW")
	procGetDpiForSystem       = user32.NewProc("GetDpiForSystem")
	procSystemParametersInfoW = user32.NewProc("SystemParametersInfoW")
)

// Preferred window size in logical (100%-scale) pixels.
const prefWidth, prefHeight = 1100, 920

// windowSize returns the initial window size in physical pixels.
// The manifest makes the process per-monitor DPI aware, so window sizes are physical:
// scale the preferred size by the system DPI and keep it within 92% of the work area
// (e.g. on 2194×1234 at 175% a fixed 1180×860 showed only half of the UI).
func windowSize() (uint, uint) {
	scale := 1.0
	if procGetDpiForSystem.Find() == nil { // Windows 10 1607+
		if dpi, _, _ := procGetDpiForSystem.Call(); dpi > 0 {
			scale = float64(dpi) / 96
		}
	}
	w, h := prefWidth*scale, prefHeight*scale

	var work struct{ Left, Top, Right, Bottom int32 }
	const spiGetWorkArea = 0x0030
	if ok, _, _ := procSystemParametersInfoW.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&work)), 0); ok != 0 {
		w = min(w, 0.92*float64(work.Right-work.Left))
		h = min(h, 0.92*float64(work.Bottom-work.Top))
	}
	log.Printf("window: scale %.2f, work area %dx%d -> %.0fx%.0f px", scale, work.Right-work.Left, work.Bottom-work.Top, w, h)
	return uint(w), uint(h)
}

// attachParentConsole reconnects stdout/stderr to the terminal SubTool was started from.
// Release builds use the GUI subsystem (no console window on double-click),
// so without this `subtool -version` in a terminal would print nothing.
// Returns false when there is no parent console (started from Explorer).
func attachParentConsole() bool {
	if _, err := os.Stdout.Stat(); err == nil {
		return true // console-subsystem build, or output redirected to a file/pipe
	}
	const attachParentProcess = ^uintptr(0) // (DWORD)-1
	if r, _, _ := procAttachConsole.Call(attachParentProcess); r == 0 {
		return false
	}
	f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	os.Stdout, os.Stderr = f, f
	log.SetOutput(f) // log captured the old (invalid) stderr at init
	return true
}

// showError displays a message box; used when there is no console to print to.
func showError(title, text string) {
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(text)
	const mbIconWarning = 0x30
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), mbIconWarning)
}
