package main

import (
	"errors"
	"log"
	"math"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Real touch: fingers on the phone become finger contacts in Windows, so programs
// react as they do on a touch screen. One thread owns all of it.

var (
	pInitTouch     = user32.NewProc("InitializeTouchInjection")
	pInjectTouch   = user32.NewProc("InjectTouchInput")
	pLastInputInfo = user32.NewProc("GetLastInputInfo")
	pTickCount     = kernel32.NewProc("GetTickCount")
)

const maxTouches = 10

// touchInfo is POINTER_TOUCH_INFO.
type touchInfo struct {
	pointerType, id, frame, flags uint32
	device, window                uintptr
	pos, himetric, rawPos, rawHim point
	time, history                 uint32
	inputData                     int32
	keyStates                     uint32
	performance                   uint64
	button                        int32
	_                             uint32
	touchFlags, touchMask         uint32
	area, rawArea                 rect
	orientation, pressure         uint32
}

const (
	inRange     = 0x2
	inContact   = 0x4
	cancelled   = 0x8000
	flagDown    = 0x10000
	flagUpdate  = 0x20000
	flagUp      = 0x40000
	touchDown   = 0
	touchMove   = 1
	touchUp     = 2
	touchCancel = 3
)

type contact struct {
	slot    uint32
	at      point
	start   point
	since   time.Time
	strayed bool // moved too far to be a tap
}

type toucher struct {
	calls    chan func()
	contacts map[int]*contact
	injected time.Time // last call to Windows
	heard    time.Time // last word from the phone
	failures int
}

var fingers = toucher{calls: make(chan func(), 256), contacts: map[int]*contact{}}

// touchReady is closed once touchWorks is known.
var (
	touchReady = make(chan struct{})
	touchWorks bool
)

func (f *toucher) run() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const showFeedback = 1 // as the user has set it in Windows
	var r uintptr
	err := pInitTouch.Find()
	if err == nil {
		r, _, err = pInitTouch.Call(maxTouches, showFeedback)
	}
	select {
	case <-touchReady:
	default:
		touchWorks = r != 0
		close(touchReady)
		if !touchWorks {
			log.Print("this Windows does not take touch input: ", err)
		}
	}
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case call := <-f.calls:
			call()
		case <-tick.C:
			switch {
			case len(f.contacts) == 0:
			case time.Since(f.heard) > 1500*time.Millisecond:
				f.liftAll() // the phone has gone quiet: do not hold the finger down
			case time.Since(f.injected) > 40*time.Millisecond:
				f.inject(-1, 0) // Windows drops a still finger unless it is repeated
			}
		}
	}
}

// inject tells Windows about every finger. The finger `id` gets `flags`, the rest just stay.
func (f *toucher) inject(id int, flags uint32) error {
	list := make([]touchInfo, 0, len(f.contacts))
	for i, c := range f.contacts {
		t := touchInfo{pointerType: 2, id: c.slot, flags: flagUpdate | inRange | inContact, pos: c.at,
			touchMask: 7, orientation: 90, pressure: 512,
			area: rect{c.at.x - 4, c.at.y - 4, c.at.x + 4, c.at.y + 4}}
		if i == id {
			t.flags = flags
		}
		list = append(list, t)
	}
	if len(list) == 0 {
		return nil
	}
	f.injected = time.Now()
	var err error
	for range 6 {
		var r uintptr
		r, _, err = pInjectTouch.Call(uintptr(len(list)), uintptr(unsafe.Pointer(&list[0])))
		if r != 0 {
			return nil
		}
		if !errors.Is(err, windows.ERROR_NOT_READY) && !errors.Is(err, windows.ERROR_TIMEOUT) {
			break
		}
		time.Sleep(time.Millisecond) // sent too soon after the last one
	}
	return err
}

func (f *toucher) slot() (uint32, bool) {
	used := map[uint32]bool{}
	for _, c := range f.contacts {
		used[c.slot] = true
	}
	for s := range uint32(maxTouches) {
		if !used[s] {
			return s, true
		}
	}
	return 0, false
}

func (f *toucher) lift(id int, extra uint32) {
	if f.contacts[id] == nil {
		return
	}
	since := f.contacts[id].since
	f.inject(id, flagUp|extra)
	delete(f.contacts, id)
	if len(f.contacts) == 0 {
		countAsActivity(since)
	}
}

func (f *toucher) liftAll() {
	for id := range f.contacts {
		f.lift(id, cancelled)
	}
}

// countAsActivity makes sure that touching resets the Windows idle timer, like a
// mouse does. Where the touch itself did not, a mouse move of zero distance does.
func countAsActivity(since time.Time) {
	info := [2]uint32{8, 0}
	pLastInputInfo.Call(uintptr(unsafe.Pointer(&info)))
	now, _, _ := pTickCount.Call()
	idle := time.Duration(uint32(now)-info[1]) * time.Millisecond
	if idle > time.Since(since)+50*time.Millisecond {
		sendMouse(0, 0, 0, 1)
	}
}

// touch handles one message: for each finger its number, x, y (pixels from the
// corner of that screen) and what it did.
func (c *client) touch(screen int, moves [][4]float64) {
	fingers.calls <- func() {
		f := &fingers
		f.heard = time.Now()
		all := monitors()
		if screen < 0 || screen >= len(all) {
			f.liftAll()
			return
		}
		m := all[screen]
		moved := false
		for _, p := range moves {
			id, what := int(p[0]), int(p[3])
			if math.IsNaN(p[1]) || math.IsNaN(p[2]) {
				continue
			}
			at := point{m.left + int32(min(max(p[1], 0), float64(m.right-m.left-1))), m.top + int32(min(max(p[2], 0), float64(m.bottom-m.top-1)))}
			t := f.contacts[id]
			if t == nil {
				slot, free := f.slot()
				if what != touchDown || !free {
					continue
				}
				f.contacts[id] = &contact{slot: slot, at: at, start: at, since: time.Now()}
				if err := f.inject(id, flagDown|inRange|inContact); err != nil {
					delete(f.contacts, id)
					f.failed(c, err)
				} else {
					f.failures = 0
				}
				continue
			}
			if at != t.at {
				t.at = at
				moved = true
				if dx, dy := at.x-t.start.x, at.y-t.start.y; dx*dx+dy*dy > 30*30 {
					t.strayed = true
				}
			}
			switch what {
			case touchUp:
				if moved { // a finger may only lift where Windows last saw it
					f.inject(-1, 0)
					moved = false
				}
				tap := !t.strayed && len(f.contacts) == 1 && time.Since(t.since) < 600*time.Millisecond
				f.lift(id, 0)
				if tap {
					c.tapped(at)
				}
			case touchCancel:
				f.lift(id, cancelled)
			}
		}
		if moved {
			f.inject(-1, 0)
		}
	}
}

// failed tells the phone to use the mouse instead when Windows keeps refusing touch.
func (f *toucher) failed(c *client, err error) {
	f.failures++
	if f.failures == 1 {
		log.Print("touch refused: ", err)
	}
	if f.failures >= 3 && !inputBlocked() {
		f.failures = 0
		c.note(map[string]any{"t": "notouch"})
	}
}
