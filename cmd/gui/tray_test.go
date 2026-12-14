package main

import (
	"strings"
	"sync"
	"testing"
)

type fakePlatformTray struct {
	mu      sync.Mutex
	avail   bool
	started bool
	stopped bool
	updates []trayMenuSnapshot
	cb      trayCallbacks
}

func (f *fakePlatformTray) Start(cb trayCallbacks, initial trayMenuSnapshot) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = true
	f.cb = cb
	f.updates = append(f.updates, initial)
	return f.avail
}

func (f *fakePlatformTray) Update(snap trayMenuSnapshot) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates = append(f.updates, snap)
}

func (f *fakePlatformTray) Stop() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = true
}

func TestBuildTrayMenuSnapshots(t *testing.T) {
	idle := buildTrayMenu(trayState{})
	if idle.CopyEnabled || idle.MuteEnabled || idle.DeafenEnabled {
		t.Fatalf("idle tray should disable room/voice actions, got %+v", idle)
	}
	if !strings.Contains(idle.Tooltip, "待机") {
		t.Fatalf("unexpected idle tooltip: %q", idle.Tooltip)
	}

	active := buildTrayMenu(trayState{
		InRoom:       true,
		RoomCode:     "8848",
		Role:         "host",
		InviteCode:   "LP1-demo",
		MemberCount:  4,
		InVoice:      true,
		VoiceChannel: "房间 #8848 语音",
		Muted:        false,
		Deafened:     false,
	})
	if !active.CopyEnabled || !active.MuteEnabled || !active.DeafenEnabled {
		t.Fatalf("active room+voice tray should enable actions, got %+v", active)
	}
	if !strings.Contains(active.StatusLabel, "#8848") || !strings.Contains(active.StatusLabel, "房主") {
		t.Fatalf("unexpected status label: %q", active.StatusLabel)
	}
	if !strings.Contains(active.MuteLabel, "开麦中") || !strings.Contains(active.DeafenLabel, "收听中") {
		t.Fatalf("unexpected voice labels: mute=%q deafen=%q", active.MuteLabel, active.DeafenLabel)
	}

	muted := buildTrayMenu(trayState{
		InVoice:      true,
		VoiceChannel: "开黑大厅",
		Muted:        true,
		Deafened:     true,
	})
	if muted.CopyEnabled {
		t.Fatalf("standalone voice without room should not enable copy invite")
	}
	if !strings.Contains(muted.MuteLabel, "已闭麦") || !strings.Contains(muted.DeafenLabel, "已静音") {
		t.Fatalf("unexpected muted labels: mute=%q deafen=%q", muted.MuteLabel, muted.DeafenLabel)
	}
}

func TestSelectBestICOEntryEmbeddedIcon(t *testing.T) {
	if len(trayIconICO) == 0 || len(trayIconPNG) == 0 {
		t.Fatal("embedded tray icons must be non-empty")
	}
	entry, w, h, err := selectBestICOEntry(trayIconICO, 32)
	if err != nil {
		t.Fatalf("selectBestICOEntry failed: %v", err)
	}
	if len(entry) == 0 || w <= 0 || h <= 0 {
		t.Fatalf("unexpected ICO entry: len=%d size=%dx%d", len(entry), w, h)
	}
}

func TestTrayCloseToTrayAndDeduplication(t *testing.T) {
	app := NewApp()
	fake := &fakePlatformTray{avail: true}
	app.tray = &trayController{impl: fake}
	defer app.shutdown(nil)

	if !app.tray.start(trayCallbacks{}, app.currentTrayState()) {
		t.Fatal("expected fake tray to start")
	}
	if !app.TrayAvailable() {
		t.Fatal("expected TrayAvailable() == true")
	}

	// Identical state updates are deduplicated.
	app.syncTray()
	app.syncTray()
	fake.mu.Lock()
	gotUpdates := len(fake.updates)
	fake.mu.Unlock()
	if gotUpdates != 1 {
		t.Fatalf("expected deduplicated update count = 1, got %d", gotUpdates)
	}

	// Updating room status triggers a new tray snapshot.
	app.mu.Lock()
	app.status.Running = true
	app.status.RoomCode = "8848"
	app.status.Role = "host"
	app.status.InviteCode = "LP1-test"
	app.mu.Unlock()
	app.syncTray()
	fake.mu.Lock()
	gotUpdates = len(fake.updates)
	last := fake.updates[len(fake.updates)-1]
	fake.mu.Unlock()
	if gotUpdates != 2 || !last.CopyEnabled {
		t.Fatalf("expected 2nd tray update with CopyEnabled=true, got count=%d last=%+v", gotUpdates, last)
	}

	// Idle + closeToTray enabled + tray available => beforeClose intercepts to hide to tray.
	app.mu.Lock()
	app.status.Running = false
	app.mu.Unlock()
	app.SetCloseToTray(true)
	if !app.beforeClose(nil) {
		t.Fatal("expected beforeClose to intercept when closeToTray && TrayAvailable")
	}

	// HideToTray reports true when tray is available.
	if !app.HideToTray() {
		t.Fatal("expected HideToTray() == true when tray available")
	}

	// ForceQuit bypasses closeToTray.
	app.mu.Lock()
	app.forceQuit = true
	app.mu.Unlock()
	if app.beforeClose(nil) {
		t.Fatal("expected ForceQuit to bypass closeToTray")
	}

	// When tray is unavailable, idle + closeToTray must NOT trap the user from closing.
	app2 := NewApp()
	app2.tray = &trayController{impl: &fakePlatformTray{avail: false}}
	app2.tray.start(trayCallbacks{}, app2.currentTrayState())
	app2.SetCloseToTray(true)
	if app2.beforeClose(nil) {
		t.Fatal("expected idle beforeClose to allow exit when tray is unavailable")
	}
	if app2.HideToTray() {
		t.Fatal("expected HideToTray() == false when tray is unavailable")
	}
}
