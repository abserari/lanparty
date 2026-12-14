//go:build linux

package main

import (
	"bytes"
	"fmt"
	"image/color"
	"image/png"
	"os"
	"sync"
	"sync/atomic"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
)

const (
	sniObjectPath  = dbus.ObjectPath("/StatusNotifierItem")
	sniInterface   = "org.kde.StatusNotifierItem"
	menuObjectPath = dbus.ObjectPath("/MenuBar")
	menuInterface  = "com.canonical.dbusmenu"
	dbusPropsIface = "org.freedesktop.DBus.Properties"
	sniWatcherName = "org.kde.StatusNotifierWatcher"
	sniWatcherPath = dbus.ObjectPath("/StatusNotifierWatcher")
)

const (
	linuxMenuIDRoot   int32 = 0
	linuxMenuIDStatus int32 = 1
	linuxMenuIDSep1   int32 = 2
	linuxMenuIDShow   int32 = 3
	linuxMenuIDCopy   int32 = 4
	linuxMenuIDSep2   int32 = 5
	linuxMenuIDMute   int32 = 6
	linuxMenuIDDeafen int32 = 7
	linuxMenuIDSep3   int32 = 8
	linuxMenuIDQuit   int32 = 9
)

type sniPixmap struct {
	Width  int32
	Height int32
	Pixels []byte
}

type sniToolTip struct {
	IconName    string
	IconPixmap  []sniPixmap
	Title       string
	Description string
}

type dbusMenuItem struct {
	ID         int32
	Properties map[string]dbus.Variant
	Children   []dbus.Variant
}

type dbusMenuGroupProp struct {
	ID         int32
	Properties map[string]dbus.Variant
}

type linuxTray struct {
	mu       sync.RWMutex
	conn     *dbus.Conn
	cb       trayCallbacks
	snap     trayMenuSnapshot
	pixmaps  []sniPixmap
	revision atomic.Uint32
}

func newPlatformTray() platformTray {
	return &linuxTray{}
}

func activatePlatformWindow() {}

func decodePNGToSNIPixmap(data []byte, target int) []sniPixmap {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	b := img.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil
	}
	if target <= 0 {
		target = 32
	}
	buf := make([]byte, target*target*4)
	for y := 0; y < target; y++ {
		y0 := b.Min.Y + (y*srcH)/target
		y1 := b.Min.Y + ((y+1)*srcH)/target
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < target; x++ {
			x0 := b.Min.X + (x*srcW)/target
			x1 := b.Min.X + ((x+1)*srcW)/target
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var sumA, sumR, sumG, sumB, count uint64
			for sy := y0; sy < y1 && sy < b.Max.Y; sy++ {
				for sx := x0; sx < x1 && sx < b.Max.X; sx++ {
					c := color.NRGBAModel.Convert(img.At(sx, sy)).(color.NRGBA)
					sumA += uint64(c.A)
					// Weight RGB by alpha so transparent border pixels don't darken edges.
					w := uint64(c.A)
					sumR += uint64(c.R) * w
					sumG += uint64(c.G) * w
					sumB += uint64(c.B) * w
					count++
				}
			}
			off := (y*target + x) * 4
			if count == 0 || sumA == 0 {
				continue
			}
			avgA := byte(sumA / count)
			buf[off+0] = avgA
			buf[off+1] = byte(sumR / sumA)
			buf[off+2] = byte(sumG / sumA)
			buf[off+3] = byte(sumB / sumA)
		}
	}
	return []sniPixmap{{
		Width:  int32(target),
		Height: int32(target),
		Pixels: buf,
	}}
}

func (t *linuxTray) Start(cb trayCallbacks, initial trayMenuSnapshot) bool {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return false
	}
	fail := func() bool {
		t.mu.Lock()
		if t.conn == conn {
			t.conn = nil
		}
		t.mu.Unlock()
		_ = conn.Close()
		return false
	}

	// Verify a StatusNotifierWatcher daemon is active before claiming tray availability.
	var hasWatcher bool
	if err := conn.BusObject().Call("org.freedesktop.DBus.NameHasOwner", 0, sniWatcherName).Store(&hasWatcher); err != nil || !hasWatcher {
		return fail()
	}

	t.mu.Lock()
	t.conn = conn
	t.cb = cb
	t.snap = initial
	t.pixmaps = decodePNGToSNIPixmap(trayIconPNG, 32)
	t.revision.Store(1)
	t.mu.Unlock()

	sni := &linuxSNIObject{tray: t}
	sniProps := &linuxSNIProps{tray: t}
	menu := &linuxMenuObject{tray: t}
	menuProps := &linuxMenuProps{}

	if err := conn.Export(sni, sniObjectPath, sniInterface); err != nil {
		return fail()
	}
	_ = conn.Export(sniProps, sniObjectPath, dbusPropsIface)
	_ = conn.Export(introspect.NewIntrospectable(&introspect.Node{
		Name: string(sniObjectPath),
		Interfaces: []introspect.Interface{
			introspect.IntrospectData,
			{Name: sniInterface, Methods: introspect.Methods(sni)},
			{Name: dbusPropsIface, Methods: introspect.Methods(sniProps)},
		},
	}), sniObjectPath, "org.freedesktop.DBus.Introspectable")

	if err := conn.Export(menu, menuObjectPath, menuInterface); err != nil {
		return fail()
	}
	_ = conn.Export(menuProps, menuObjectPath, dbusPropsIface)
	_ = conn.Export(introspect.NewIntrospectable(&introspect.Node{
		Name: string(menuObjectPath),
		Interfaces: []introspect.Interface{
			introspect.IntrospectData,
			{Name: menuInterface, Methods: introspect.Methods(menu)},
			{Name: dbusPropsIface, Methods: introspect.Methods(menuProps)},
		},
	}), menuObjectPath, "org.freedesktop.DBus.Introspectable")

	serviceName := fmt.Sprintf("org.kde.StatusNotifierItem-%d-1", os.Getpid())
	reply, err := conn.RequestName(serviceName, dbus.NameFlagDoNotQueue)
	if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		names := conn.Names()
		if len(names) == 0 {
			return fail()
		}
		serviceName = names[0]
	}

	watcher := conn.Object(sniWatcherName, sniWatcherPath)
	if err := watcher.Call(sniWatcherName+".RegisterStatusNotifierItem", 0, serviceName).Err; err != nil {
		return fail()
	}
	return true
}

func (t *linuxTray) Update(snap trayMenuSnapshot) {
	t.mu.Lock()
	t.snap = snap
	conn := t.conn
	t.mu.Unlock()
	if conn == nil {
		return
	}
	rev := t.revision.Add(1)
	_ = conn.Emit(sniObjectPath, sniInterface+".NewToolTip")
	_ = conn.Emit(menuObjectPath, menuInterface+".LayoutUpdated", rev, int32(0))
}

func (t *linuxTray) Stop() {
	t.mu.Lock()
	conn := t.conn
	t.conn = nil
	t.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

func (t *linuxTray) buildItemProps(id int32, snap trayMenuSnapshot) map[string]dbus.Variant {
	switch id {
	case linuxMenuIDRoot:
		return map[string]dbus.Variant{
			"children-display": dbus.MakeVariant("submenu"),
		}
	case linuxMenuIDStatus:
		return map[string]dbus.Variant{
			"type":    dbus.MakeVariant("standard"),
			"label":   dbus.MakeVariant(snap.StatusLabel),
			"enabled": dbus.MakeVariant(false),
			"visible": dbus.MakeVariant(true),
		}
	case linuxMenuIDSep1, linuxMenuIDSep2, linuxMenuIDSep3:
		return map[string]dbus.Variant{
			"type":    dbus.MakeVariant("separator"),
			"visible": dbus.MakeVariant(true),
		}
	case linuxMenuIDShow:
		return map[string]dbus.Variant{
			"type":    dbus.MakeVariant("standard"),
			"label":   dbus.MakeVariant(snap.ShowLabel),
			"enabled": dbus.MakeVariant(true),
			"visible": dbus.MakeVariant(true),
		}
	case linuxMenuIDCopy:
		return map[string]dbus.Variant{
			"type":    dbus.MakeVariant("standard"),
			"label":   dbus.MakeVariant(snap.CopyLabel),
			"enabled": dbus.MakeVariant(snap.CopyEnabled),
			"visible": dbus.MakeVariant(true),
		}
	case linuxMenuIDMute:
		return map[string]dbus.Variant{
			"type":    dbus.MakeVariant("standard"),
			"label":   dbus.MakeVariant(snap.MuteLabel),
			"enabled": dbus.MakeVariant(snap.MuteEnabled),
			"visible": dbus.MakeVariant(true),
		}
	case linuxMenuIDDeafen:
		return map[string]dbus.Variant{
			"type":    dbus.MakeVariant("standard"),
			"label":   dbus.MakeVariant(snap.DeafenLabel),
			"enabled": dbus.MakeVariant(snap.DeafenEnabled),
			"visible": dbus.MakeVariant(true),
		}
	case linuxMenuIDQuit:
		return map[string]dbus.Variant{
			"type":    dbus.MakeVariant("standard"),
			"label":   dbus.MakeVariant(snap.QuitLabel),
			"enabled": dbus.MakeVariant(true),
			"visible": dbus.MakeVariant(true),
		}
	default:
		return map[string]dbus.Variant{}
	}
}

type linuxSNIObject struct{ tray *linuxTray }

func (o *linuxSNIObject) Activate(x, y int32) *dbus.Error {
	o.tray.mu.RLock()
	onShow := o.tray.cb.OnShow
	o.tray.mu.RUnlock()
	if onShow != nil {
		go onShow()
	}
	return nil
}

func (o *linuxSNIObject) SecondaryActivate(x, y int32) *dbus.Error { return o.Activate(x, y) }
func (o *linuxSNIObject) ContextMenu(x, y int32) *dbus.Error       { return nil }
func (o *linuxSNIObject) Scroll(delta int32, orientation string) *dbus.Error {
	return nil
}

type linuxSNIProps struct{ tray *linuxTray }

func (p *linuxSNIProps) allLocked() map[string]dbus.Variant {
	return map[string]dbus.Variant{
		"Category":            dbus.MakeVariant("ApplicationStatus"),
		"Id":                  dbus.MakeVariant("lanparty-gui"),
		"Title":               dbus.MakeVariant("LANParty"),
		"Status":              dbus.MakeVariant("Active"),
		"WindowId":            dbus.MakeVariant(uint32(0)),
		"IconName":            dbus.MakeVariant(""),
		"IconThemePath":       dbus.MakeVariant(""),
		"IconPixmap":          dbus.MakeVariant(p.tray.pixmaps),
		"OverlayIconName":     dbus.MakeVariant(""),
		"OverlayIconPixmap":   dbus.MakeVariant([]sniPixmap{}),
		"AttentionIconName":   dbus.MakeVariant(""),
		"AttentionIconPixmap": dbus.MakeVariant([]sniPixmap{}),
		"AttentionMovieName":  dbus.MakeVariant(""),
		"ItemIsMenu":          dbus.MakeVariant(false),
		"Menu":                dbus.MakeVariant(menuObjectPath),
		"ToolTip": dbus.MakeVariant(sniToolTip{
			Title: p.tray.snap.Tooltip,
		}),
	}
}

func (p *linuxSNIProps) Get(iface, prop string) (dbus.Variant, *dbus.Error) {
	p.tray.mu.RLock()
	all := p.allLocked()
	p.tray.mu.RUnlock()
	if v, ok := all[prop]; ok {
		return v, nil
	}
	return dbus.Variant{}, &dbus.Error{
		Name: "org.freedesktop.DBus.Error.InvalidArgs",
		Body: []any{"unknown property: " + prop},
	}
}

func (p *linuxSNIProps) GetAll(iface string) (map[string]dbus.Variant, *dbus.Error) {
	p.tray.mu.RLock()
	all := p.allLocked()
	p.tray.mu.RUnlock()
	return all, nil
}

func (p *linuxSNIProps) Set(iface, prop string, val dbus.Variant) *dbus.Error { return nil }

type linuxMenuObject struct{ tray *linuxTray }

func (m *linuxMenuObject) GetLayout(parentID, recursionDepth int32, propertyNames []string) (uint32, dbusMenuItem, *dbus.Error) {
	m.tray.mu.RLock()
	snap := m.tray.snap
	m.tray.mu.RUnlock()

	rev := m.tray.revision.Load()
	if parentID != linuxMenuIDRoot {
		return rev, dbusMenuItem{
			ID:         parentID,
			Properties: m.tray.buildItemProps(parentID, snap),
			Children:   []dbus.Variant{},
		}, nil
	}

	ids := []int32{
		linuxMenuIDStatus,
		linuxMenuIDSep1,
		linuxMenuIDShow,
		linuxMenuIDCopy,
		linuxMenuIDSep2,
		linuxMenuIDMute,
		linuxMenuIDDeafen,
		linuxMenuIDSep3,
		linuxMenuIDQuit,
	}
	children := make([]dbus.Variant, 0, len(ids))
	for _, id := range ids {
		children = append(children, dbus.MakeVariant(dbusMenuItem{
			ID:         id,
			Properties: m.tray.buildItemProps(id, snap),
			Children:   []dbus.Variant{},
		}))
	}
	return rev, dbusMenuItem{
		ID:         linuxMenuIDRoot,
		Properties: m.tray.buildItemProps(linuxMenuIDRoot, snap),
		Children:   children,
	}, nil
}

func (m *linuxMenuObject) GetGroupProperties(ids []int32, propertyNames []string) ([]dbusMenuGroupProp, *dbus.Error) {
	m.tray.mu.RLock()
	snap := m.tray.snap
	m.tray.mu.RUnlock()
	out := make([]dbusMenuGroupProp, 0, len(ids))
	for _, id := range ids {
		out = append(out, dbusMenuGroupProp{
			ID:         id,
			Properties: m.tray.buildItemProps(id, snap),
		})
	}
	return out, nil
}

func (m *linuxMenuObject) GetProperty(id int32, name string) (dbus.Variant, *dbus.Error) {
	m.tray.mu.RLock()
	snap := m.tray.snap
	m.tray.mu.RUnlock()
	props := m.tray.buildItemProps(id, snap)
	if v, ok := props[name]; ok {
		return v, nil
	}
	return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.InvalidArgs", []any{fmt.Sprintf("unknown menu property %q", name)})
}

func (m *linuxMenuObject) Event(id int32, eventID string, data dbus.Variant, timestamp uint32) *dbus.Error {
	if eventID != "clicked" {
		return nil
	}
	m.tray.mu.RLock()
	cb := m.tray.cb
	m.tray.mu.RUnlock()
	switch id {
	case linuxMenuIDShow:
		if cb.OnShow != nil {
			go cb.OnShow()
		}
	case linuxMenuIDCopy:
		if cb.OnCopyInvite != nil {
			go cb.OnCopyInvite()
		}
	case linuxMenuIDMute:
		if cb.OnToggleMute != nil {
			go cb.OnToggleMute()
		}
	case linuxMenuIDDeafen:
		if cb.OnToggleDeaf != nil {
			go cb.OnToggleDeaf()
		}
	case linuxMenuIDQuit:
		if cb.OnQuit != nil {
			go cb.OnQuit()
		}
	}
	return nil
}

func (m *linuxMenuObject) AboutToShow(id int32) (bool, *dbus.Error) { return false, nil }

type linuxMenuProps struct{}

func (p *linuxMenuProps) Get(iface, prop string) (dbus.Variant, *dbus.Error) {
	all, _ := p.GetAll(iface)
	if v, ok := all[prop]; ok {
		return v, nil
	}
	return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.InvalidArgs", []any{fmt.Sprintf("unknown property %q", prop)})
}

func (p *linuxMenuProps) GetAll(iface string) (map[string]dbus.Variant, *dbus.Error) {
	return map[string]dbus.Variant{
		"Version":       dbus.MakeVariant(uint32(3)),
		"TextDirection": dbus.MakeVariant("ltr"),
		"Status":        dbus.MakeVariant("normal"),
		"IconThemePath": dbus.MakeVariant([]string{}),
	}, nil
}

func (p *linuxMenuProps) Set(iface, prop string, val dbus.Variant) *dbus.Error { return nil }
