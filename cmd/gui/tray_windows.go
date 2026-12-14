//go:build windows

package main

import (
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32DLL   = windows.NewLazySystemDLL("user32.dll")
	shell32DLL  = windows.NewLazySystemDLL("shell32.dll")
	kernel32DLL = windows.NewLazySystemDLL("kernel32.dll")

	procGetModuleHandleW         = kernel32DLL.NewProc("GetModuleHandleW")
	procRegisterClassExW         = user32DLL.NewProc("RegisterClassExW")
	procUnregisterClassW         = user32DLL.NewProc("UnregisterClassW")
	procCreateWindowExW          = user32DLL.NewProc("CreateWindowExW")
	procDestroyWindow            = user32DLL.NewProc("DestroyWindow")
	procDefWindowProcW           = user32DLL.NewProc("DefWindowProcW")
	procGetMessageW              = user32DLL.NewProc("GetMessageW")
	procTranslateMessage         = user32DLL.NewProc("TranslateMessage")
	procDispatchMessageW         = user32DLL.NewProc("DispatchMessageW")
	procPostMessageW             = user32DLL.NewProc("PostMessageW")
	procPostQuitMessage          = user32DLL.NewProc("PostQuitMessage")
	procRegisterWindowMessageW   = user32DLL.NewProc("RegisterWindowMessageW")
	procGetSystemMetrics         = user32DLL.NewProc("GetSystemMetrics")
	procCreateIconFromResourceEx = user32DLL.NewProc("CreateIconFromResourceEx")
	procLoadIconW                = user32DLL.NewProc("LoadIconW")
	procDestroyIcon              = user32DLL.NewProc("DestroyIcon")
	procCreatePopupMenu          = user32DLL.NewProc("CreatePopupMenu")
	procAppendMenuW              = user32DLL.NewProc("AppendMenuW")
	procTrackPopupMenu           = user32DLL.NewProc("TrackPopupMenu")
	procDestroyMenu              = user32DLL.NewProc("DestroyMenu")
	procSetForegroundWindow      = user32DLL.NewProc("SetForegroundWindow")
	procGetCursorPos             = user32DLL.NewProc("GetCursorPos")
	procShellNotifyIconW         = shell32DLL.NewProc("Shell_NotifyIconW")
)

const (
	wmNull          = 0x0000
	wmDestroy       = 0x0002
	wmClose         = 0x0010
	wmCancelMode    = 0x001F
	wmContextMenu   = 0x007B
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205
	wmAppTray       = 0x8000 + 1
	wmAppUpdateTray = 0x8000 + 2

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString    = 0x00000000
	mfGrayed    = 0x00000001
	mfDisabled  = 0x00000002
	mfSeparator = 0x00000800

	tpmRightButton = 0x0002
	tpmNoNotify    = 0x0080
	tpmReturnCmd   = 0x0100

	smCxSmIcon = 49
	smCySmIcon = 50

	idiApplication = 32512

	trayMenuIDStatus = 1000
	trayMenuIDShow   = 1001
	trayMenuIDCopy   = 1002
	trayMenuIDMute   = 1003
	trayMenuIDDeafen = 1004
	trayMenuIDQuit   = 1005
)

type winGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

type winPoint struct {
	X int32
	Y int32
}

type winMSG struct {
	HWnd    windows.Handle
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      winPoint
}

type winWndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     windows.Handle
	HIcon         windows.Handle
	HCursor       windows.Handle
	HbrBackground windows.Handle
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       windows.Handle
}

type winNotifyIconDataW struct {
	CbSize           uint32
	HWnd             windows.Handle
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            windows.Handle
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         winGUID
	HBalloonIcon     windows.Handle
}

type windowsTray struct {
	mu                sync.RWMutex
	cb                trayCallbacks
	snap              trayMenuSnapshot
	hwnd              windows.Handle
	hicon             windows.Handle
	ownedIcon         bool
	taskbarCreatedMsg uint32
	done              chan struct{}
}

var (
	winTrayGlobalMu sync.RWMutex
	winTrayGlobal   *windowsTray
	winTrayWndProc  = syscall.NewCallback(windowsTrayWndProc)
)

func newPlatformTray() platformTray {
	return &windowsTray{}
}

func activatePlatformWindow() {}

func (t *windowsTray) Start(cb trayCallbacks, initial trayMenuSnapshot) bool {
	t.mu.Lock()
	t.cb = cb
	t.snap = initial
	t.done = make(chan struct{})
	t.mu.Unlock()

	ready := make(chan bool, 1)
	go t.runLoop(ready)
	return <-ready
}

func (t *windowsTray) Update(snap trayMenuSnapshot) {
	t.mu.Lock()
	t.snap = snap
	hwnd := t.hwnd
	t.mu.Unlock()
	if hwnd != 0 {
		_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmAppUpdateTray, 0, 0)
	}
}

func (t *windowsTray) Stop() {
	t.mu.RLock()
	hwnd := t.hwnd
	done := t.done
	t.mu.RUnlock()
	if hwnd != 0 {
		// Dismiss any open modal TrackPopupMenu before requesting window close.
		_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmCancelMode, 0, 0)
		_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmClose, 0, 0)
	}
	if done != nil {
		<-done
	}
}

func (t *windowsTray) runLoop(ready chan<- bool) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(t.done)

	hInst, _, _ := procGetModuleHandleW.Call(0)
	className, err := windows.UTF16PtrFromString("LANPartyTrayWindowClass")
	if err != nil {
		ready <- false
		return
	}
	windowTitle, _ := windows.UTF16PtrFromString("LANPartyTray")

	wc := winWndClassExW{
		CbSize:        uint32(unsafe.Sizeof(winWndClassExW{})),
		LpfnWndProc:   winTrayWndProc,
		HInstance:     windows.Handle(hInst),
		LpszClassName: className,
	}
	atom, _, _ := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		// Class may already be registered in the same process; continue to CreateWindowExW.
		_ = atom
	}
	defer procUnregisterClassW.Call(uintptr(unsafe.Pointer(className)), hInst)

	winTrayGlobalMu.Lock()
	winTrayGlobal = t
	winTrayGlobalMu.Unlock()
	defer func() {
		winTrayGlobalMu.Lock()
		if winTrayGlobal == t {
			winTrayGlobal = nil
		}
		winTrayGlobalMu.Unlock()
	}()

	hwndRaw, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(windowTitle)),
		0,
		0, 0, 0, 0,
		0, 0,
		hInst,
		0,
	)
	if hwndRaw == 0 {
		ready <- false
		return
	}
	hwnd := windows.Handle(hwndRaw)

	hicon, owned := loadWinTrayIcon()
	tbName, _ := windows.UTF16PtrFromString("TaskbarCreated")
	tbMsg, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(tbName)))

	t.mu.Lock()
	t.hwnd = hwnd
	t.hicon = hicon
	t.ownedIcon = owned
	t.taskbarCreatedMsg = uint32(tbMsg)
	snap := t.snap
	t.mu.Unlock()

	if !t.notifyIcon(nimAdd, snap.Tooltip) {
		_, _, _ = procDestroyWindow.Call(uintptr(hwnd))
		if owned && hicon != 0 {
			_, _, _ = procDestroyIcon.Call(uintptr(hicon))
		}
		t.mu.Lock()
		t.hwnd = 0
		t.hicon = 0
		t.mu.Unlock()
		ready <- false
		return
	}

	ready <- true

	var msg winMSG
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}

	if owned && hicon != 0 {
		_, _, _ = procDestroyIcon.Call(uintptr(hicon))
	}
	t.mu.Lock()
	t.hwnd = 0
	t.hicon = 0
	t.mu.Unlock()
}

func loadWinTrayIcon() (windows.Handle, bool) {
	cx, _, _ := procGetSystemMetrics.Call(smCxSmIcon)
	cy, _, _ := procGetSystemMetrics.Call(smCySmIcon)
	if cx == 0 {
		cx = 32
	}
	if cy == 0 {
		cy = 32
	}
	if entry, _, _, err := selectBestICOEntry(trayIconICO, int(cx)); err == nil && len(entry) > 0 {
		h, _, _ := procCreateIconFromResourceEx.Call(
			uintptr(unsafe.Pointer(&entry[0])),
			uintptr(len(entry)),
			1,
			0x00030000,
			cx,
			cy,
			0,
		)
		if h != 0 {
			return windows.Handle(h), true
		}
	}
	h, _, _ := procLoadIconW.Call(0, idiApplication)
	return windows.Handle(h), false
}

func (t *windowsTray) notifyIcon(action uint32, tooltip string) bool {
	t.mu.RLock()
	hwnd := t.hwnd
	hicon := t.hicon
	t.mu.RUnlock()
	if hwnd == 0 {
		return false
	}
	var nid winNotifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = hwnd
	nid.UID = 1
	if action != nimDelete {
		nid.UFlags = nifMessage | nifIcon | nifTip
		nid.UCallbackMessage = wmAppTray
		nid.HIcon = hicon
		copyUTF16Truncated(nid.SzTip[:], tooltip)
	}
	ret, _, _ := procShellNotifyIconW.Call(uintptr(action), uintptr(unsafe.Pointer(&nid)))
	return ret != 0
}

func copyUTF16Truncated(dst []uint16, s string) {
	if len(dst) == 0 {
		return
	}
	u, err := windows.UTF16FromString(s)
	if err != nil {
		dst[0] = 0
		return
	}
	maxCopy := len(dst) - 1
	if len(u)-1 < maxCopy {
		maxCopy = len(u) - 1
	}
	copy(dst[:maxCopy], u[:maxCopy])
	dst[maxCopy] = 0
}

func (t *windowsTray) showContextMenu(hwnd windows.Handle) {
	t.mu.RLock()
	snap := t.snap
	cb := t.cb
	t.mu.RUnlock()

	hMenuRaw, _, _ := procCreatePopupMenu.Call()
	if hMenuRaw == 0 {
		return
	}
	hMenu := windows.Handle(hMenuRaw)
	defer procDestroyMenu.Call(uintptr(hMenu))

	appendWinMenuItem(hMenu, mfString|mfDisabled|mfGrayed, trayMenuIDStatus, snap.StatusLabel)
	appendWinMenuSeparator(hMenu)
	appendWinMenuItem(hMenu, mfString, trayMenuIDShow, snap.ShowLabel)

	copyFlags := uint32(mfString)
	if !snap.CopyEnabled {
		copyFlags |= mfDisabled | mfGrayed
	}
	appendWinMenuItem(hMenu, copyFlags, trayMenuIDCopy, snap.CopyLabel)

	appendWinMenuSeparator(hMenu)

	muteFlags := uint32(mfString)
	if !snap.MuteEnabled {
		muteFlags |= mfDisabled | mfGrayed
	}
	appendWinMenuItem(hMenu, muteFlags, trayMenuIDMute, snap.MuteLabel)

	deafFlags := uint32(mfString)
	if !snap.DeafenEnabled {
		deafFlags |= mfDisabled | mfGrayed
	}
	appendWinMenuItem(hMenu, deafFlags, trayMenuIDDeafen, snap.DeafenLabel)

	appendWinMenuSeparator(hMenu)
	appendWinMenuItem(hMenu, mfString, trayMenuIDQuit, snap.QuitLabel)

	var pt winPoint
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWindow.Call(uintptr(hwnd))
	cmd, _, _ := procTrackPopupMenu.Call(
		uintptr(hMenu),
		tpmRightButton|tpmReturnCmd|tpmNoNotify,
		uintptr(pt.X),
		uintptr(pt.Y),
		0,
		uintptr(hwnd),
		0,
	)
	_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmNull, 0, 0)

	switch uint32(cmd) {
	case trayMenuIDShow:
		if cb.OnShow != nil {
			go cb.OnShow()
		}
	case trayMenuIDCopy:
		if cb.OnCopyInvite != nil {
			go cb.OnCopyInvite()
		}
	case trayMenuIDMute:
		if cb.OnToggleMute != nil {
			go cb.OnToggleMute()
		}
	case trayMenuIDDeafen:
		if cb.OnToggleDeaf != nil {
			go cb.OnToggleDeaf()
		}
	case trayMenuIDQuit:
		if cb.OnQuit != nil {
			go cb.OnQuit()
		}
	}
}

func appendWinMenuItem(hMenu windows.Handle, flags uint32, id uintptr, label string) {
	p, err := windows.UTF16PtrFromString(label)
	if err != nil {
		return
	}
	_, _, _ = procAppendMenuW.Call(uintptr(hMenu), uintptr(flags), id, uintptr(unsafe.Pointer(p)))
}

func appendWinMenuSeparator(hMenu windows.Handle) {
	_, _, _ = procAppendMenuW.Call(uintptr(hMenu), mfSeparator, 0, 0)
}

func windowsTrayWndProc(hwnd windows.Handle, msg uint32, wParam, lParam uintptr) uintptr {
	winTrayGlobalMu.RLock()
	t := winTrayGlobal
	winTrayGlobalMu.RUnlock()

	if t != nil {
		switch msg {
		case wmAppTray:
			switch uint32(lParam) {
			case wmLButtonUp, wmLButtonDblClk:
				t.mu.RLock()
				onShow := t.cb.OnShow
				t.mu.RUnlock()
				if onShow != nil {
					go onShow()
				}
				return 0
			case wmRButtonUp, wmContextMenu:
				t.showContextMenu(hwnd)
				return 0
			}
		case wmAppUpdateTray:
			t.mu.RLock()
			tip := t.snap.Tooltip
			t.mu.RUnlock()
			t.notifyIcon(nimModify, tip)
			return 0
		case wmClose:
			t.notifyIcon(nimDelete, "")
			_, _, _ = procDestroyWindow.Call(uintptr(hwnd))
			return 0
		case wmDestroy:
			_, _, _ = procPostQuitMessage.Call(0)
			return 0
		default:
			t.mu.RLock()
			tbMsg := t.taskbarCreatedMsg
			tip := t.snap.Tooltip
			t.mu.RUnlock()
			if tbMsg != 0 && msg == tbMsg {
				t.notifyIcon(nimAdd, tip)
				return 0
			}
		}
	}

	ret, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(msg), wParam, lParam)
	return ret
}
