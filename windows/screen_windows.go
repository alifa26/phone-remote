package main

import (
	"cmp"
	"log"
	"runtime"
	"slices"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	gdi32                = windows.NewLazySystemDLL("gdi32.dll")
	pGetDC               = user32.NewProc("GetDC")
	pReleaseDC           = user32.NewProc("ReleaseDC")
	pMonitorFromPoint    = user32.NewProc("MonitorFromPoint")
	pEnumDisplayMonitors = user32.NewProc("EnumDisplayMonitors")
	pGetMonitorInfo      = user32.NewProc("GetMonitorInfoW")
	pGetCursorInfo       = user32.NewProc("GetCursorInfo")
	pLoadCursor          = user32.NewProc("LoadCursorW")
	pGetIconInfo         = user32.NewProc("GetIconInfo")
	pDrawIconEx          = user32.NewProc("DrawIconEx")
	pOpenInputDesktop    = user32.NewProc("OpenInputDesktop")
	pCloseDesktop        = user32.NewProc("CloseDesktop")
	pCreateCompatibleDC  = gdi32.NewProc("CreateCompatibleDC")
	pCreateDIBSection    = gdi32.NewProc("CreateDIBSection")
	pSelectObject        = gdi32.NewProc("SelectObject")
	pDeleteObject        = gdi32.NewProc("DeleteObject")
	pDeleteDC            = gdi32.NewProc("DeleteDC")
	pBitBlt              = gdi32.NewProc("BitBlt")
	pGdiFlush            = gdi32.NewProc("GdiFlush")
)

type rect struct{ left, top, right, bottom int32 }

type monitorInfo struct {
	size          uint32
	monitor, work rect
	flags         uint32
}

type cursorInfo struct {
	size, flags uint32
	cursor      uintptr
	pos         point
}

type iconInfo struct {
	icon        int32
	hotX, hotY  uint32
	mask, color uintptr
}

type bitmapInfo struct {
	size                   uint32
	width, height          int32
	planes, bits           uint16
	compression, imageSize uint32
	xppm, yppm             int32
	used, important        uint32
	_                      uint32
}

// canvas is an off-screen picture whose pixels Go can read.
type canvas struct {
	dc, bmp, old uintptr
	w, h         int32
	pix          []byte
}

func (c *canvas) resize(w, h int32) bool {
	if c.dc != 0 && c.w == w && c.h == h {
		return true
	}
	c.free()
	bi := bitmapInfo{width: w, height: -h, planes: 1, bits: 32}
	bi.size = 40
	dc, _, _ := pCreateCompatibleDC.Call(0)
	var bits unsafe.Pointer
	bmp, _, _ := pCreateDIBSection.Call(dc, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if dc == 0 || bmp == 0 {
		pDeleteDC.Call(dc)
		return false
	}
	old, _, _ := pSelectObject.Call(dc, bmp)
	*c = canvas{dc, bmp, old, w, h, unsafe.Slice((*byte)(bits), int(w)*int(h)*4)}
	return true
}

func (c *canvas) free() {
	if c.dc != 0 {
		pSelectObject.Call(c.dc, c.old)
		pDeleteObject.Call(c.bmp)
		pDeleteDC.Call(c.dc)
	}
	*c = canvas{}
}

// inputBlocked is true while Windows shows its lock screen or an admin prompt.
// Normal programs cannot see or control those.
func inputBlocked() bool {
	const switchDesktop = 0x100
	d, _, _ := pOpenInputDesktop.Call(0, 0, switchDesktop)
	if d == 0 {
		return true
	}
	pCloseDesktop.Call(d)
	return false
}

func currentMonitor(p point) (rect, bool) {
	const nearest = 2
	m, _, _ := pMonitorFromPoint.Call(uintptr(uint32(p.x))|uintptr(uint32(p.y))<<32, nearest)
	mi := monitorInfo{}
	mi.size = uint32(unsafe.Sizeof(mi))
	r, _, _ := pGetMonitorInfo.Call(m, uintptr(unsafe.Pointer(&mi)))
	return mi.monitor, r != 0 && mi.monitor.right > mi.monitor.left && mi.monitor.bottom > mi.monitor.top
}

var monitorList struct {
	sync.Mutex
	found []rect
}

var monitorCallback = windows.NewCallback(func(_, _ uintptr, r *rect, _ uintptr) uintptr {
	monitorList.found = append(monitorList.found, *r)
	return 1
})

// monitors lists the screens from left to right, then top to bottom.
func monitors() []rect {
	monitorList.Lock()
	defer monitorList.Unlock()
	monitorList.found = nil
	pEnumDisplayMonitors.Call(0, 0, monitorCallback, 0)
	slices.SortFunc(monitorList.found, func(a, b rect) int {
		return cmp.Or(cmp.Compare(a.left, b.left), cmp.Compare(a.top, b.top))
	})
	return monitorList.found
}

func drawCursor(dc uintptr, m rect) {
	ci := cursorInfo{}
	ci.size = uint32(unsafe.Sizeof(ci))
	if r, _, _ := pGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci))); r == 0 || ci.flags&1 == 0 || ci.cursor == 0 {
		return
	}
	var ii iconInfo
	if r, _, _ := pGetIconInfo.Call(ci.cursor, uintptr(unsafe.Pointer(&ii))); r == 0 {
		const arrow = 32512 // the program's own cursor is not readable: show the normal one
		ci.cursor, _, _ = pLoadCursor.Call(0, arrow)
	}
	if ii.mask != 0 {
		pDeleteObject.Call(ii.mask)
	}
	if ii.color != 0 {
		pDeleteObject.Call(ii.color)
	}
	x := ci.pos.x - m.left - int32(ii.hotX)
	y := ci.pos.y - m.top - int32(ii.hotY)
	const normal = 3
	pDrawIconEx.Call(dc, uintptr(x), uintptr(y), ci.cursor, 0, 0, 0, 0, normal)
}

// captureLoop sends the screen the cursor is on, only when someone is watching
// and only the parts that changed.
func captureLoop() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var full canvas
	defer full.free()
	var enc encoder
	var lastCheck, lastChange, lastError time.Time
	var stats speed

	for {
		start := time.Now()
		if phoneCount() > 0 && time.Since(lastCheck) > 500*time.Millisecond {
			lastCheck = start
			setBlocked(inputBlocked())
		}
		d := currentDemand()
		if !d.watching {
			stats.report()
			full.free()
			enc = encoder{}
			waitFor(100 * time.Millisecond)
			continue
		}
		if !d.ready {
			waitFor(20 * time.Millisecond) // the phone's answer wakes us sooner
			continue
		}

		pos, m, ok := grab(&full)
		grabbed := time.Now()
		if ok {
			all := monitors()
			frame, whole := enc.frame(full.pix, int(full.w), int(full.h), d.width, d.whole, view{pos, m, slices.Index(all, m), len(all)})
			if frame != nil {
				lastChange = start
				publish(frame, whole)
				stats.add(grabbed.Sub(start), time.Since(grabbed), len(frame))
			}
		} else if time.Since(lastError) > time.Minute {
			lastError = start
			log.Print("screen picture not available (locked, or an admin prompt is open)")
		}

		if d.active || time.Since(lastChange) < time.Second {
			time.Sleep(max(25*time.Millisecond-time.Since(start), 2*time.Millisecond)) // at most 40 a second
		} else {
			waitFor(120 * time.Millisecond) // nothing is happening: rest until the phone is touched
		}
	}
}

func waitFor(t time.Duration) {
	select {
	case <-wake:
	case <-time.After(t):
	}
}

// speed sums up one viewing session for the log, to explain any lag.
type speed struct {
	frames, bytes int
	grab, encode  time.Duration
}

func (s *speed) add(grab, encode time.Duration, n int) {
	s.frames++
	s.bytes += n
	s.grab += grab
	s.encode += encode
}

func (s *speed) report() {
	if s.frames > 0 {
		n := time.Duration(s.frames)
		log.Printf("viewed: %d frames, average %v to capture, %v to encode, %d KB", s.frames,
			(s.grab / n).Round(100*time.Microsecond), (s.encode / n).Round(100*time.Microsecond), s.bytes/s.frames/1024)
	}
	*s = speed{}
}

func grab(full *canvas) (point, rect, bool) {
	pos, ok := cursorPos()
	if !ok {
		return pos, rect{}, false
	}
	m, ok := currentMonitor(pos)
	if !ok || !full.resize(m.right-m.left, m.bottom-m.top) {
		return pos, m, false
	}
	screen, _, _ := pGetDC.Call(0)
	if screen == 0 {
		return pos, m, false
	}
	defer pReleaseDC.Call(0, screen)
	const srcCopy = 0x00CC0020
	r, _, _ := pBitBlt.Call(full.dc, 0, 0, uintptr(full.w), uintptr(full.h), screen, uintptr(m.left), uintptr(m.top), srcCopy)
	if r == 0 {
		return pos, m, false
	}
	drawCursor(full.dc, m)
	pGdiFlush.Call() // Windows may still be drawing; finish before reading the pixels
	return pos, m, true
}
