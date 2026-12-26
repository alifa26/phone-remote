package main

import (
	"log"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// After a tap, this finds out whether it landed in a text box, so the phone can
// open its keyboard. It asks Windows' accessibility service (UI Automation).

var (
	ole32             = windows.NewLazySystemDLL("ole32.dll")
	pCoInitialize     = ole32.NewProc("CoInitializeEx")
	pCoCreateInstance = ole32.NewProc("CoCreateInstance")
	pVariantClear     = windows.NewLazySystemDLL("oleaut32.dll").NewProc("VariantClear")
	pGetGUIThreadInfo = user32.NewProc("GetGUIThreadInfo")
	pGetClassName     = user32.NewProc("GetClassNameW")

	clsidAutomation = windows.GUID{Data1: 0xff48dba4, Data2: 0x60ef, Data3: 0x4201, Data4: [8]byte{0xaa, 0x87, 0x54, 0x10, 0x3e, 0xef, 0x59, 0x4e}}
	iidAutomation   = windows.GUID{Data1: 0x30cbe57d, Data2: 0xd9d0, Data3: 0x452a, Data4: [8]byte{0xab, 0x13, 0x7a, 0xc5, 0xac, 0x48, 0x25, 0xee}}
)

// comObject is a COM interface pointer. Methods are called by their place in its table.
type comObject struct{ table *[64]uintptr }

func (o *comObject) call(method int, args ...uintptr) bool {
	r, _, _ := syscall.SyscallN(o.table[method], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	return int32(r) >= 0
}

func (o *comObject) release() { o.call(2) }

type variant struct {
	kind  uint16
	_     [3]uint16
	value uintptr
	_     uintptr
}

func (o *comObject) isTrue(property int) bool {
	var v variant
	if !o.call(10, uintptr(property), uintptr(unsafe.Pointer(&v))) { // GetCurrentPropertyValue
		return false
	}
	const boolean = 11
	yes := v.kind == boolean && uint16(v.value) != 0
	pVariantClear.Call(uintptr(unsafe.Pointer(&v)))
	return yes
}

type guiThread struct {
	size, flags                                        uint32
	active, focus, capture, menuOwner, moveSize, caret uintptr
	caretRect                                          rect
}

type tap struct {
	c  *client
	at point
}

var taps = make(chan tap, 1)

// tapped asks for the check. Only the newest tap matters.
func (c *client) tapped(at point) {
	select {
	case <-taps:
	default:
	}
	select {
	case taps <- tap{c, at}:
	default:
	}
}

func watchFocus() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pCoInitialize.Call(0, 0)
	var auto *comObject
	const inProcess = 1
	if r, _, _ := pCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidAutomation)), 0, inProcess, uintptr(unsafe.Pointer(&iidAutomation)), uintptr(unsafe.Pointer(&auto))); int32(r) < 0 || auto == nil {
		log.Printf("automatic keyboard: not available (%#x)", uint32(r))
		time.Sleep(time.Hour)
		return
	}
	defer auto.release()
	t := <-taps
next:
	for {
		// Programs need a moment to move the focus, and browsers more the first time.
		found := false
		for _, wait := range []time.Duration{120, 250, 600} {
			select {
			case t = <-taps:
				continue next
			case <-time.After(wait * time.Millisecond):
			}
			if found = textAt(auto, t.at); found {
				break
			}
		}
		t.c.note(map[string]any{"t": "keyboard", "on": found})
		t = <-taps
	}
}

// textAt reports whether the focus is in something to type in, and the tap was on it.
func textAt(auto *comObject, at point) bool {
	gui := guiThread{}
	gui.size = uint32(unsafe.Sizeof(gui))
	pGetGUIThreadInfo.Call(0, uintptr(unsafe.Pointer(&gui)))

	var el *comObject
	if !auto.call(8, uintptr(unsafe.Pointer(&el))) || el == nil { // GetFocusedElement
		return false
	}
	defer el.release()
	var area rect
	if !el.call(43, uintptr(unsafe.Pointer(&area))) || at.x < area.left || at.x >= area.right || at.y < area.top || at.y >= area.bottom {
		return false
	}
	var name [64]uint16
	pGetClassName.Call(gui.active, uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)))
	switch windows.UTF16ToString(name[:]) {
	case "ConsoleWindowClass", "CASCADIA_HOSTING_WINDOW_CLASS": // command prompt and Terminal
		return true
	}
	var kind int32
	el.call(21, uintptr(unsafe.Pointer(&kind)))
	const (
		comboBox, edit, document                 = 50003, 50004, 50030
		enabled, hasValue, readOnly, hasTextEdit = 30010, 30043, 30046, 30149
	)
	if !el.isTrue(enabled) {
		return false
	}
	switch kind {
	case edit:
		return !el.isTrue(hasValue) || !el.isTrue(readOnly)
	case comboBox:
		return el.isTrue(hasValue) && !el.isTrue(readOnly)
	case document:
		if el.isTrue(hasValue) {
			return !el.isTrue(readOnly)
		}
		return el.isTrue(hasTextEdit) || gui.caret != 0
	}
	return el.isTrue(hasTextEdit)
}
