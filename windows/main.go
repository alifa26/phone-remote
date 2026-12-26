// Phone Remote: control this Windows PC from a phone on the same network.
package main

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"
)

const (
	appName   = "Phone Remote"
	version   = "1.3"
	firstPort = 8765
	lastPort  = 8774
)

func main() {
	if slices.Contains(os.Args, "--allow-firewall") {
		allowFirewall()
		return
	}
	openLog()

	// A new copy started by "Restart as administrator" waits for the old one to leave.
	wait := time.Duration(0)
	if slices.Contains(os.Args, "--takeover") {
		wait = 10 * time.Second
	}
	if !claimSingleInstance(wait) {
		port, running := findRunning()
		if port != 0 && running == version {
			openURL(pcPage(port)) // already running: just show its page
			return
		}
		// Another version is running. This one takes its place.
		log.Printf("replacing version %q", running)
		stopOthers()
		if !claimSingleInstance(5 * time.Second) {
			messageBox("Another version of Phone Remote is still running.\n\nRight-click its icon near the clock, choose Quit, then open this one again.")
			return
		}
	}

	refreshAutostart()
	port, err := serve()
	if err != nil {
		log.Print(err)
		messageBox("Phone Remote could not start.\n\n" + err.Error())
		os.Exit(1)
	}
	log.Printf("version %s started on port %d", version, port)
	if !slices.Contains(os.Args, "--background") {
		openURL(pcPage(port))
	}
	raisePriority()
	runTray(port) // blocks until Quit
	releaseAll()
	log.Print("stopped")
}

func pcPage(port int) string { return fmt.Sprintf("http://127.0.0.1:%d/pc", port) }

// findRunning returns the port and version of the copy that is already running.
func findRunning() (int, string) {
	c := http.Client{Timeout: 500 * time.Millisecond}
	for p := firstPort; p <= lastPort; p++ {
		r, err := c.Get(fmt.Sprintf("http://127.0.0.1:%d/ping", p))
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(r.Body, 64))
		r.Body.Close()
		if string(b) == "phone-remote" {
			return p, r.Header.Get("X-Version")
		}
	}
	return 0, ""
}

func openLog() {
	base, err := os.UserCacheDir()
	if err != nil {
		return
	}
	dir := filepath.Join(base, "PhoneRemote")
	os.MkdirAll(dir, 0o755)
	path := filepath.Join(dir, "log.txt")
	if st, err := os.Stat(path); err == nil && st.Size() > 1<<20 {
		os.Rename(path, path+".old")
	}
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		log.SetOutput(f)
	}
}

// keepRunning restarts a background loop if it ever panics.
func keepRunning(name string, f func()) {
	for {
		func() {
			defer func() {
				if e := recover(); e != nil {
					log.Printf("%s crashed, restarting: %v", name, e)
				}
			}()
			f()
		}()
		time.Sleep(time.Second)
	}
}
