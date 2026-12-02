// Command subtool starts the local SubTool server and shows the UI —
// in a native window on Windows, in the default browser elsewhere or with -browser.
package main

//go:generate go run github.com/tc-hib/go-winres@v0.3.3 simply --arch amd64,arm64 --manifest gui --icon ../../assets/icon.png --product-name SubTool --file-description "SubTool" --out rsrc

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/kirakashin/subtool/internal/platform"
	"github.com/kirakashin/subtool/internal/server"
)

// version is set at release time: -ldflags "-X main.version=1.2.3".
var version = "dev"

// hasConsole is false for a GUI build started from Explorer: errors then go to a message box.
var hasConsole bool

func main() {
	hasConsole = attachParentConsole()

	port := flag.Int("port", 0, "port to listen on (0 = random free port)")
	browser := flag.Bool("browser", !windowSupported, "open the UI in the default browser instead of the app window")
	noBrowser := flag.Bool("no-browser", false, "don't open any UI, just print the link (implies -browser)")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println("subtool", version)
		return
	}
	windowMode := !*browser && !*noBrowser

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

	srv, err := server.Listen(*port)
	if err != nil {
		fatal("Cannot start server: %v", err)
	}
	url := srv.URL()
	log.Printf("SubTool %s at %s", version, url)

	if windowMode {
		go func() {
			if err := srv.Serve(); err != nil {
				log.Printf("server: %v", err)
			}
		}()
		err := runWindow(url)
		if err == nil {
			shutdown(srv) // window closed
			return
		}
		log.Printf("app window unavailable: %v — falling back to the browser", err)
		showError("SubTool", fmt.Sprintf("%v.\n\nSubTool will open in your browser instead.\n"+
			"To get the app window, install the WebView2 Runtime from microsoft.com.", err))
		if err := platform.OpenBrowser(url); err != nil {
			fatal("Cannot open browser: %v\n\nOpen this link manually:\n%s", err, url)
		}
		select {} // keep serving for the browser tab
	}

	fmt.Printf("SubTool %s\n", version)
	fmt.Printf("Open: %s\n", url)
	fmt.Println("Press Ctrl+C to exit.")
	if !*noBrowser {
		go func() {
			time.Sleep(300 * time.Millisecond)
			if err := platform.OpenBrowser(url); err != nil {
				log.Printf("could not open browser: %v — open the link above manually", err)
			}
		}()
	}
	if err := srv.Serve(); err != nil {
		fatal("server: %v", err)
	}
}

// shutdown cancels a running job and gives it a moment to stop child processes (ffmpeg).
func shutdown(srv *server.Server) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	srv.Shutdown(ctx)
}

func openLogFile() *os.File {
	dir := appDataDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil
	}
	f, err := os.Create(filepath.Join(dir, "subtool.log"))
	if err != nil {
		return nil
	}
	return f
}

func fatal(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	log.Print(msg)
	if hasConsole {
		fmt.Fprintln(os.Stderr, msg)
	} else {
		showError("SubTool", msg)
	}
	os.Exit(1)
}
