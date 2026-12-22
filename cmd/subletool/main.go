// Command subletool starts the local SubLETool server and shows the UI —
// in a native window on Windows and in SubLETool.app on macOS, in the default browser elsewhere or with -browser.
package main

//go:generate go run github.com/tc-hib/go-winres@v0.3.3 simply --arch amd64,arm64 --manifest gui --icon ../../assets/icon.png --product-name SubLETool --file-description "SubLETool" --out rsrc

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/kirakashin/subletool/internal/platform"
	"github.com/kirakashin/subletool/internal/server"
	"github.com/kirakashin/subletool/internal/update"
)

// version is set at release time: -ldflags "-X main.version=1.2.3".
var version = "dev"

// hasConsole is false for a GUI build started from Explorer: errors then go to a message box.
var hasConsole bool

// beforeExit stops the server when the window system ends the process itself (macOS)
// instead of returning from runWindow.
var beforeExit func()

var errUnsupported = errors.ErrUnsupported

func main() {
	hasConsole = attachParentConsole()

	port := flag.Int("port", 0, "port to listen on (0 = random free port)")
	browser := flag.Bool("browser", !windowSupported, "open the UI in the default browser instead of the app window")
	noBrowser := flag.Bool("no-browser", false, "don't open any UI, just print the link (implies -browser)")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println("subletool", version)
		return
	}
	windowMode := !*browser && !*noBrowser
	if windowMode && activateExisting() {
		return // the open SubLETool window was brought to the front
	}
	migrateAppData()
	server.Version = version

	// Without a console (double-click on a GUI build) logs go to a file for troubleshooting.
	if !hasConsole {
		if f := openLogFile(); f != nil {
			defer f.Close()
			log.SetOutput(f)
			os.Stdout, os.Stderr = f, f
		} else {
			log.SetOutput(io.Discard)
		}
	}

	if *noBrowser && !hasConsole {
		fatal("-no-browser needs a console to print the link: run SubLETool from a terminal.")
	}

	srv, err := server.Listen(*port)
	if err != nil {
		fatal("Cannot start server: %v", err)
	}
	srv.SetConfigDir(appDataDir())
	url := srv.URL()
	log.Printf("SubLETool %s at %s", version, srv.Addr()) // never log the token
	go func() {
		if err := srv.Serve(); err != nil {
			fatal("server: %v", err)
		}
	}()

	if windowMode {
		var restart atomic.Bool
		exe, exeErr := os.Executable()
		if exeErr == nil && selfUpdateSupported {
			go cleanUpdate(exe)
			srv.EnableSelfUpdate(exe, func() { restart.Store(true); closeWindow() })
		}
		beforeExit = func() { shutdown(srv) }
		err := runWindow(url, srv.Busy)
		if err == nil { // window closed
			shutdown(srv)
			if restart.Load() {
				srv.Close()
				if err := relaunch(exe, os.Args[1:]); err != nil {
					fatal("SubLETool is updated but could not restart: %v\n\nStart it again yourself.", err)
				}
			}
			return
		}
		srv.EnableSelfUpdate("", nil) // the browser fallback has no window to close and reopen
		log.Printf("app window unavailable: %v — falling back to the browser", err)
		showError("SubLETool", fmt.Sprintf("%v.\n\nSubLETool will open in your browser instead.%s", err, windowHint))
	}

	if hasConsole {
		fmt.Printf("SubLETool %s\n", version)
		fmt.Printf("Open: %s\n", url)
		fmt.Println("Press Ctrl+C to exit.")
	}
	if !*noBrowser {
		go func() {
			time.Sleep(300 * time.Millisecond)
			if err := platform.OpenBrowser(url); err != nil {
				fatal("Cannot open browser: %v\n\nOpen this link manually:\n%s", err, url)
			}
		}()
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if hasConsole {
		<-ctx.Done() // Ctrl+C
	} else {
		waitIdle(ctx, srv) // no console to press Ctrl+C in: exit once the tab is closed
	}
	shutdown(srv)
}

// cleanUpdate removes the previous program left by an update; it may still be exiting.
func cleanUpdate(exe string) {
	for range 20 {
		if update.CleanUp(exe) {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// waitIdle returns when ctx is done or the UI has sent no request for a while and no job runs.
// The page sends a heartbeat every 30 s while it is open.
func waitIdle(ctx context.Context, srv *server.Server) {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if srv.IdleFor() > 2*time.Minute {
				log.Printf("no UI activity for 2 minutes, exiting")
				return
			}
		}
	}
}

// shutdown cancels a running job and gives it a moment to stop child processes (ffmpeg).
func shutdown(srv *server.Server) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	srv.Shutdown(ctx)
}

// appDataDir holds settings, the log file and the WebView2 profile.
func appDataDir() string { return filepath.Join(appDataBase(), "SubLETool") }

// migrateAppData moves the data folder of the app's former name (SubTool) to the new one.
func migrateAppData() {
	old, cur := filepath.Join(appDataBase(), "SubTool"), appDataDir()
	if _, err := os.Stat(cur); err == nil {
		return
	}
	if fi, err := os.Stat(old); err == nil && fi.IsDir() {
		if err := os.Rename(old, cur); err != nil {
			log.Printf("could not move %s to %s: %v", old, cur, err)
		}
	}
}

func openLogFile() *os.File {
	dir := appDataDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil
	}
	path := filepath.Join(dir, "subletool.log")
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if fi, err := os.Stat(path); err == nil && fi.Size() > 1<<20 {
		flags |= os.O_TRUNC // keep the log small
	}
	f, err := os.OpenFile(path, flags, 0644)
	if err != nil {
		return nil
	}
	fmt.Fprintf(f, "\n=== %s pid %d ===\n", time.Now().Format(time.RFC3339), os.Getpid())
	return f
}

func fatal(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	log.Print(msg)
	if hasConsole {
		fmt.Fprintln(os.Stderr, msg)
	} else {
		showError("SubLETool", msg)
	}
	os.Exit(1)
}
