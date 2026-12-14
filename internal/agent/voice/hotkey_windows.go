//go:build windows

package voice

import (
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/windows"
)

const pttPollInterval = 15 * time.Millisecond

var (
	user32DLL            = windows.NewLazySystemDLL("user32.dll")
	procGetAsyncKeyState = user32DLL.NewProc("GetAsyncKeyState")
)

// HotkeyMonitor provides non-invasive Windows global push-to-talk (PTT) detection via
// user32.dll GetAsyncKeyState polled every 15 ms ONLY while PTT mode is enabled.
// Avoids WH_KEYBOARD_LL hooks to stay completely anti-cheat friendly.
type HotkeyMonitor struct {
	opMu     sync.Mutex // Serializes Configure and Close end-to-end
	onChange func(active bool)
	enabled  bool
	vk       uint16
	stopCh   chan struct{}
	doneCh   chan struct{}
	closed   bool

	osPressed     atomic.Bool
	manualPressed atomic.Bool
	lastReported  atomic.Bool
}

// NewHotkeyMonitor constructs a Windows global PTT HotkeyMonitor.
func NewHotkeyMonitor(onChange func(active bool)) *HotkeyMonitor {
	return &HotkeyMonitor{
		onChange: onChange,
	}
}

// Supported reports true on Windows because global GetAsyncKeyState polling is available.
func (m *HotkeyMonitor) Supported() bool {
	return true
}

func (m *HotkeyMonitor) stopWorkerLocked() {
	if m.stopCh != nil {
		close(m.stopCh)
		m.stopCh = nil
	}
	if m.doneCh != nil {
		<-m.doneCh
		m.doneCh = nil
	}
}

// Configure enables or disables global PTT polling for keyName (e.g. "V", "Alt", "CapsLock", "F2").
func (m *HotkeyMonitor) Configure(enabled bool, keyName string) {
	m.opMu.Lock()
	if m.closed {
		m.opMu.Unlock()
		return
	}
	vk, ok := parseWindowsVK(keyName)
	wantRun := enabled && ok
	if m.enabled == wantRun && m.vk == vk {
		m.opMu.Unlock()
		return
	}

	// Stop any existing polling goroutine cleanly before changing state or starting a new one.
	m.stopWorkerLocked()
	m.enabled = wantRun
	m.vk = vk

	if !wantRun {
		m.osPressed.Store(false)
		m.manualPressed.Store(false)
		m.opMu.Unlock()
		m.notifyIfChanged()
		return
	}

	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	m.stopCh = stopCh
	m.doneCh = doneCh
	m.opMu.Unlock()

	go m.pollLoop(vk, stopCh, doneCh)
}

// IsPressed reports whether the configured PTT hotkey is currently held down.
func (m *HotkeyMonitor) IsPressed() bool {
	return m.osPressed.Load() || m.manualPressed.Load()
}

// SetManualPressed updates PTT state from the GUI/WebView keydown/keyup events.
func (m *HotkeyMonitor) SetManualPressed(active bool) {
	m.manualPressed.Store(active)
	m.notifyIfChanged()
}

// Close stops any active polling goroutine and releases resources.
func (m *HotkeyMonitor) Close() {
	m.opMu.Lock()
	if m.closed {
		m.opMu.Unlock()
		return
	}
	m.closed = true
	m.enabled = false
	m.stopWorkerLocked()
	m.opMu.Unlock()

	m.osPressed.Store(false)
	m.manualPressed.Store(false)
}

func (m *HotkeyMonitor) pollLoop(vk uint16, stopCh, doneCh chan struct{}) {
	defer close(doneCh)
	ticker := time.NewTicker(pttPollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			r1, _, _ := procGetAsyncKeyState.Call(uintptr(vk))
			pressed := (r1 & 0x8000) != 0
			if m.osPressed.Swap(pressed) != pressed {
				m.notifyIfChanged()
			}
		}
	}
}

func (m *HotkeyMonitor) notifyIfChanged() {
	active := m.IsPressed()
	if m.lastReported.Swap(active) != active && m.onChange != nil {
		m.onChange(active)
	}
}

func parseWindowsVK(name string) (uint16, bool) {
	s := strings.ToUpper(strings.TrimSpace(name))
	if s == "" {
		return 0, false
	}
	// Single ASCII letter or digit matches its Windows VK code directly.
	if len(s) == 1 {
		ch := s[0]
		if (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') {
			return uint16(ch), true
		}
		if ch == '`' || ch == '~' {
			return 0xC0, true // VK_OEM_3
		}
	}
	switch s {
	case "ALT", "MENU":
		return 0x12, true // VK_MENU
	case "LALT", "LEFTALT":
		return 0xA4, true // VK_LMENU
	case "RALT", "RIGHTALT":
		return 0xA5, true // VK_RMENU
	case "CTRL", "CONTROL":
		return 0x11, true // VK_CONTROL
	case "LCTRL", "LEFTCTRL":
		return 0xA2, true // VK_LCONTROL
	case "RCTRL", "RIGHTCTRL":
		return 0xA3, true // VK_RCONTROL
	case "SHIFT":
		return 0x10, true // VK_SHIFT
	case "LSHIFT", "LEFTSHIFT":
		return 0xA0, true // VK_LSHIFT
	case "RSHIFT", "RIGHTSHIFT":
		return 0xA1, true // VK_RSHIFT
	case "CAPSLOCK", "CAPS":
		return 0x14, true // VK_CAPITAL
	case "BACKQUOTE", "GRAVE", "TILDE":
		return 0xC0, true // VK_OEM_3
	case "SPACE":
		return 0x20, true // VK_SPACE
	case "TAB":
		return 0x09, true // VK_TAB
	case "MOUSE4", "XBUTTON1", "MB4":
		return 0x05, true // VK_XBUTTON1
	case "MOUSE5", "XBUTTON2", "MB5":
		return 0x06, true // VK_XBUTTON2
	case "F1":
		return 0x70, true
	case "F2":
		return 0x71, true
	case "F3":
		return 0x72, true
	case "F4":
		return 0x73, true
	case "F5":
		return 0x74, true
	case "F6":
		return 0x75, true
	case "F7":
		return 0x76, true
	case "F8":
		return 0x77, true
	case "F9":
		return 0x78, true
	case "F10":
		return 0x79, true
	case "F11":
		return 0x7A, true
	case "F12":
		return 0x7B, true
	default:
		return 0, false
	}
}
