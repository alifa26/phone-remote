package main

import (
	"math"
	"slices"
	"sync"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// All input goes through SendInput. Windows treats it as real user activity:
// it resets the idle timer, so the PC is not seen as idle while the phone is used.

var (
	user32              = windows.NewLazySystemDLL("user32.dll")
	kernel32            = windows.NewLazySystemDLL("kernel32.dll")
	pSendInput          = user32.NewProc("SendInput")
	pGetCursorPos       = user32.NewProc("GetCursorPos")
	pGetSystemMetrics   = user32.NewProc("GetSystemMetrics")
	pMapVirtualKey      = user32.NewProc("MapVirtualKeyW")
	pVkKeyScan          = user32.NewProc("VkKeyScanW")
	pSetThreadExecution = kernel32.NewProc("SetThreadExecutionState")
)

type mouseInput struct {
	kind   uint32
	_      uint32
	dx, dy int32
	data   uint32
	flags  uint32
	time   uint32
	_      uint32
	extra  uintptr
}

type keyInput struct {
	kind  uint32
	_     uint32
	vk    uint16
	scan  uint16
	flags uint32
	time  uint32
	_     uint32
	extra uintptr
	_     [8]byte
}

type point struct{ x, y int32 }

const (
	keyExtended = 1
	keyUp       = 2
	keyUnicode  = 4
	keyScan     = 8
)

var input = struct {
	sync.Mutex
	fx, fy float64 // part-pixels carried between moves
	sx, sy float64 // part-notches carried between scrolls
	held   map[string]bool
}{held: map[string]bool{}}

func sendMouse(dx, dy int32, data, flags uint32) {
	in := mouseInput{kind: 0, dx: dx, dy: dy, data: data, flags: flags}
	pSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
}

func sendKeys(in []keyInput) {
	if len(in) > 0 {
		pSendInput.Call(uintptr(len(in)), uintptr(unsafe.Pointer(&in[0])), unsafe.Sizeof(in[0]))
	}
}

func metric(i int) int32 {
	r, _, _ := pGetSystemMetrics.Call(uintptr(i))
	return int32(r)
}

func cursorPos() (point, bool) {
	var p point
	r, _, _ := pGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	return p, r != 0
}

// moveMouse moves by desktop pixels. It uses absolute positions so the Windows
// pointer-speed setting does not distort the movement.
func moveMouse(dx, dy float64) {
	input.Lock()
	defer input.Unlock()
	p, ok := cursorPos()
	if !ok || math.Abs(dx) > 1e5 || math.Abs(dy) > 1e5 {
		return
	}
	dx += input.fx
	dy += input.fy
	ix, iy := math.Trunc(dx), math.Trunc(dy)
	input.fx, input.fy = dx-ix, dy-iy
	if ix == 0 && iy == 0 {
		return
	}
	moveTo(p.x+int32(ix), p.y+int32(iy))
}

// moveTo puts the pointer on an exact desktop pixel.
func moveTo(x, y int32) {
	vx, vy, vw, vh := metric(76), metric(77), metric(78), metric(79) // whole desktop, all screens
	if vw == 0 || vh == 0 {
		return
	}
	abs := func(v, start, size int32) int32 {
		v = min(max(v-start, 0), size-1)
		return int32((int64(v)*65536 + int64(size) - 1) / int64(size))
	}
	const move, absolute, virtualDesk = 0x1, 0x8000, 0x4000
	sendMouse(abs(x, vx, vw), abs(y, vy, vh), 0, move|absolute|virtualDesk)
}

// pointAt puts the pointer on a spot of one screen, in pixels from its corner.
func pointAt(screen int, x, y float64) {
	input.Lock()
	defer input.Unlock()
	all := monitors()
	if screen < 0 || screen >= len(all) || !(x >= 0 && y >= 0) {
		return
	}
	m := all[screen]
	input.fx, input.fy = 0, 0
	x = min(x, float64(m.right-m.left-1))
	y = min(y, float64(m.bottom-m.top-1))
	moveTo(m.left+int32(x), m.top+int32(y))
}

// nextScreen moves the pointer to the middle of the next screen. The picture follows it.
func nextScreen() {
	input.Lock()
	defer input.Unlock()
	p, ok := cursorPos()
	all := monitors()
	if !ok || len(all) < 2 {
		return
	}
	now, _ := currentMonitor(p)
	m := all[(slices.Index(all, now)+1)%len(all)]
	moveTo((m.left+m.right)/2, (m.top+m.bottom)/2)
}

var buttonFlags = map[string][2]uint32{"left": {2, 4}, "right": {8, 16}, "middle": {32, 64}}

func mouseButton(b string, down bool) {
	input.Lock()
	defer input.Unlock()
	button(b, down)
}

func button(b string, down bool) {
	f, ok := buttonFlags[b]
	if !ok || input.held[b] == down {
		return
	}
	if down {
		input.held[b] = true
		sendMouse(0, 0, 0, f[0])
	} else {
		delete(input.held, b)
		sendMouse(0, 0, 0, f[1])
	}
}

func clickMouse(b string, mods []string) {
	input.Lock()
	defer input.Unlock()
	down, up := modKeys(mods)
	sendKeys(down)
	button(b, true)
	time.Sleep(15 * time.Millisecond) // some programs miss a zero-length click
	button(b, false)
	sendKeys(up)
}

// scroll takes wheel units: 120 is one notch.
func scroll(x, y float64) {
	input.Lock()
	defer input.Unlock()
	if math.Abs(x) > 1e5 || math.Abs(y) > 1e5 {
		return
	}
	input.sx += x
	input.sy += y
	const step = 30 // smooth in modern programs, still adds up in older ones
	if n := math.Trunc(input.sy / step); n != 0 {
		input.sy -= n * step
		sendMouse(0, 0, uint32(int32(n*step)), 0x800)
	}
	if n := math.Trunc(input.sx / step); n != 0 {
		input.sx -= n * step
		sendMouse(0, 0, uint32(int32(n*step)), 0x1000)
	}
}

func releaseAll() {
	input.Lock()
	defer input.Unlock()
	for b := range input.held {
		button(b, false)
	}
}

var modCodes = map[string]uint16{"ctrl": 0x11, "alt": 0x12, "shift": 0x10, "win": 0x5B}

var keyCodes = map[string]uint16{
	"Backspace": 0x08, "Tab": 0x09, "Enter": 0x0D, "Escape": 0x1B, "Space": 0x20,
	"PageUp": 0x21, "PageDown": 0x22, "End": 0x23, "Home": 0x24,
	"Left": 0x25, "Up": 0x26, "Right": 0x27, "Down": 0x28,
	"PrintScreen": 0x2C, "Insert": 0x2D, "Delete": 0x2E, "Win": 0x5B,
	"F1": 0x70, "F2": 0x71, "F3": 0x72, "F4": 0x73, "F5": 0x74, "F6": 0x75,
	"F7": 0x76, "F8": 0x77, "F9": 0x78, "F10": 0x79, "F11": 0x7A, "F12": 0x7B,
	"VolumeMute": 0xAD, "VolumeDown": 0xAE, "VolumeUp": 0xAF,
	"NextTrack": 0xB0, "PrevTrack": 0xB1, "PlayPause": 0xB3,
}

func vkInput(vk uint16, up bool) keyInput {
	scan, _, _ := pMapVirtualKey.Call(uintptr(vk), 0)
	in := keyInput{kind: 1, vk: vk, scan: uint16(scan)}
	if (vk >= 0x21 && vk <= 0x2E) || vk == 0x5B || vk >= 0xAD && vk <= 0xB3 {
		in.flags |= keyExtended
	}
	if up {
		in.flags |= keyUp
	}
	return in
}

func modKeys(mods []string) (down, up []keyInput) {
	for _, m := range mods {
		if vk, ok := modCodes[m]; ok {
			down = append(down, vkInput(vk, false))
			up = append(up, vkInput(vk, true))
		}
	}
	slices.Reverse(up)
	return
}

func chord(vk uint16, mods []string, times int) {
	down, up := modKeys(mods)
	all := down
	for range times {
		all = append(all, vkInput(vk, false), vkInput(vk, true))
	}
	sendKeys(append(all, up...))
}

func pressKey(name string, mods []string, times int) {
	input.Lock()
	defer input.Unlock()
	if vk, ok := keyCodes[name]; ok {
		chord(vk, mods, times)
	}
}

// typeText types any characters, whatever keyboard layout the PC uses.
// With modifiers held it presses the matching key instead, so Ctrl+C works.
func typeText(s string, mods []string) {
	input.Lock()
	defer input.Unlock()
	var in []keyInput
	flush := func() { sendKeys(in); in = in[:0] }
	for _, r := range s {
		switch {
		case r == '\r':
		case r == '\n':
			flush()
			chord(keyCodes["Enter"], mods, 1)
		case r == '\t':
			flush()
			chord(keyCodes["Tab"], mods, 1)
		case len(mods) > 0:
			if vk, shift, ok := keyFor(r); ok {
				m := slices.Clone(mods)
				if shift && !slices.Contains(m, "shift") {
					m = append(m, "shift")
				}
				chord(vk, m, 1)
			}
		default:
			for _, u := range utf16.Encode([]rune{r}) {
				in = append(in, keyInput{kind: 1, scan: u, flags: keyUnicode}, keyInput{kind: 1, scan: u, flags: keyUnicode | keyUp})
			}
			if len(in) > 200 {
				flush()
			}
		}
	}
	flush()
}

func keyFor(r rune) (vk uint16, shift, ok bool) {
	if r < 0x10000 {
		v, _, _ := pVkKeyScan.Call(uintptr(r))
		if s := uint16(v); s != 0xFFFF && s>>8 <= 1 {
			return s & 0xFF, s>>8 == 1, true
		}
	}
	// Not on this layout (for example an Arabic one): use the plain letter keys.
	switch {
	case r >= 'a' && r <= 'z':
		return uint16(r - 'a' + 'A'), false, true
	case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		return uint16(r), false, true
	}
	return 0, false, false
}

// keepAwakeLoop stops the PC and its screen from sleeping while a phone is connected.
func keepAwakeLoop() {
	for {
		if phoneCount() > 0 {
			const systemRequired, displayRequired = 1, 2
			pSetThreadExecution.Call(systemRequired | displayRequired)
		}
		time.Sleep(20 * time.Second)
	}
}
