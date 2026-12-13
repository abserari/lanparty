//go:build !windows

package voice

import "sync/atomic"

// HotkeyMonitor is the non-Windows stub for global PTT hotkey detection.
// Supported() returns false so the GUI displays "按键说话（窗口聚焦时生效）" gracefully
// and feeds window-focused keydown/keyup events via SetManualPressed.
type HotkeyMonitor struct {
	onChange      func(active bool)
	manualPressed atomic.Bool
	lastReported  atomic.Bool
}

// NewHotkeyMonitor constructs a non-Windows HotkeyMonitor stub.
func NewHotkeyMonitor(onChange func(active bool)) *HotkeyMonitor {
	return &HotkeyMonitor{
		onChange: onChange,
	}
}

// Supported reports false on non-Windows platforms where global OS hotkey polling is disabled.
func (m *HotkeyMonitor) Supported() bool {
	return false
}

// Configure is a no-op on non-Windows platforms (window-focus PTT is driven by SetManualPressed).
func (m *HotkeyMonitor) Configure(enabled bool, _ string) {
	if !enabled {
		m.SetManualPressed(false)
	}
}

// IsPressed reports whether PTT is currently active via window-focus events.
func (m *HotkeyMonitor) IsPressed() bool {
	return m.manualPressed.Load()
}

// SetManualPressed updates PTT state from GUI/WebView keydown/keyup events.
func (m *HotkeyMonitor) SetManualPressed(active bool) {
	m.manualPressed.Store(active)
	if m.lastReported.Swap(active) != active && m.onChange != nil {
		m.onChange(active)
	}
}

// Close resets manual PTT state.
func (m *HotkeyMonitor) Close() {
	m.manualPressed.Store(false)
	m.lastReported.Store(false)
}
