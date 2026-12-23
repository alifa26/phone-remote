package main

import (
	"errors"
	"log"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	shell32              = windows.NewLazySystemDLL("shell32.dll")
	pShellNotifyIcon     = shell32.NewProc("Shell_NotifyIconW")
	pRegisterClass       = user32.NewProc("RegisterClassExW")
	pCreateWindow        = user32.NewProc("CreateWindowExW")
	pDefWindowProc       = user32.NewProc("DefWindowProcW")
	pGetMessage          = user32.NewProc("GetMessageW")
	pTranslateMessage    = user32.NewProc("TranslateMessage")
	pDispatchMessage     = user32.NewProc("DispatchMessageW")
	pPostQuitMessage     = user32.NewProc("PostQuitMessage")
	pRegisterWindowMsg   = user32.NewProc("RegisterWindowMessageW")
	pLoadIcon            = user32.NewProc("LoadIconW")
	pCreatePopupMenu     = user32.NewProc("CreatePopupMenu")
	pAppendMenu          = user32.NewProc("AppendMenuW")
	pTrackPopupMenu      = user32.NewProc("TrackPopupMenu")
	pDestroyMenu         = user32.NewProc("DestroyMenu")
	pSetForegroundWindow = user32.NewProc("SetForegroundWindow")
)

func wide(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

// ---- single instance ----

func claimSingleInstance(wait time.Duration) bool {
	end := time.Now().Add(wait)
	for {
		h, err := windows.CreateMutex(nil, false, wide(`Local\PhoneRemoteApp`))
		if err == nil {
			return true // held until the program exits
		}
		if h != 0 {
			windows.CloseHandle(h)
		}
		if time.Now().After(end) {
			return false
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// stopOthers ends other running copies of this program, such as an older version.
func stopOthers() {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		log.Print("list programs: ", err)
		return
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		name := strings.ToLower(windows.UTF16ToString(e.ExeFile[:]))
		if e.ProcessID == uint32(os.Getpid()) || !strings.HasPrefix(name, "phoneremote") || !strings.HasSuffix(name, ".exe") {
			continue
		}
		h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, e.ProcessID)
		if err != nil {
			log.Printf("stop %s: %v", name, err)
			continue
		}
		if err := windows.TerminateProcess(h, 0); err != nil {
			log.Printf("stop %s: %v", name, err)
		}
		windows.WaitForSingleObject(h, 3000)
		windows.CloseHandle(h)
	}
}

// ---- start with Windows ----

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`

func setAutostart(on bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !on {
		if err := k.DeleteValue("PhoneRemote"); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return err
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return k.SetStringValue("PhoneRemote", `"`+exe+`" --background`)
}

func autostartOn() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue("PhoneRemote")
	return err == nil
}

// refreshAutostart keeps "start with Windows" working after the exe is moved.
func refreshAutostart() {
	if autostartOn() {
		if err := setAutostart(true); err != nil {
			log.Print("autostart: ", err)
		}
	}
}

// raisePriority keeps the remote responsive while the PC is busy.
func raisePriority() {
	if err := windows.SetPriorityClass(windows.CurrentProcess(), windows.ABOVE_NORMAL_PRIORITY_CLASS); err != nil {
		log.Print("priority: ", err)
	}
}

// ---- admin and firewall ----

func isAdmin() bool { return windows.GetCurrentProcessToken().IsElevated() }

func runElevated(arg string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, wide("runas"), wide(exe), wide(arg), nil, windows.SW_SHOWNORMAL)
}

// allowFirewall runs as administrator. It replaces any rule Windows made for this
// exe (a dismissed prompt leaves a blocking one) with one for the local network only.
func allowFirewall() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	netsh := func(args string) error {
		c := exec.Command("netsh")
		c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CmdLine: "netsh advfirewall firewall " + args}
		return c.Run()
	}
	netsh(`delete rule name=all program="` + exe + `"`) // fails when there is none
	if err := netsh(`add rule name="Phone Remote" dir=in action=allow remoteip=localsubnet program="` + exe + `"`); err != nil {
		messageBox("Windows did not accept the firewall change.\n\n" + err.Error())
		return
	}
	messageBox("Done. Your phone can now connect.")
}

func openURL(url string) {
	if err := windows.ShellExecute(0, wide("open"), wide(url), nil, nil, windows.SW_SHOWNORMAL); err != nil {
		log.Print("open page: ", err)
	}
}

func messageBox(text string) {
	windows.MessageBox(0, wide(text), wide(appName), 0x40)
}

// ---- tray icon ----

type windowClass struct {
	size, style            uint32
	proc                   uintptr
	clsExtra, wndExtra     int32
	instance, icon, cursor uintptr
	background             uintptr
	menu, name             *uint16
	iconSmall              uintptr
}

type notifyIcon struct {
	size        uint32
	hwnd        uintptr
	id, flags   uint32
	callback    uint32
	icon        uintptr
	tip         [128]uint16
	state, mask uint32
	info        [256]uint16
	version     uint32
	infoTitle   [64]uint16
	infoFlags   uint32
	guid        [16]byte
	balloonIcon uintptr
}

type winMsg struct {
	hwnd    uintptr
	message uint32
	wparam  uintptr
	lparam  uintptr
	time    uint32
	pt      point
	_       uint32
}

const trayMessage = 0x8001

func runTray(port int) {
	runtime.LockOSThread()
	var inst windows.Handle
	windows.GetModuleHandleEx(0, nil, &inst)
	icon, _, _ := pLoadIcon.Call(uintptr(inst), 1)
	taskbarCreated, _, _ := pRegisterWindowMsg.Call(uintptr(unsafe.Pointer(wide("TaskbarCreated"))))

	var nid notifyIcon
	addIcon := func() {
		r, _, _ := pShellNotifyIcon.Call(0, uintptr(unsafe.Pointer(&nid)))
		if r == 0 { // already there, or the taskbar is not ready (it announces itself later)
			pShellNotifyIcon.Call(1, uintptr(unsafe.Pointer(&nid)))
		}
	}
	menu := func(hwnd uintptr) {
		const open, admin, quit, disconnect = 1, 2, 3, 4
		m, _, _ := pCreatePopupMenu.Call()
		defer pDestroyMenu.Call(m)
		add := func(id int, text string) {
			pAppendMenu.Call(m, 0, uintptr(id), uintptr(unsafe.Pointer(wide(text))))
		}
		add(open, "Connect a phone")
		if phoneCount() > 0 {
			add(disconnect, "Disconnect the phone")
		}
		if !isAdmin() {
			add(admin, "Restart as administrator (to control admin windows)")
		}
		pAppendMenu.Call(m, 0x800, 0, 0)
		add(quit, "Quit")
		p, _ := cursorPos()
		pSetForegroundWindow.Call(hwnd)
		const returnCmd, rightButton = 0x100, 2
		cmd, _, _ := pTrackPopupMenu.Call(m, returnCmd|rightButton, uintptr(p.x), uintptr(p.y), 0, hwnd, 0)
		switch cmd {
		case open:
			openURL(pcPage(port))
		case disconnect:
			disconnectPhones()
		case admin:
			if err := runElevated("--takeover"); err == nil {
				pPostQuitMessage.Call(0)
			}
		case quit:
			pPostQuitMessage.Call(0)
		}
	}

	proc := windows.NewCallback(func(hwnd, msg, wp, lp uintptr) uintptr {
		switch {
		case msg == trayMessage:
			switch lp & 0xFFFF {
			case 0x0202: // left click
				openURL(pcPage(port))
			case 0x0205: // right click
				menu(hwnd)
			}
			return 0
		case taskbarCreated != 0 && msg == taskbarCreated: // Explorer restarted
			addIcon()
			return 0
		}
		r, _, _ := pDefWindowProc.Call(hwnd, msg, wp, lp)
		return r
	})
	name := wide("PhoneRemoteTray")
	wc := windowClass{proc: proc, instance: uintptr(inst), name: name}
	wc.size = uint32(unsafe.Sizeof(wc))
	pRegisterClass.Call(uintptr(unsafe.Pointer(&wc)))
	hwnd, _, err := pCreateWindow.Call(0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(wide(appName))), 0, 0, 0, 0, 0, 0, 0, uintptr(inst), 0)
	if hwnd == 0 {
		log.Print("tray window: ", err)
		select {} // keep serving without a tray icon
	}

	nid = notifyIcon{hwnd: hwnd, id: 1, flags: 1 | 2 | 4, callback: trayMessage, icon: icon}
	nid.size = uint32(unsafe.Sizeof(nid))
	copy(nid.tip[:], windows.StringToUTF16(strings.TrimSpace(appName)))
	addIcon()
	defer pShellNotifyIcon.Call(2, uintptr(unsafe.Pointer(&nid)))

	var m winMsg
	for {
		r, _, _ := pGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
}
