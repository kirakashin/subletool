package main

import (
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/ncruces/zenity"

	"github.com/kirakashin/subletool/internal/platform"
)

// The app window on macOS: AppKit + WKWebView called through purego, so darwin builds
// still need no CGO and no Mac. AppKit must run on the main thread.
func init() { runtime.LockOSThread() }

// Inside SubLETool.app the UI opens in its own window; the bare binary stays a command-line
// program that uses the browser (-browser=false opens the window from there too).
var windowSupported = inBundle()

// Updates are installed by hand on macOS for now: the UI links to the release page.
const selfUpdateSupported = false

// windowHint tells how to get the window when it could not be opened.
const windowHint = ""

func inBundle() bool {
	exe, err := os.Executable()
	return err == nil && strings.HasSuffix(filepath.Dir(exe), ".app/Contents/MacOS")
}

type nsPoint struct{ X, Y float64 }
type nsSize struct{ W, H float64 }
type nsRect struct {
	Origin nsPoint
	Size   nsSize
}

// Preferred window size in points.
const prefWidth, prefHeight = 1100, 920

func sel(name string) objc.SEL      { return objc.RegisterName(name) }
func class(name string) objc.ID     { return objc.ID(objc.GetClass(name)) }
func alloc(name string) objc.ID     { return class(name).Send(sel("alloc")) }
func newObject(name string) objc.ID { return class(name).Send(sel("new")) }

func nsString(s string) objc.ID {
	return class("NSString").Send(sel("stringWithUTF8String:"), s)
}

func goString(s objc.ID) string {
	if s == 0 {
		return ""
	}
	return objc.Send[string](s, sel("UTF8String"))
}

// callBlock calls a block that came from the system. purego's own Block.Invoke knows only blocks
// made in Go and panics on others, so take the function pointer from the block itself (its layout
// is a stable ABI). The first argument is the block; bools are 0/1.
func callBlock(b objc.Block, args ...uintptr) {
	type layout struct {
		isa             uintptr
		flags, reserved int32
		invoke          uintptr
	}
	if b == 0 {
		return
	}
	l := *(**layout)(unsafe.Pointer(&b))
	purego.SyscallN(l.invoke, append([]uintptr{uintptr(b)}, args...)...)
}

// runWindow shows the UI at link in a native window. Quitting ends the process inside AppKit
// (after beforeExit), so it returns only when the window could not be opened.
// busy reports a running job: closing then asks for confirmation.
func runWindow(link string, busy func() bool) error {
	for _, f := range []string{"AppKit", "WebKit"} {
		path := "/System/Library/Frameworks/" + f + ".framework/" + f
		if _, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
	}
	u, err := url.Parse(link)
	if err != nil {
		return err
	}
	pool := newObject("NSAutoreleasePool")
	app := class("NSApplication").Send(sel("sharedApplication"))
	app.Send(sel("setActivationPolicy:"), 0) // regular app: Dock icon and menu bar

	delegateClass, err := registerDelegate(app, u.Host, busy)
	if err != nil {
		return err
	}
	delegate := objc.ID(delegateClass).Send(sel("new")) // never released: lives as long as the app
	app.Send(sel("setDelegate:"), delegate)
	buildMenu(app)
	platform.SetFilePicker(func(title string, exts []string, folder bool) ([]string, error) {
		return pickFiles(delegate, title, exts, folder), nil
	})

	// titled | closable | miniaturizable | resizable
	const style = 1 | 2 | 4 | 8
	frame := nsRect{Size: nsSize{prefWidth, prefHeight}}
	if screen := class("NSScreen").Send(sel("mainScreen")); screen != 0 {
		v := objc.Send[nsRect](screen, sel("visibleFrame"))
		frame.Size.W, frame.Size.H = min(frame.Size.W, 0.92*v.Size.W), min(frame.Size.H, 0.92*v.Size.H)
	}
	window := alloc("NSWindow").Send(sel("initWithContentRect:styleMask:backing:defer:"), frame, style, 2, false)
	window.Send(sel("setReleasedWhenClosed:"), false)
	window.Send(sel("setTitle:"), nsString("SubLETool"))
	window.Send(sel("setMinSize:"), nsSize{640, 420})
	window.Send(sel("setDelegate:"), delegate)
	// The title bar takes the toolbar's colour (--panel) and reads as part of the page.
	window.Send(sel("setAppearance:"), class("NSAppearance").Send(sel("appearanceNamed:"), nsString("NSAppearanceNameDarkAqua")))
	window.Send(sel("setTitlebarAppearsTransparent:"), true)
	window.Send(sel("setBackgroundColor:"), class("NSColor").Send(sel("colorWithSRGBRed:green:blue:alpha:"),
		float64(0x1B)/255, float64(0x1E)/255, float64(0x20)/255, 1.0))

	config := newObject("WKWebViewConfiguration")
	// Nothing to keep between runs: the port changes every time and settings live on the server side.
	config.Send(sel("setWebsiteDataStore:"), class("WKWebsiteDataStore").Send(sel("nonPersistentDataStore")))
	web := alloc("WKWebView").Send(sel("initWithFrame:configuration:"), frame, config)
	web.Send(sel("setUIDelegate:"), delegate)
	web.Send(sel("setNavigationDelegate:"), delegate)
	window.Send(sel("setContentView:"), web)

	window.Send(sel("center"))
	window.Send(sel("setFrameAutosaveName:"), nsString("main")) // remembers size and position
	web.Send(sel("loadRequest:"), class("NSURLRequest").Send(sel("requestWithURL:"),
		class("NSURL").Send(sel("URLWithString:"), nsString(link))))
	window.Send(sel("makeKeyAndOrderFront:"), objc.ID(0))
	window.Send(sel("makeFirstResponder:"), web)
	app.Send(sel("activateIgnoringOtherApps:"), true)
	log.Printf("window: %.0fx%.0f pt", frame.Size.W, frame.Size.H)
	pool.Send(sel("drain"))
	app.Send(sel("run"))
	return nil
}

// registerDelegate makes the one object that serves as application, window and web view delegate.
// Without the web view part WKWebView silently ignores confirm() and prompt().
func registerDelegate(app objc.ID, host string, busy func() bool) (objc.Class, error) {
	return objc.RegisterClass("SubLEToolDelegate", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		{Cmd: sel("windowShouldClose:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) bool {
			app.Send(sel("terminate:"), objc.ID(0)) // asks applicationShouldTerminate: first
			return false
		}},
		{Cmd: sel("applicationShouldTerminate:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) uint {
			if busy() {
				ok, _ := showAlert("Идёт перевод", "Закрыть и остановить? Прогресс сохранён: при следующем запуске перевод продолжится.",
					"Закрыть", "Отмена", nil)
				if !ok {
					return 0 // NSTerminateCancel
				}
			}
			return 1 // NSTerminateNow
		}},
		{Cmd: sel("applicationWillTerminate:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) {
			if beforeExit != nil {
				beforeExit()
			}
		}},
		{Cmd: sel("subletoolPickFiles:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) { picker.run() }},
		{Cmd: sel("applicationSupportsSecureRestorableState:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) bool { return true }},

		{Cmd: sel("webView:runJavaScriptAlertPanelWithMessage:initiatedByFrame:completionHandler:"),
			Fn: func(_ objc.ID, _ objc.SEL, _, message, _ objc.ID, done objc.Block) {
				showAlert("SubLETool", goString(message), "OK", "", nil)
				callBlock(done)
			}},
		{Cmd: sel("webView:runJavaScriptConfirmPanelWithMessage:initiatedByFrame:completionHandler:"),
			Fn: func(_ objc.ID, _ objc.SEL, _, message, _ objc.ID, done objc.Block) {
				ok, _ := showAlert("SubLETool", goString(message), "OK", "Отмена", nil)
				answer := uintptr(0)
				if ok {
					answer = 1
				}
				callBlock(done, answer)
			}},
		{Cmd: sel("webView:runJavaScriptTextInputPanelWithPrompt:defaultText:initiatedByFrame:completionHandler:"),
			Fn: func(_ objc.ID, _ objc.SEL, _, message, text, _ objc.ID, done objc.Block) {
				initial := goString(text)
				ok, entered := showAlert("SubLETool", goString(message), "OK", "Отмена", &initial)
				if !ok {
					callBlock(done, 0)
					return
				}
				callBlock(done, uintptr(nsString(entered)))
			}},
		// Only the app's own page may load: a file dropped on the window must not replace it.
		{Cmd: sel("webView:decidePolicyForNavigationAction:decisionHandler:"),
			Fn: func(_ objc.ID, _ objc.SEL, _, action objc.ID, decide objc.Block) {
				target := goString(action.Send(sel("request")).Send(sel("URL")).Send(sel("absoluteString")))
				allow := uintptr(0) // WKNavigationActionPolicyCancel
				if u, err := url.Parse(target); err == nil && u.Scheme == "http" && u.Host == host {
					allow = 1
				}
				callBlock(decide, allow)
			}},
		{Cmd: sel("webView:didFailProvisionalNavigation:withError:"),
			Fn: func(_ objc.ID, _ objc.SEL, _, _, err objc.ID) {
				log.Printf("window: page did not load: %s", goString(err.Send(sel("localizedDescription"))))
			}},
		{Cmd: sel("webViewWebContentProcessDidTerminate:"), Fn: func(_ objc.ID, _ objc.SEL, web objc.ID) {
			log.Print("window: web content process ended, reloading")
			web.Send(sel("reload"))
		}},
	})
}

// picker hands one request at a time from a server goroutine to the main thread.
var picker struct {
	sync.Mutex
	run func()
}

// pickFiles shows the open panel over the app and returns the chosen files, or one folder (nil if cancelled).
// It is called from server goroutines, while AppKit works only on the main thread.
func pickFiles(delegate objc.ID, title string, exts []string, folder bool) (paths []string) {
	picker.Lock()
	defer picker.Unlock()
	picker.run = func() {
		types := class("NSMutableArray").Send(sel("array"))
		for _, e := range exts {
			types.Send(sel("addObject:"), nsString(strings.TrimPrefix(e, ".")))
		}
		panel := class("NSOpenPanel").Send(sel("openPanel"))
		panel.Send(sel("setMessage:"), nsString(title))
		panel.Send(sel("setCanChooseFiles:"), !folder)
		panel.Send(sel("setCanChooseDirectories:"), folder)
		panel.Send(sel("setAllowsMultipleSelection:"), !folder)
		if !folder {
			panel.Send(sel("setAllowedFileTypes:"), types)
		}
		if objc.Send[int](panel, sel("runModal")) != 1 { // NSModalResponseOK
			return
		}
		urls := panel.Send(sel("URLs"))
		for i := range objc.Send[int](urls, sel("count")) {
			paths = append(paths, goString(urls.Send(sel("objectAtIndex:"), i).Send(sel("path"))))
		}
	}
	delegate.Send(sel("performSelectorOnMainThread:withObject:waitUntilDone:"), sel("subletoolPickFiles:"), objc.ID(0), true)
	return paths
}

// showAlert runs a modal panel; with input it has a text field holding *input at first.
func showAlert(title, text, okButton, cancelButton string, input *string) (ok bool, entered string) {
	a := newObject("NSAlert")
	defer a.Send(sel("release"))
	a.Send(sel("setMessageText:"), nsString(title))
	a.Send(sel("setInformativeText:"), nsString(text))
	a.Send(sel("addButtonWithTitle:"), nsString(okButton))
	if cancelButton != "" {
		b := a.Send(sel("addButtonWithTitle:"), nsString(cancelButton))
		b.Send(sel("setKeyEquivalent:"), nsString("\x1b")) // Esc works for any button title
	}
	var field objc.ID
	if input != nil {
		field = alloc("NSTextField").Send(sel("initWithFrame:"), nsRect{Size: nsSize{280, 24}})
		defer field.Send(sel("release"))
		field.Send(sel("setStringValue:"), nsString(*input))
		a.Send(sel("setAccessoryView:"), field)
		a.Send(sel("window")).Send(sel("setInitialFirstResponder:"), field)
	}
	const firstButton = 1000 // NSAlertFirstButtonReturn
	ok = objc.Send[int](a, sel("runModal")) == firstButton
	if field != 0 {
		entered = goString(field.Send(sel("stringValue")))
	}
	return ok, entered
}

// buildMenu makes the menu bar. The Edit menu is what gives text fields Cmd+C, Cmd+V and the rest.
func buildMenu(app objc.ID) {
	type item struct{ title, action, key string }
	bar := newObject("NSMenu")
	add := func(title string, items ...item) objc.ID {
		menu := alloc("NSMenu").Send(sel("initWithTitle:"), nsString(title))
		for _, it := range items {
			if it.title == "" {
				menu.Send(sel("addItem:"), class("NSMenuItem").Send(sel("separatorItem")))
				continue
			}
			menu.Send(sel("addItemWithTitle:action:keyEquivalent:"), nsString(it.title), sel(it.action), nsString(it.key))
		}
		holder := newObject("NSMenuItem")
		holder.Send(sel("setSubmenu:"), menu)
		bar.Send(sel("addItem:"), holder)
		return menu
	}
	add("SubLETool",
		item{"О программе SubLETool", "orderFrontStandardAboutPanel:", ""},
		item{},
		item{"Скрыть SubLETool", "hide:", "h"},
		item{"Показать все", "unhideAllApplications:", ""},
		item{},
		item{"Завершить SubLETool", "terminate:", "q"})
	add("Правка",
		item{"Отменить", "undo:", "z"},
		item{"Повторить", "redo:", "Z"},
		item{},
		item{"Вырезать", "cut:", "x"},
		item{"Скопировать", "copy:", "c"},
		item{"Вставить", "paste:", "v"},
		item{"Выбрать все", "selectAll:", "a"})
	windows := add("Окно",
		item{"Свернуть", "performMiniaturize:", "m"},
		item{"Изменить масштаб", "performZoom:", ""},
		item{"Закрыть", "performClose:", "w"})
	app.Send(sel("setMainMenu:"), bar)
	app.Send(sel("setWindowsMenu:"), windows)
}

// activateExisting: macOS itself brings an already running .app to the front.
func activateExisting() bool { return false }

func closeWindow() {}

func relaunch(string, []string) error { return errUnsupported }

// attachParentConsole reports whether there is a terminal to print to. An .app started from
// Finder has none (its output goes to /dev/null) and logs to a file instead.
func attachParentConsole() bool { return !inBundle() || os.Getenv("TERM") != "" }

func showError(title, text string) { _ = zenity.Error(text, zenity.Title(title)) }

// appDataBase is ~/Library/Application Support.
func appDataBase() string {
	if d, err := os.UserConfigDir(); err == nil {
		return d
	}
	return os.TempDir()
}
