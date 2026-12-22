package main

// Window conveniences on Windows: a single app window, asking before closing while a
// translation runs, and remembering the window's size and position.

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

const windowTitle = "SubLETool"

var (
	procCreateMutexW       = kernel32.NewProc("CreateMutexW")
	procFindWindowW        = user32.NewProc("FindWindowW")
	procShowWindow         = user32.NewProc("ShowWindow")
	procIsIconic           = user32.NewProc("IsIconic")
	procSetForegroundWin   = user32.NewProc("SetForegroundWindow")
	procSwitchToThisWindow = user32.NewProc("SwitchToThisWindow")
	procSetWindowLongPtrW  = user32.NewProc("SetWindowLongPtrW")
	procCallWindowProcW    = user32.NewProc("CallWindowProcW")
	procGetWindowPlacement = user32.NewProc("GetWindowPlacement")
	procSetWindowPlacement = user32.NewProc("SetWindowPlacement")
	procMonitorFromRect    = user32.NewProc("MonitorFromRect")
	procPostMessageW       = user32.NewProc("PostMessageW")
	procCloseHandle        = kernel32.NewProc("CloseHandle")
	procShellExecuteW      = syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteW")
)

// instanceMutex stays open for the life of the process; Windows releases it on exit.
var instanceMutex uintptr

// activateExisting returns true when another SubLETool window is already open: that
// window is restored and brought to the front, and this process should just exit.
func activateExisting() bool {
	name, _ := syscall.UTF16PtrFromString(`Local\SubLETool.window`)
	h, _, err := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return false
	}
	instanceMutex = h
	const errorAlreadyExists = 183
	if err != syscall.Errno(errorAlreadyExists) {
		return false
	}
	title, _ := syscall.UTF16PtrFromString(windowTitle)
	for range 20 { // the other instance may still be creating its window
		if hwnd, _, _ := procFindWindowW.Call(0, uintptr(unsafe.Pointer(title))); hwnd != 0 {
			const swRestore = 9
			if iconic, _, _ := procIsIconic.Call(hwnd); iconic != 0 {
				procShowWindow.Call(hwnd, swRestore)
			}
			// Windows lets only the foreground process change the foreground window; a
			// double-clicked exe has that right. If refused, SwitchToThisWindow still restores
			// and activates the window (or at least flashes its taskbar button).
			if ok, _, _ := procSetForegroundWin.Call(hwnd); ok == 0 {
				procSwitchToThisWindow.Call(hwnd, 1)
			}
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false // it holds the mutex but shows no window (e.g. fell back to the browser)
}

// ── Restart after an update ─────────────────────────────────────────────────────

// appWindow is the open window's handle (0 before it is created).
var appWindow atomic.Uintptr

const wmClose = 0x0010

// closeWindow closes the app window as if the user did; safe to call from any goroutine.
func closeWindow() {
	if hwnd := appWindow.Load(); hwnd != 0 {
		procPostMessageW.Call(hwnd, wmClose, 0, 0)
	}
}

// relaunch starts exe again. The instance mutex is released first, or the new process would
// look for this one's window. ShellExecute rather than os/exec: like Explorer, it passes no
// standard handles, so the new process logs to the file and not to NUL.
func relaunch(exe string, args []string) error {
	if instanceMutex != 0 {
		procCloseHandle.Call(instanceMutex)
		instanceMutex = 0
	}
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = syscall.EscapeArg(a)
	}
	file, err := syscall.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	params, err := syscall.UTF16PtrFromString(strings.Join(quoted, " "))
	if err != nil {
		return err
	}
	const swShowNormal = 1
	r, _, callErr := procShellExecuteW.Call(0, 0, uintptr(unsafe.Pointer(file)), uintptr(unsafe.Pointer(params)), 0, swShowNormal)
	if r <= 32 { // ShellExecute's way to report failure
		return callErr
	}
	return nil
}

// ── Close confirmation (window procedure subclass) ─────────────────────────────

var (
	prevWndProc uintptr
	closeBusy   func() bool
	wndProcCB   = syscall.NewCallback(wndProc) // created once: callbacks are a limited resource
)

func wndProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	if msg == wmClose {
		savePlacement(hwnd)
		if closeBusy != nil && closeBusy() && !confirmClose(hwnd) {
			return 0 // keep the window open
		}
	}
	r, _, _ := procCallWindowProcW.Call(prevWndProc, hwnd, msg, wparam, lparam)
	return r
}

// hookClose makes closing the window ask first while busy() reports a running job,
// and saves the window placement on every close.
func hookClose(hwnd uintptr, busy func() bool) {
	closeBusy = busy
	const gwlpWndProc = ^uintptr(3) // GWLP_WNDPROC = -4
	prevWndProc, _, _ = procSetWindowLongPtrW.Call(hwnd, gwlpWndProc, wndProcCB)
}

func confirmClose(hwnd uintptr) bool {
	t, _ := syscall.UTF16PtrFromString(windowTitle)
	m, _ := syscall.UTF16PtrFromString("Идёт перевод. Закрыть SubLETool?\n\n" +
		"Перевод остановится. Готовые части сохранены — при следующем запуске он продолжится с того же места.")
	const mbYesNo, mbIconWarning, mbDefButton2, idYes = 0x4, 0x30, 0x100, 6
	r, _, _ := procMessageBoxW.Call(hwnd, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), mbYesNo|mbIconWarning|mbDefButton2)
	return r == idYes
}

// ── Window placement ────────────────────────────────────────────────────────────

type winPoint struct{ X, Y int32 }
type winRect struct{ Left, Top, Right, Bottom int32 }
type windowPlacement struct {
	Length, Flags, ShowCmd uint32
	MinPosition            winPoint
	MaxPosition            winPoint
	NormalPosition         winRect
}

type savedPlacement struct {
	Maximized                bool
	Left, Top, Right, Bottom int32
}

const (
	swShowNormal    = 1
	swShowMaximized = 3
)

func placementFile() string { return filepath.Join(appDataDir(), "window.json") }

func savePlacement(hwnd uintptr) {
	wp := windowPlacement{Length: uint32(unsafe.Sizeof(windowPlacement{}))}
	if ok, _, _ := procGetWindowPlacement.Call(hwnd, uintptr(unsafe.Pointer(&wp))); ok == 0 {
		return
	}
	n := wp.NormalPosition
	data, _ := json.Marshal(savedPlacement{Maximized: wp.ShowCmd == swShowMaximized, Left: n.Left, Top: n.Top, Right: n.Right, Bottom: n.Bottom})
	if err := os.MkdirAll(appDataDir(), 0o755); err == nil {
		if err := os.WriteFile(placementFile(), data, 0o644); err != nil {
			log.Printf("save window placement: %v", err)
		}
	}
}

// restorePlacement puts the window where it was last closed. It does nothing when there
// is no saved placement or when that spot is no longer on any monitor.
func restorePlacement(hwnd uintptr) {
	data, err := os.ReadFile(placementFile())
	if err != nil {
		return
	}
	var s savedPlacement
	if json.Unmarshal(data, &s) != nil || s.Right-s.Left < 400 || s.Bottom-s.Top < 300 {
		return
	}
	r := winRect{s.Left, s.Top, s.Right, s.Bottom}
	const monitorDefaultToNull = 0
	if mon, _, _ := procMonitorFromRect.Call(uintptr(unsafe.Pointer(&r)), monitorDefaultToNull); mon == 0 {
		return // that monitor is gone
	}
	wp := windowPlacement{Length: uint32(unsafe.Sizeof(windowPlacement{})), ShowCmd: swShowNormal, NormalPosition: r}
	if s.Maximized {
		wp.ShowCmd = swShowMaximized
	}
	procSetWindowPlacement.Call(hwnd, uintptr(unsafe.Pointer(&wp)))
}
