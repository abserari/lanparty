package shortcut

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/ljyloi/lanparty/internal/agent/netstack"
	"github.com/ljyloi/lanparty/internal/agent/tunnel"
	"github.com/ljyloi/lanparty/pkg/protocol"
)

type mockBind struct {
	mu           sync.Mutex
	registered   map[uint64][]string
	noRelay      map[uint64]bool
	noRelayCalls map[uint64][]bool
	removed      map[uint64]int
	paths        map[uint64]*netstack.Candidate
	punchPlans   []netstack.PunchPlan
	events       []string
}

func newMockBind() *mockBind {
	return &mockBind{
		registered:   make(map[uint64][]string),
		noRelay:      make(map[uint64]bool),
		noRelayCalls: make(map[uint64][]bool),
		removed:      make(map[uint64]int),
		paths:        make(map[uint64]*netstack.Candidate),
	}
}

func (b *mockBind) RegisterPeer(peerID uint64, wgPubKey string, candidates []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.registered[peerID] = append([]string(nil), candidates...)
	b.events = append(b.events, "register")
}

func (b *mockBind) SetPeerNoRelay(peerID uint64, noRelay bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.noRelay[peerID] = noRelay
	b.noRelayCalls[peerID] = append(b.noRelayCalls[peerID], noRelay)
	b.events = append(b.events, "no_relay")
}

func (b *mockBind) RemovePeer(peerID uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.registered, peerID)
	delete(b.paths, peerID)
	b.removed[peerID]++
	b.events = append(b.events, "remove_bind")
}

func (b *mockBind) PeerPath(peerID uint64) *netstack.Candidate {
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.paths[peerID]
	if c == nil {
		return nil
	}
	cp := *c
	return &cp
}

func (b *mockBind) setPath(peerID uint64, kind netstack.PathKind, addr string, rtt time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if kind == netstack.PathUnknown {
		delete(b.paths, peerID)
		return
	}
	ua, _ := net.ResolveUDPAddr("udp", addr)
	b.paths[peerID] = &netstack.Candidate{
		Kind:     kind,
		Addr:     ua,
		RTT:      rtt,
		LastSeen: time.Now(),
	}
}

func (b *mockBind) StartPunch(_ context.Context, peerID uint64, candidates []string, startAtMs int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.punchPlans = append(b.punchPlans, netstack.PunchPlan{
		PeerID:     peerID,
		Candidates: candidates,
		StartAtMs:  startAtMs,
	})
}

func (b *mockBind) StartPunchWithPlan(_ context.Context, plan netstack.PunchPlan) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.punchPlans = append(b.punchPlans, plan)
}

type mockEngine struct {
	mu      sync.Mutex
	added   []tunnel.PeerConfig
	removed []string
	active  map[string]tunnel.PeerConfig
}

func newMockEngine() *mockEngine {
	return &mockEngine{
		active: make(map[string]tunnel.PeerConfig),
	}
}

func (e *mockEngine) AddOrUpdatePeer(peer tunnel.PeerConfig) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.added = append(e.added, peer)
	e.active[peer.PublicKeyBase64] = peer
	return nil
}

func (e *mockEngine) RemovePeer(publicKeyBase64 string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.removed = append(e.removed, publicKeyBase64)
	delete(e.active, publicKeyBase64)
	return nil
}

func (e *mockEngine) activeCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.active)
}

func (e *mockEngine) addedCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.added)
}

type sentMsg struct {
	msgType protocol.MessageType
	payload any
}

func TestShortcutDirectSuccessAndIdleUnmount(t *testing.T) {
	bind := newMockBind()
	engine := newMockEngine()

	var (
		sentMu sync.Mutex
		sent   []sentMsg
	)
	var mgr *Manager
	mgr = NewManager(Config{
		Bind:         bind,
		Engine:       engine,
		ProbeTimeout: 500 * time.Millisecond,
		IdleTTL:      120 * time.Millisecond,
		PollInterval: 10 * time.Millisecond,
		ReapInterval: 15 * time.Millisecond,
		Send: func(msgType protocol.MessageType, payload any) error {
			sentMu.Lock()
			sent = append(sent, sentMsg{msgType: msgType, payload: payload})
			sentMu.Unlock()

			// Simulate signaling server immediately syncing peer + starting punch + direct success.
			if msgType == protocol.MsgShortcutRequest {
				req := payload.(protocol.ShortcutRequest)
				go func() {
					mgr.HandleShortcutSync(protocol.ShortcutSyncEvent{
						RoomCode: "ROOM1",
						Peer: protocol.PeerInfo{
							PeerID:     req.TargetPeerID,
							PlayerName: "GuestB",
							Role:       protocol.RoleGuest,
							VirtualIP:  "10.10.0.3",
							WGPubKey:   "pub-guest-b",
							Candidates: []string{"192.168.1.50:51820"},
						},
					})
					if !mgr.HandlePunchStart(protocol.PunchStartEvent{
						RoomCode:   "ROOM1",
						TargetID:   req.TargetPeerID,
						Candidates: []string{"192.168.1.50:51820"},
					}) {
						t.Errorf("expected HandlePunchStart to recognize shortcut peer %d", req.TargetPeerID)
					}

					// Before direct path is confirmed, /32 WG peer must NOT be mounted yet.
					if engine.addedCount() != 0 {
						t.Errorf("WG peer mounted prematurely before direct path confirmation")
					}

					time.Sleep(25 * time.Millisecond)
					bind.setPath(req.TargetPeerID, netstack.PathLAN, "192.168.1.50:51820", 2*time.Millisecond)
					mgr.HandlePathChange(netstack.PathChangeEvent{
						PeerID:  req.TargetPeerID,
						OldKind: netstack.PathUnknown,
						NewKind: netstack.PathLAN,
						Addr:    "192.168.1.50:51820",
						RTT:     2 * time.Millisecond,
					})
				}()
			}
			return nil
		},
	})
	defer mgr.Close()

	ok, kind := mgr.EnsureDirect(context.Background(), 42, "file_transfer")
	if !ok || kind != netstack.PathLAN {
		t.Fatalf("EnsureDirect = (%v, %v), want (true, PathLAN)", ok, kind)
	}

	// Verify strict no-relay was enforced on Bind.
	bind.mu.Lock()
	noRelay := bind.noRelay[42]
	bind.mu.Unlock()
	if !noRelay {
		t.Fatalf("expected SetPeerNoRelay(42, true) to be enforced")
	}

	// Verify /32 WG peer config mounted properly.
	engine.mu.Lock()
	if len(engine.added) != 1 {
		engine.mu.Unlock()
		t.Fatalf("expected 1 WG AddOrUpdatePeer call, got %d", len(engine.added))
	}
	pc := engine.added[0]
	engine.mu.Unlock()

	if pc.PeerID != 42 || pc.PublicKeyBase64 != "pub-guest-b" || pc.VirtualIP != "10.10.0.3" {
		t.Fatalf("unexpected PeerConfig: %+v", pc)
	}
	if len(pc.AllowedIPs) != 1 || pc.AllowedIPs[0] != "10.10.0.3/32" {
		t.Fatalf("AllowedIPs = %v, want [10.10.0.3/32]", pc.AllowedIPs)
	}
	if pc.PersistentKeepalive != 0 {
		t.Fatalf("PersistentKeepalive = %d, want 0", pc.PersistentKeepalive)
	}
	if pc.Endpoint != netstack.FormatPeerEndpoint(42) {
		t.Fatalf("Endpoint = %q, want %q", pc.Endpoint, netstack.FormatPeerEndpoint(42))
	}

	// Verify ActiveShortcuts snapshot.
	active := mgr.ActiveShortcuts()
	if len(active) != 1 || active[0].PeerID != 42 || active[0].State != StateDirectActive {
		t.Fatalf("unexpected ActiveShortcuts: %+v", active)
	}

	// Subsequent EnsureDirect should reuse the active shortcut without re-mounting.
	ok2, kind2 := mgr.EnsureDirect(context.Background(), 42, "file_transfer")
	if !ok2 || kind2 != netstack.PathLAN {
		t.Fatalf("second EnsureDirect = (%v, %v), want (true, PathLAN)", ok2, kind2)
	}
	if engine.addedCount() != 1 {
		t.Fatalf("expected no duplicate AddOrUpdatePeer call, got %d", engine.addedCount())
	}

	// Touch keeps it alive past half TTL, then letting it go idle triggers automatic unmount.
	time.Sleep(60 * time.Millisecond)
	mgr.Touch(42)
	if engine.activeCount() != 1 {
		t.Fatalf("expected shortcut to stay active while touched")
	}

	// Wait for idle reaper to unmount /32.
	deadline := time.Now().Add(600 * time.Millisecond)
	for time.Now().Before(deadline) {
		if engine.activeCount() == 0 && len(mgr.ActiveShortcuts()) == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if engine.activeCount() != 0 {
		t.Fatalf("expected idle shortcut to be unmounted from WG engine")
	}

	bind.mu.Lock()
	removedCount := bind.removed[42]
	bind.mu.Unlock()
	if removedCount == 0 {
		t.Fatalf("expected Bind.RemovePeer(42) on idle unmount")
	}

	sentMu.Lock()
	foundTeardown := false
	for _, m := range sent {
		if m.msgType == protocol.MsgShortcutTeardown {
			td := m.payload.(protocol.ShortcutTeardown)
			if td.TargetPeerID == 42 {
				foundTeardown = true
			}
		}
	}
	sentMu.Unlock()
	if !foundTeardown {
		t.Fatalf("expected MsgShortcutTeardown to be sent upon idle unmount")
	}
}

func TestShortcutProbeFailureNeverMountsOrRelays(t *testing.T) {
	bind := newMockBind()
	engine := newMockEngine()

	var mgr *Manager
	mgr = NewManager(Config{
		Bind:         bind,
		Engine:       engine,
		ProbeTimeout: 100 * time.Millisecond,
		IdleTTL:      time.Second,
		PollInterval: 10 * time.Millisecond,
		Send: func(msgType protocol.MessageType, payload any) error {
			if msgType == protocol.MsgShortcutRequest {
				req := payload.(protocol.ShortcutRequest)
				go func() {
					mgr.HandleShortcutSync(protocol.ShortcutSyncEvent{
						RoomCode: "ROOM1",
						Peer: protocol.PeerInfo{
							PeerID:     req.TargetPeerID,
							Role:       protocol.RoleGuest,
							VirtualIP:  "10.10.0.4",
							WGPubKey:   "pub-guest-c",
							Candidates: []string{"203.0.113.5:40000"},
						},
					})
					// Even if Bind somehow reports PathRelay, shortcut MUST reject it!
					bind.setPath(req.TargetPeerID, netstack.PathRelay, "198.51.100.1:3478", 40*time.Millisecond)
					mgr.HandlePathChange(netstack.PathChangeEvent{
						PeerID:  req.TargetPeerID,
						OldKind: netstack.PathUnknown,
						NewKind: netstack.PathRelay,
					})
				}()
			}
			return nil
		},
	})
	defer mgr.Close()

	ok, kind := mgr.EnsureDirect(context.Background(), 77, "file_transfer")
	if ok || kind != netstack.PathUnknown {
		t.Fatalf("EnsureDirect = (%v, %v), want (false, PathUnknown)", ok, kind)
	}

	if engine.addedCount() != 0 {
		t.Fatalf("CRITICAL: WG /32 peer must NEVER be mounted when direct probe fails; got %d adds", engine.addedCount())
	}

	bind.mu.Lock()
	noRelay := bind.noRelay[77]
	removed := bind.removed[77]
	bind.mu.Unlock()

	if !noRelay {
		t.Fatalf("expected SetPeerNoRelay(77, true) to be enforced during probe")
	}
	if removed == 0 {
		t.Fatalf("expected Bind.RemovePeer(77) cleanup after failed probe")
	}
	if len(mgr.ActiveShortcuts()) != 0 {
		t.Fatalf("expected 0 active shortcuts after failed probe")
	}
}

func TestShortcutMidTransferPathDropImmediatelyUnmounts(t *testing.T) {
	bind := newMockBind()
	engine := newMockEngine()

	var mgr *Manager
	mgr = NewManager(Config{
		Bind:         bind,
		Engine:       engine,
		ProbeTimeout: 500 * time.Millisecond,
		IdleTTL:      time.Minute,
		PollInterval: 10 * time.Millisecond,
		Send: func(msgType protocol.MessageType, payload any) error {
			if msgType == protocol.MsgShortcutRequest {
				req := payload.(protocol.ShortcutRequest)
				go func() {
					mgr.HandleShortcutSync(protocol.ShortcutSyncEvent{
						RoomCode: "ROOM1",
						Peer: protocol.PeerInfo{
							PeerID:     req.TargetPeerID,
							Role:       protocol.RoleGuest,
							VirtualIP:  "10.10.0.5",
							WGPubKey:   "pub-guest-d",
							Candidates: []string{"198.51.100.9:50000"},
						},
					})
					bind.setPath(req.TargetPeerID, netstack.PathIPv4Direct, "198.51.100.9:50000", 18*time.Millisecond)
					mgr.HandlePathChange(netstack.PathChangeEvent{
						PeerID:  req.TargetPeerID,
						OldKind: netstack.PathUnknown,
						NewKind: netstack.PathIPv4Direct,
						Addr:    "198.51.100.9:50000",
						RTT:     18 * time.Millisecond,
					})
				}()
			}
			return nil
		},
	})
	defer mgr.Close()

	ok, kind := mgr.EnsureDirect(context.Background(), 99, "file_transfer")
	if !ok || kind != netstack.PathIPv4Direct {
		t.Fatalf("EnsureDirect = (%v, %v), want (true, PathIPv4Direct)", ok, kind)
	}
	if engine.activeCount() != 1 {
		t.Fatalf("expected 1 active WG peer before drop")
	}

	// Simulate mid-transfer direct path going stale / dropping to non-direct.
	bind.setPath(99, netstack.PathUnknown, "", 0)
	mgr.HandlePathChange(netstack.PathChangeEvent{
		PeerID:  99,
		OldKind: netstack.PathIPv4Direct,
		NewKind: netstack.PathUnknown,
	})

	if engine.activeCount() != 0 {
		t.Fatalf("expected /32 WG peer to be immediately unmounted upon path drop")
	}
	if okActive, _ := mgr.IsDirectActive(99); okActive {
		t.Fatalf("expected IsDirectActive(99) == false after path drop")
	}

	bind.mu.Lock()
	removed := bind.removed[99]
	bind.mu.Unlock()
	if removed == 0 {
		t.Fatalf("expected Bind.RemovePeer(99) immediately upon path drop")
	}
}

func TestShortcutResponderLifecycleAndTeardown(t *testing.T) {
	bind := newMockBind()
	engine := newMockEngine()

	mgr := NewManager(Config{
		Bind:         bind,
		Engine:       engine,
		ProbeTimeout: 300 * time.Millisecond,
		IdleTTL:      time.Minute,
		PollInterval: 10 * time.Millisecond,
	})
	defer mgr.Close()

	// Responder receives ShortcutSync without calling EnsureDirect.
	mgr.HandleShortcutSync(protocol.ShortcutSyncEvent{
		RoomCode: "ROOM1",
		Peer: protocol.PeerInfo{
			PeerID:     11,
			PlayerName: "GuestA",
			Role:       protocol.RoleGuest,
			VirtualIP:  "10.10.0.2",
			WGPubKey:   "pub-guest-a",
			Candidates: []string{"[2001:db8::1]:51820"},
		},
	})

	if engine.addedCount() != 0 {
		t.Fatalf("responder must not mount /32 before direct confirmation")
	}

	bind.setPath(11, netstack.PathIPv6Direct, "[2001:db8::1]:51820", 12*time.Millisecond)
	mgr.HandlePathChange(netstack.PathChangeEvent{
		PeerID:  11,
		OldKind: netstack.PathUnknown,
		NewKind: netstack.PathIPv6Direct,
		Addr:    "[2001:db8::1]:51820",
		RTT:     12 * time.Millisecond,
	})

	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		if engine.activeCount() == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if engine.activeCount() != 1 {
		t.Fatalf("expected responder to mount /32 once direct confirmed")
	}

	// Remote teardown unmounts cleanly.
	mgr.HandleTeardown(protocol.ShortcutTeardown{FromPeerID: 11})
	if engine.activeCount() != 0 {
		t.Fatalf("expected HandleTeardown to unmount /32")
	}
}

func TestShortcutCloseSendsTeardownBeforeUnmount(t *testing.T) {
	bind := newMockBind()
	engine := newMockEngine()

	var (
		orderMu sync.Mutex
		order   []string
		tdPeers []uint64
	)

	// Wrap bind & engine events by checking call ordering via Send callback.
	mgr := NewManager(Config{
		Bind:         bind,
		Engine:       engine,
		ProbeTimeout: 300 * time.Millisecond,
		IdleTTL:      time.Minute,
		PollInterval: 10 * time.Millisecond,
		Send: func(msgType protocol.MessageType, payload any) error {
			if msgType == protocol.MsgShortcutTeardown {
				td := payload.(protocol.ShortcutTeardown)
				orderMu.Lock()
				tdPeers = append(tdPeers, td.TargetPeerID)
				// At the moment teardown is sent, WG peer for this target must still be mounted!
				if engine.activeCount() == 0 {
					order = append(order, "teardown_after_unmount")
				} else {
					order = append(order, "teardown_before_unmount")
				}
				orderMu.Unlock()
			}
			return nil
		},
	})

	// Establish two active direct shortcuts (peers 10 and 20) and one probing shortcut (peer 30).
	for _, tc := range []struct {
		id  uint64
		ip  string
		pub string
	}{
		{10, "10.10.0.10", "pub-10"},
		{20, "10.10.0.20", "pub-20"},
	} {
		mgr.HandleShortcutSync(protocol.ShortcutSyncEvent{
			RoomCode: "ROOM1",
			Peer: protocol.PeerInfo{
				PeerID:     tc.id,
				Role:       protocol.RoleGuest,
				VirtualIP:  tc.ip,
				WGPubKey:   tc.pub,
				Candidates: []string{"192.168.1.10:51820"},
			},
		})
		bind.setPath(tc.id, netstack.PathLAN, "192.168.1.10:51820", time.Millisecond)
		mgr.HandlePathChange(netstack.PathChangeEvent{
			PeerID:  tc.id,
			OldKind: netstack.PathUnknown,
			NewKind: netstack.PathLAN,
			RTT:     time.Millisecond,
		})
	}
	// Peer 30 remains probing (no direct path).
	mgr.HandleShortcutSync(protocol.ShortcutSyncEvent{
		RoomCode: "ROOM1",
		Peer: protocol.PeerInfo{
			PeerID:     30,
			Role:       protocol.RoleGuest,
			VirtualIP:  "10.10.0.30",
			WGPubKey:   "pub-30",
			Candidates: []string{"203.0.113.30:51820"},
		},
	})

	deadline := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(deadline) {
		if len(mgr.ActiveShortcuts()) == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(mgr.ActiveShortcuts()) != 2 {
		t.Fatalf("expected 2 active shortcuts before Close, got %d", len(mgr.ActiveShortcuts()))
	}

	if err := mgr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if engine.activeCount() != 0 {
		t.Fatalf("expected 0 active WG peers after Close, got %d", engine.activeCount())
	}

	orderMu.Lock()
	gotPeers := append([]uint64(nil), tdPeers...)
	gotOrder := append([]string(nil), order...)
	orderMu.Unlock()

	if len(gotPeers) != 2 || gotPeers[0] != 10 || gotPeers[1] != 20 {
		t.Fatalf("expected teardown for active peers [10 20] only, got %v", gotPeers)
	}
	for _, ev := range gotOrder {
		if ev != "teardown_before_unmount" {
			t.Fatalf("expected MsgShortcutTeardown before WG unmount, got %v", gotOrder)
		}
	}

	bind.mu.Lock()
	rem10, rem20, rem30 := bind.removed[10], bind.removed[20], bind.removed[30]
	bind.mu.Unlock()
	if rem10 == 0 || rem20 == 0 || rem30 == 0 {
		t.Fatalf("expected Bind.RemovePeer for all tracked peers (10=%d, 20=%d, 30=%d)", rem10, rem20, rem30)
	}
}

func TestShortcutPruneMissingPeers(t *testing.T) {
	bind := newMockBind()
	engine := newMockEngine()

	var (
		cbMu      sync.Mutex
		inactive  []uint64
		teardowns int
	)

	mgr := NewManager(Config{
		Bind:         bind,
		Engine:       engine,
		ProbeTimeout: 500 * time.Millisecond,
		IdleTTL:      time.Minute,
		PollInterval: 10 * time.Millisecond,
		Send: func(msgType protocol.MessageType, _ any) error {
			if msgType == protocol.MsgShortcutTeardown {
				cbMu.Lock()
				teardowns++
				cbMu.Unlock()
			}
			return nil
		},
		OnChange: func(info ShortcutInfo, active bool) {
			if !active {
				cbMu.Lock()
				inactive = append(inactive, info.PeerID)
				cbMu.Unlock()
			}
		},
	})
	defer mgr.Close()

	// Mount active shortcuts for peers 101 and 102.
	for _, tc := range []struct {
		id  uint64
		ip  string
		pub string
	}{
		{101, "10.10.0.11", "pub-101"},
		{102, "10.10.0.12", "pub-102"},
	} {
		mgr.HandleShortcutSync(protocol.ShortcutSyncEvent{
			RoomCode: "ROOM1",
			Peer: protocol.PeerInfo{
				PeerID:     tc.id,
				Role:       protocol.RoleGuest,
				VirtualIP:  tc.ip,
				WGPubKey:   tc.pub,
				Candidates: []string{"192.168.1.20:51820"},
			},
		})
		bind.setPath(tc.id, netstack.PathLAN, "192.168.1.20:51820", time.Millisecond)
		mgr.HandlePathChange(netstack.PathChangeEvent{
			PeerID:  tc.id,
			OldKind: netstack.PathUnknown,
			NewKind: netstack.PathLAN,
			RTT:     time.Millisecond,
		})
	}

	// Also add a probing peer 103 that leaves before completing probe.
	mgr.HandleShortcutSync(protocol.ShortcutSyncEvent{
		RoomCode: "ROOM1",
		Peer: protocol.PeerInfo{
			PeerID:     103,
			Role:       protocol.RoleGuest,
			VirtualIP:  "10.10.0.13",
			WGPubKey:   "pub-103",
			Candidates: []string{"198.51.100.13:51820"},
		},
	})

	deadline := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(deadline) {
		if len(mgr.ActiveShortcuts()) == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(mgr.ActiveShortcuts()) != 2 {
		t.Fatalf("expected 2 active shortcuts, got %d", len(mgr.ActiveShortcuts()))
	}

	// Peer 102 and 103 leave the room roster; only peer 101 remains online.
	mgr.PruneMissingPeers(map[uint64]bool{101: true})

	active := mgr.ActiveShortcuts()
	if len(active) != 1 || active[0].PeerID != 101 {
		t.Fatalf("expected only peer 101 to remain active after prune, got %+v", active)
	}
	if engine.activeCount() != 1 {
		t.Fatalf("expected 1 WG peer remaining, got %d", engine.activeCount())
	}

	bind.mu.Lock()
	rem101, rem102, rem103 := bind.removed[101], bind.removed[102], bind.removed[103]
	bind.mu.Unlock()
	if rem101 != 0 || rem102 == 0 || rem103 == 0 {
		t.Fatalf("unexpected bind removals: 101=%d, 102=%d, 103=%d", rem101, rem102, rem103)
	}

	cbMu.Lock()
	gotInactive := append([]uint64(nil), inactive...)
	gotTeardowns := teardowns
	cbMu.Unlock()
	if len(gotInactive) != 1 || gotInactive[0] != 102 {
		t.Fatalf("expected OnChange(inactive) for peer 102, got %v", gotInactive)
	}
	if gotTeardowns != 0 {
		t.Fatalf("expected no teardown signaling for already-offline peers, got %d", gotTeardowns)
	}
}
