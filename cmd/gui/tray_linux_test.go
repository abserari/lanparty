//go:build linux

package main

import (
	"testing"
)

func TestLinuxSNIPropertiesAndUnknownPropertyNoPanic(t *testing.T) {
	tr := &linuxTray{
		snap:    buildTrayMenu(trayState{InRoom: true, RoomCode: "8848", Role: "host"}),
		pixmaps: decodePNGToSNIPixmap(trayIconPNG, 32),
	}
	if len(tr.pixmaps) != 1 || tr.pixmaps[0].Width != 32 || tr.pixmaps[0].Height != 32 {
		t.Fatalf("unexpected decoded pixmaps: %+v", tr.pixmaps)
	}
	if len(tr.pixmaps[0].Pixels) != 32*32*4 {
		t.Fatalf("expected 4096 ARGB32 bytes, got %d", len(tr.pixmaps[0].Pixels))
	}
	nonZeroAlpha := 0
	for i := 0; i < len(tr.pixmaps[0].Pixels); i += 4 {
		if tr.pixmaps[0].Pixels[i] > 0 {
			nonZeroAlpha++
		}
	}
	if nonZeroAlpha < 100 {
		t.Fatalf("expected visible icon pixels, got only %d non-transparent pixels", nonZeroAlpha)
	}

	props := &linuxSNIProps{tray: tr}
	for _, key := range []string{
		"Category", "Id", "Title", "Status", "IconName", "IconThemePath",
		"IconPixmap", "OverlayIconName", "AttentionIconName", "Menu", "ToolTip",
	} {
		if _, err := props.Get(sniInterface, key); err != nil {
			t.Fatalf("Get(%q) returned unexpected error: %v", key, err)
		}
	}

	// Regression test: unknown properties must return a non-nil D-Bus error without panicking.
	if _, err := props.Get(sniInterface, "XAyatanaLabel"); err == nil {
		t.Fatal("expected error for unknown property, got nil")
	} else if err.Name != "org.freedesktop.DBus.Error.InvalidArgs" {
		t.Fatalf("unexpected D-Bus error name: %q", err.Name)
	}

	menuObj := &linuxMenuObject{tray: tr}
	if _, err := menuObj.GetProperty(linuxMenuIDShow, "unknown-prop"); err == nil {
		t.Fatal("expected error for unknown menu item property, got nil")
	} else if err.Name != "org.freedesktop.DBus.Error.InvalidArgs" {
		t.Fatalf("unexpected menu GetProperty error name: %q", err.Name)
	}

	menuProps := &linuxMenuProps{}
	if _, err := menuProps.Get(menuInterface, "UnknownProp"); err == nil {
		t.Fatal("expected error for unknown menu property, got nil")
	} else if err.Name != "org.freedesktop.DBus.Error.InvalidArgs" {
		t.Fatalf("unexpected menuProps Get error name: %q", err.Name)
	}
}
