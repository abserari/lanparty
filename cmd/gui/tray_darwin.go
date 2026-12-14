//go:build darwin && cgo

package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa
#include <stdlib.h>

void lpDarwinTrayStart(
	const void *iconBytes, int iconLen,
	const char *tooltip,
	const char *statusLabel,
	const char *showLabel,
	const char *copyLabel, int copyEnabled,
	const char *muteLabel, int muteEnabled,
	const char *deafenLabel, int deafenEnabled,
	const char *quitLabel);

void lpDarwinTrayUpdate(
	const char *tooltip,
	const char *statusLabel,
	const char *showLabel,
	const char *copyLabel, int copyEnabled,
	const char *muteLabel, int muteEnabled,
	const char *deafenLabel, int deafenEnabled,
	const char *quitLabel);

void lpDarwinTrayStop(void);
void lpDarwinActivateApp(void);
*/
import "C"

import (
	"sync"
	"unsafe"
)

const (
	darwinActionShow   = 1
	darwinActionCopy   = 2
	darwinActionMute   = 3
	darwinActionDeafen = 4
	darwinActionQuit   = 5
)

var (
	darwinTrayMu sync.RWMutex
	darwinTrayCB trayCallbacks
)

type darwinTray struct{}

func newPlatformTray() platformTray {
	return &darwinTray{}
}

func activatePlatformWindow() {
	C.lpDarwinActivateApp()
}

func boolToCInt(b bool) C.int {
	if b {
		return 1
	}
	return 0
}

func (t *darwinTray) Start(cb trayCallbacks, initial trayMenuSnapshot) bool {
	darwinTrayMu.Lock()
	darwinTrayCB = cb
	darwinTrayMu.Unlock()

	cTip := C.CString(initial.Tooltip)
	cStatus := C.CString(initial.StatusLabel)
	cShow := C.CString(initial.ShowLabel)
	cCopy := C.CString(initial.CopyLabel)
	cMute := C.CString(initial.MuteLabel)
	cDeaf := C.CString(initial.DeafenLabel)
	cQuit := C.CString(initial.QuitLabel)
	defer func() {
		C.free(unsafe.Pointer(cTip))
		C.free(unsafe.Pointer(cStatus))
		C.free(unsafe.Pointer(cShow))
		C.free(unsafe.Pointer(cCopy))
		C.free(unsafe.Pointer(cMute))
		C.free(unsafe.Pointer(cDeaf))
		C.free(unsafe.Pointer(cQuit))
	}()

	var iconPtr unsafe.Pointer
	if len(trayIconPNG) > 0 {
		iconPtr = unsafe.Pointer(&trayIconPNG[0])
	}
	C.lpDarwinTrayStart(
		iconPtr, C.int(len(trayIconPNG)),
		cTip, cStatus, cShow,
		cCopy, boolToCInt(initial.CopyEnabled),
		cMute, boolToCInt(initial.MuteEnabled),
		cDeaf, boolToCInt(initial.DeafenEnabled),
		cQuit,
	)
	return true
}

func (t *darwinTray) Update(snap trayMenuSnapshot) {
	cTip := C.CString(snap.Tooltip)
	cStatus := C.CString(snap.StatusLabel)
	cShow := C.CString(snap.ShowLabel)
	cCopy := C.CString(snap.CopyLabel)
	cMute := C.CString(snap.MuteLabel)
	cDeaf := C.CString(snap.DeafenLabel)
	cQuit := C.CString(snap.QuitLabel)
	defer func() {
		C.free(unsafe.Pointer(cTip))
		C.free(unsafe.Pointer(cStatus))
		C.free(unsafe.Pointer(cShow))
		C.free(unsafe.Pointer(cCopy))
		C.free(unsafe.Pointer(cMute))
		C.free(unsafe.Pointer(cDeaf))
		C.free(unsafe.Pointer(cQuit))
	}()

	C.lpDarwinTrayUpdate(
		cTip, cStatus, cShow,
		cCopy, boolToCInt(snap.CopyEnabled),
		cMute, boolToCInt(snap.MuteEnabled),
		cDeaf, boolToCInt(snap.DeafenEnabled),
		cQuit,
	)
}

func (t *darwinTray) Stop() {
	darwinTrayMu.Lock()
	darwinTrayCB = trayCallbacks{}
	darwinTrayMu.Unlock()
	C.lpDarwinTrayStop()
}

//export lpDarwinTrayAction
func lpDarwinTrayAction(action C.int) {
	darwinTrayMu.RLock()
	cb := darwinTrayCB
	darwinTrayMu.RUnlock()

	switch int(action) {
	case darwinActionShow:
		if cb.OnShow != nil {
			go cb.OnShow()
		}
	case darwinActionCopy:
		if cb.OnCopyInvite != nil {
			go cb.OnCopyInvite()
		}
	case darwinActionMute:
		if cb.OnToggleMute != nil {
			go cb.OnToggleMute()
		}
	case darwinActionDeafen:
		if cb.OnToggleDeaf != nil {
			go cb.OnToggleDeaf()
		}
	case darwinActionQuit:
		if cb.OnQuit != nil {
			go cb.OnQuit()
		}
	}
}
