package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/skip2/go-qrcode"
)

//go:embed web
var web embed.FS

// ---- connected phones ----

type client struct {
	ws       *websocket.Conn
	frames   chan []byte
	notes    chan []byte // small JSON messages
	view     bool
	width    int
	inFlight int       // frames sent that the phone has not shown yet
	sentAt   time.Time // when the last frame was sent
	stale    bool      // missed changes, so it needs a whole picture
}

const maxInFlight = 2 // more would let the picture lag behind

var hub = struct {
	sync.Mutex
	clients   map[*client]bool
	blocked   bool
	lastInput time.Time
}{clients: map[*client]bool{}}

// wake makes the capture loop look at the screen now instead of at its next turn.
var wake = make(chan struct{}, 1)

func wakeCapture() {
	select {
	case wake <- struct{}{}:
	default:
	}
}

type demand struct {
	watching bool // someone is looking at the picture
	ready    bool // and can take another frame
	whole    bool // someone needs the whole picture, not only the changes
	active   bool // the phone was used just now
	width    int
}

func currentDemand() demand {
	hub.Lock()
	defer hub.Unlock()
	d := demand{ready: true, active: time.Since(hub.lastInput) < time.Second}
	usable := false
	for c := range hub.clients {
		if !c.view {
			continue
		}
		d.watching = true
		d.width = max(d.width, c.width)
		switch {
		case c.inFlight < maxInFlight:
			usable = true
			d.whole = d.whole || c.stale
		case time.Since(c.sentAt) < 500*time.Millisecond:
			d.ready = false // wait a moment for it
		} // otherwise it has stalled: carry on without it
	}
	d.ready = d.ready && usable
	return d
}

func publish(frame []byte, whole bool) {
	hub.Lock()
	defer hub.Unlock()
	for c := range hub.clients {
		if !c.view {
			continue
		}
		if c.inFlight >= maxInFlight || c.stale && !whole {
			c.stale = true
			continue
		}
		c.stale = false
		c.inFlight++
		c.sentAt = time.Now()
		c.frames <- frame // never blocks: it has room for maxInFlight frames
	}
}

func setBlocked(b bool) {
	hub.Lock()
	defer hub.Unlock()
	if hub.blocked == b {
		return
	}
	hub.blocked = b
	for c := range hub.clients {
		c.stale = true
		c.note(map[string]any{"t": "blocked", "on": b})
	}
}

func (c *client) note(v any) {
	b, _ := json.Marshal(v)
	select {
	case c.notes <- b:
	default:
	}
}

// disconnectPhones ends every connection. The close code tells the phone to stay
// disconnected until someone taps Connect there.
func disconnectPhones() {
	const disconnected = 4001
	hub.Lock()
	defer hub.Unlock()
	for c := range hub.clients {
		go func() {
			c.ws.Close(disconnected, "disconnected on the PC")
			c.ws.CloseNow()
		}()
	}
}

func phoneCount() int {
	hub.Lock()
	defer hub.Unlock()
	return len(hub.clients)
}

type message struct {
	T    string       `json:"t"`
	X    float64      `json:"x"`
	Y    float64      `json:"y"`
	B    string       `json:"b"`
	Down bool         `json:"d"`
	N    int          `json:"n"`
	K    string       `json:"k"`
	S    string       `json:"s"`
	M    []string     `json:"m"`
	P    [][4]float64 `json:"p"`
	On   bool         `json:"on"`
	W    int          `json:"w"`
}

func phoneSocket(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, nil) // also refuses connections made by other web sites
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(1 << 20)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	<-touchReady
	c := &client{ws: ws, frames: make(chan []byte, maxInFlight), notes: make(chan []byte, 8), width: 1280, stale: true}
	hub.Lock()
	hub.clients[c] = true
	name, _ := os.Hostname()
	c.note(map[string]any{"t": "hi", "pc": name, "version": version, "touch": touchWorks, "blocked": hub.blocked})
	hub.Unlock()
	defer func() {
		hub.Lock()
		delete(hub.clients, c)
		left := len(hub.clients)
		hub.Unlock()
		fingers.calls <- fingers.liftAll
		if left == 0 {
			releaseAll() // never leave a button or key stuck down
		}
	}()

	go c.write(ctx, cancel)
	for {
		_, b, err := ws.Read(ctx)
		if err != nil {
			return
		}
		var m message
		if json.Unmarshal(b, &m) == nil {
			c.handle(m)
		}
	}
}

func (c *client) write(ctx context.Context, cancel func()) {
	defer cancel()
	ping := time.NewTicker(8 * time.Second)
	defer ping.Stop()
	send := func(kind websocket.MessageType, b []byte) bool {
		t, done := context.WithTimeout(ctx, 10*time.Second)
		defer done()
		return c.ws.Write(t, kind, b) == nil
	}
	for {
		ok := true
		select {
		case <-ctx.Done():
			return
		case b := <-c.notes:
			ok = send(websocket.MessageText, b)
		case b := <-c.frames:
			ok = send(websocket.MessageBinary, b)
		case <-ping.C:
			t, done := context.WithTimeout(ctx, 8*time.Second)
			ok = c.ws.Ping(t) == nil
			done()
		}
		if !ok {
			return
		}
	}
}

func (c *client) handle(m message) {
	switch m.T {
	case "ok":
		hub.Lock()
		c.inFlight = max(0, c.inFlight-1)
		hub.Unlock()
		wakeCapture()
		return
	case "view":
		hub.Lock()
		c.view, c.width = m.On, min(max(m.W, 640), 1920)
		c.stale = true
		hub.Unlock()
		wakeCapture()
		return
	}
	hub.Lock()
	hub.lastInput = time.Now()
	hub.Unlock()
	defer wakeCapture()
	switch m.T {
	case "move":
		moveMouse(m.X, m.Y)
	case "touch":
		c.touch(m.N, m.P)
	case "at":
		pointAt(m.N, m.X, m.Y)
	case "screen":
		nextScreen()
	case "button":
		mouseButton(m.B, m.Down)
	case "click":
		clickMouse(m.B, m.M)
		if p, ok := cursorPos(); ok && m.B == "left" {
			c.tapped(p)
		}
	case "scroll":
		scroll(m.X, m.Y)
	case "key":
		pressKey(m.K, m.M, min(max(m.N, 1), 500))
	case "text":
		typeText(m.S, m.M)
	}
}

// ---- web server ----

func serve() (int, error) {
	var l net.Listener
	var err error
	port := firstPort
	for ; port <= lastPort; port++ {
		if l, err = net.Listen("tcp4", fmt.Sprintf(":%d", port)); err == nil {
			break
		}
	}
	if l == nil {
		return 0, fmt.Errorf("no free network port between %d and %d: %w", firstPort, lastPort, err)
	}

	file := func(name, kind string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			b, err := web.ReadFile("web/" + name)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", kind)
			w.Header().Set("Cache-Control", "no-cache")
			w.Write(b)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", file("phone.html", "text/html; charset=utf-8"))
	mux.HandleFunc("GET /icon.png", file("icon.png", "image/png"))
	mux.HandleFunc("GET /manifest.json", file("manifest.json", "application/manifest+json"))
	mux.HandleFunc("GET /phone-remote.apk", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="phone-remote.apk"`)
		file("phone-remote.apk", "application/vnd.android.package-archive")(w, r)
	})
	mux.HandleFunc("GET /ping", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Version", version)
		fmt.Fprint(w, "phone-remote")
	})
	mux.HandleFunc("GET /ws", phoneSocket)

	// The PC's own page, only reachable from the PC itself.
	mux.HandleFunc("GET /pc", localOnly(file("pc.html", "text/html; charset=utf-8")))
	mux.HandleFunc("GET /pc/qr.png", localOnly(func(w http.ResponseWriter, r *http.Request) {
		ips := addresses()
		if len(ips) == 0 {
			http.NotFound(w, r)
			return
		}
		q, err := qrcode.New(fmt.Sprintf("http://%s:%d", ips[0], port), qrcode.Medium)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		png, _ := q.PNG(-8)
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(png)
	}))
	mux.HandleFunc("GET /pc/status", localOnly(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"version": version, "addresses": addresses(), "port": port, "phones": phoneCount(),
			"autostart": autostartOn(), "admin": isAdmin(),
		})
	}))
	mux.HandleFunc("POST /pc/{action}", localOnly(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Phone-Remote") == "" { // other web sites cannot set this
			http.Error(w, "refused", 403)
			return
		}
		var err error
		switch r.PathValue("action") {
		case "autostart-on":
			err = setAutostart(true)
		case "autostart-off":
			err = setAutostart(false)
		case "disconnect":
			disconnectPhones()
		case "firewall":
			err = runElevated("--allow-firewall")
		default:
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), 500)
		}
	}))

	srv := &http.Server{Handler: ipHostOnly(mux), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
			log.Print("web server: ", err)
		}
	}()
	go keepRunning("discovery", func() { answerDiscovery(port) })
	go keepRunning("screen", captureLoop)
	go keepRunning("touch", fingers.run)
	go keepRunning("keyboard", watchFocus)
	go keepRunning("awake", keepAwakeLoop)
	return port, nil
}

func localOnly(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
			http.Error(w, "Open this page on the PC.", 403)
			return
		}
		h(w, r)
	}
}

// ipHostOnly refuses requests made through a domain name, so a web site cannot
// point its own name at this PC and drive it.
func ipHostOnly(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if net.ParseIP(host) == nil && host != "localhost" {
			http.Error(w, "Use the PC's IP address.", 403)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// answerDiscovery lets the Android app find this PC even after its address changes.
func answerDiscovery(port int) {
	pc, err := net.ListenPacket("udp4", fmt.Sprintf(":%d", firstPort))
	if err != nil {
		log.Print("discovery: ", err)
		time.Sleep(30 * time.Second)
		return
	}
	defer pc.Close()
	buf := make([]byte, 256)
	for {
		n, from, err := pc.ReadFrom(buf)
		if err != nil {
			time.Sleep(200 * time.Millisecond)
			continue
		}
		if string(buf[:n]) == "phone-remote?" {
			fmt.Fprintf(udpTo{pc, from}, "phone-remote:%d", port)
		}
	}
}

type udpTo struct {
	net.PacketConn
	to net.Addr
}

func (u udpTo) Write(b []byte) (int, error) { return u.WriteTo(b, u.to) }

// addresses lists this PC's local addresses, most likely one first.
func addresses() []string {
	outbound := ""
	if c, err := net.Dial("udp4", "8.8.8.8:53"); err == nil { // picks a route, sends nothing
		outbound = c.LocalAddr().(*net.UDPAddr).IP.String()
		c.Close()
	}
	type cand struct {
		ip    string
		score int
	}
	var list []cand
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		name := strings.ToLower(i.Name)
		score := 0
		for _, v := range []string{"vethernet", "virtual", "vmware", "vmnet", "wsl", "docker", "vpn", "tailscale", "zerotier", "bluetooth", "local area connection*"} {
			if strings.Contains(name, v) {
				score = 10
			}
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			n, ok := a.(*net.IPNet)
			if !ok || n.IP.To4() == nil || n.IP.IsLinkLocalUnicast() {
				continue
			}
			s := score
			if n.IP.String() == outbound {
				s -= 5
			}
			list = append(list, cand{n.IP.String(), s})
		}
	}
	slices.SortStableFunc(list, func(a, b cand) int { return a.score - b.score })
	out := []string{}
	for _, c := range list {
		out = append(out, c.ip)
	}
	if len(out) == 0 && outbound != "" {
		out = append(out, outbound)
	}
	return out
}
