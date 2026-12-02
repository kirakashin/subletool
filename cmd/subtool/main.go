// Command subtool starts the local SubTool server and opens the UI in the browser.
package main

//go:generate go run github.com/tc-hib/go-winres@v0.3.3 simply --arch amd64,arm64 --manifest cli --icon ../../assets/icon.png --product-name SubTool --file-description "Subtitle extractor and translator" --out rsrc

import (
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/kirakashin/subtool/internal/platform"
	"github.com/kirakashin/subtool/internal/server"
)

// version is set at release time: -ldflags "-X main.version=1.2.3".
var version = "dev"

func main() {
	port := flag.Int("port", 0, "port to listen on (0 = random free port)")
	noBrowser := flag.Bool("no-browser", false, "don't open the browser automatically")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println("subtool", version)
		return
	}

	srv, err := server.Listen(*port)
	if err != nil {
		fmt.Fprintf(os.Stderr, "listen: %v\n", err)
		os.Exit(1)
	}
	url := srv.URL()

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
		fmt.Fprintf(os.Stderr, "server: %v\n", err)
		os.Exit(1)
	}
}
