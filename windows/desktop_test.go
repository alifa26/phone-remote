//go:build windows

package main

import (
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// These tests touch a real window. They need a desktop, so they only run when asked:
// set PHONE_REMOTE_DESKTOP=1.

var seen struct{ down, update, up, cancelled atomic.Int32 }

func testWindow(t *testing.T) (box, area point) {
	ready := make(chan [2]point)
	go func() {
		runtime.LockOSThread()
		proc := windows.NewCallback(func(h, msg, w, l uintptr) uintptr {
			switch msg {
			case 0x246:
				seen.down.Add(1)
			case 0x245:
				seen.update.Add(1)
			case 0x247:
				seen.up.Add(1)
				if w>>16&0x8000 != 0 {
					seen.cancelled.Add(1)
				}
			}
			r, _, _ := pDefWindowProc.Call(h, msg, w, l)
			return r
		})
		wc := windowClass{proc: proc, name: wide("PhoneRemoteTest"), background: 6}
		wc.size = uint32(unsafe.Sizeof(wc))
		pRegisterClass.Call(uintptr(unsafe.Pointer(&wc)))
		make := func(class, text string, style uintptr, x, y, w, h int, parent uintptr) uintptr {
			r, _, _ := pCreateWindow.Call(0, uintptr(unsafe.Pointer(wide(class))), uintptr(unsafe.Pointer(wide(text))), style, uintptr(x), uintptr(y), uintptr(w), uintptr(h), parent, 0, 0, 0)
			return r
		}
		const top, child = 0x10CF0000, 0x50000000
		w := make("PhoneRemoteTest", "Test", top, 60, 60, 700, 500, 0)
		make("EDIT", "", child|0x800000, 20, 20, 300, 40, w)
		user32.NewProc("SetWindowPos").Call(w, ^uintptr(0), 0, 0, 0, 0, 3) // stay on top
		pSetForegroundWindow.Call(w)
		spot := func(x, y int32) point {
			p := point{x, y}
			user32.NewProc("ClientToScreen").Call(w, uintptr(unsafe.Pointer(&p)))
			return p
		}
		ready <- [2]point{spot(100, 40), spot(400, 250)}
		var m winMsg
		for {
			pGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			pDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
		}
	}()
	p := <-ready
	time.Sleep(time.Second)
	return p[0], p[1]
}

func TestDesktop(t *testing.T) {
	if os.Getenv("PHONE_REMOTE_DESKTOP") == "" {
		t.Skip("set PHONE_REMOTE_DESKTOP=1 to run")
	}
	box, area := testWindow(t)
	go fingers.run()
	go watchFocus()
	<-touchReady
	if !touchWorks {
		t.Fatal("touch is not available")
	}
	c := &client{notes: make(chan []byte, 8)}
	m := monitors()[0]
	do := func(id float64, p point, what float64) {
		c.touch(0, [][4]float64{{id, float64(p.x - m.left), float64(p.y - m.top), what}})
	}
	keyboard := func() string {
		select {
		case b := <-c.notes:
			return string(b)
		case <-time.After(3 * time.Second):
			return "nothing"
		}
	}

	time.Sleep(1500 * time.Millisecond) // let the idle time grow
	do(1, area, touchDown)
	time.Sleep(700 * time.Millisecond) // longer than Windows allows without repeats
	if seen.up.Load() != 0 {
		t.Error("Windows dropped a finger that was held still")
	}
	do(1, point{area.x + 80, area.y + 40}, touchMove)
	do(2, point{area.x - 60, area.y}, touchDown)
	do(2, point{area.x - 90, area.y}, touchMove)
	do(1, point{area.x + 90, area.y + 40}, touchUp)
	do(2, point{area.x - 95, area.y}, touchUp)
	time.Sleep(300 * time.Millisecond)
	t.Logf("down %d, update %d, up %d", seen.down.Load(), seen.update.Load(), seen.up.Load())
	if seen.down.Load() != 2 || seen.up.Load() != 2 || seen.update.Load() < 3 {
		t.Error("the window did not see two fingers go down, move and lift")
	}
	info := [2]uint32{8, 0}
	pLastInputInfo.Call(uintptr(unsafe.Pointer(&info)))
	now, _, _ := pTickCount.Call()
	idle := uint32(now) - info[1]
	t.Logf("idle for %d ms after a touch", idle)
	if idle > 1200 {
		t.Error("touching did not count as activity")
	}

	do(3, area, touchDown) // a phone that goes away must not leave a finger down
	time.Sleep(2 * time.Second)
	if seen.up.Load() != 3 {
		t.Error("a forgotten finger was not lifted")
	}

	do(4, box, touchDown)
	time.Sleep(60 * time.Millisecond)
	do(4, box, touchUp)
	if k := keyboard(); k != `{"on":true,"t":"keyboard"}` {
		t.Error("tap in a text box gave", k)
	}
	do(5, area, touchDown)
	time.Sleep(60 * time.Millisecond)
	do(5, area, touchUp)
	if k := keyboard(); k != `{"on":false,"t":"keyboard"}` {
		t.Error("tap outside a text box gave", k)
	}
}
