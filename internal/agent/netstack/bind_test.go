package netstack

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestClassifyDirectAddr(t *testing.T) {
	cases := []struct {
		addr string
		want PathKind
	}{
		{"192.168.1.5:51820", PathLAN},
		{"10.0.0.2:51820", PathLAN},
		{"127.0.0.1:51820", PathLAN},
		{"112.1.2.3:43210", PathIPv4Direct},
		{"[fe80::1]:51820", PathLAN},
		{"[240e:1234::1]:51820", PathIPv6Direct},
		{"[::1]:51820", PathIPv6Direct},
	}

	for _, tc := range cases {
		udpAddr, err := net.ResolveUDPAddr("udp", tc.addr)
		if err != nil {
			t.Fatalf("resolve %s: %v", tc.addr, err)
		}
		if got := ClassifyDirectAddr(udpAddr); got != tc.want {
			t.Fatalf("ClassifyDirectAddr(%s) = %v, want %v", tc.addr, got, tc.want)
		}
	}
}

func TestMagicBindDirectIPv6PunchAndFallback(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	muxA, err := ListenDualStack("127.0.0.1:0", "[::1]:0")
	if err != nil {
		t.Fatalf("listen muxA: %v", err)
	}
	defer muxA.Close()

	muxB, err := ListenDualStack("127.0.0.1:0", "[::1]:0")
	if err != nil {
		t.Fatalf("listen muxB: %v", err)
	}
	defer muxB.Close()

	bindA := NewMagicBind(muxA)
	bindB := NewMagicBind(muxB)
	bindA.SetLocalPeerID(101)
	bindB.SetLocalPeerID(202)
	bindA.EnsureDispatch()
	bindB.EnsureDispatch()

	relayAddr, _ := net.ResolveUDPAddr("udp4", "127.0.0.1:3478")
	_ = bindA.SetRelay(relayAddr, 1)
	_ = bindB.SetRelay(relayAddr, 2)

	// Prefer testing IPv6 4-over-6 direct punch if IPv6 loopback is available on this host.
	var candForA, candForB string
	var wantKind PathKind
	if muxA.V6LocalAddr() != nil && muxB.V6LocalAddr() != nil {
		candForA = muxB.V6LocalAddr().String()
		candForB = muxA.V6LocalAddr().String()
		wantKind = PathIPv6Direct
	} else {
		candForA = muxB.V4LocalAddr().String()
		candForB = muxA.V4LocalAddr().String()
		wantKind = PathLAN
	}

	upgraded := make(chan PathChangeEvent, 4)
	bindA.SetOnPathChange(func(evt PathChangeEvent) {
		upgraded <- evt
	})

	punchCtx, cancelPunch := context.WithCancel(ctx)
	defer cancelPunch()

	bindA.StartPunch(punchCtx, 202, []string{candForA}, 0)
	bindB.StartPunch(punchCtx, 101, []string{candForB}, 0)

	select {
	case evt := <-upgraded:
		if evt.NewKind != wantKind {
			t.Fatalf("expected upgrade to %v, got %v", wantKind, evt.NewKind)
		}
	case <-ctx.Done():
		t.Fatalf("timeout waiting for direct punch upgrade (%v)", wantKind)
	}

	if path := bindA.PeerPath(202); path == nil || path.Kind != wantKind {
		t.Fatalf("bindA PeerPath = %+v, want %v", path, wantKind)
	}

	// Simulate direct path loss (peer B stops responding on direct UDP) -> immediate fallback to VPS Relay.
	cancelPunch()
	_ = muxB.Close()
	// Allow muxA's read loop to drain any punch/pong datagram peer B already queued before Close.
	time.Sleep(25 * time.Millisecond)
	bindA.InvalidatePeerDirect(202)
	if path := bindA.PeerPath(202); path == nil || path.Kind != PathRelay {
		t.Fatalf("expected fallback to PathRelay after invalidation, got %+v", path)
	}
}

func TestSelectBestRelayAddr(t *testing.T) {
	v4 := &net.UDPAddr{IP: net.ParseIP("203.0.113.10"), Port: 3478}
	v6 := &net.UDPAddr{IP: net.ParseIP("2001:db8::10"), Port: 3478}

	if got := selectBestRelayAddr(v4, v6, 0, 20*time.Millisecond, false, true); got != v6 {
		t.Fatalf("v6-only reachable = %v, want %v", got, v6)
	}
	if got := selectBestRelayAddr(v4, v6, 20*time.Millisecond, 0, true, false); got != v4 {
		t.Fatalf("v4-only reachable = %v, want %v", got, v4)
	}
	// Both reachable with comparable RTT -> prefer IPv6.
	if got := selectBestRelayAddr(v4, v6, 25*time.Millisecond, 30*time.Millisecond, true, true); got != v6 {
		t.Fatalf("comparable RTT = %v, want IPv6 %v", got, v6)
	}
	// IPv4 faster by > 15ms -> pick IPv4.
	if got := selectBestRelayAddr(v4, v6, 15*time.Millisecond, 50*time.Millisecond, true, true); got != v4 {
		t.Fatalf("much faster IPv4 = %v, want IPv4 %v", got, v4)
	}
}

func TestMagicBindPathChangeReentrancyAndNoRelayGuard(t *testing.T) {
	mux, err := ListenDualStack("127.0.0.1:0", "")
	if err != nil {
		t.Fatalf("ListenDualStack: %v", err)
	}
	defer mux.Close()

	relaySock, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen relaySock: %v", err)
	}
	defer relaySock.Close()
	relayAddr := relaySock.LocalAddr().(*net.UDPAddr)

	bind := NewMagicBind(mux)
	bind.SetLocalPeerID(1)
	if err := bind.SetRelay(relayAddr, 999); err != nil {
		t.Fatalf("SetRelay: %v", err)
	}
	// Drain the initial relay keepalive frame emitted by SetRelay.
	_ = relaySock.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	drain := make([]byte, 256)
	_, _, _ = relaySock.ReadFromUDP(drain)

	// 1. Unregistered peer must NEVER silently fall back to VPS relay on Send.
	unregEP, err := bind.ParseEndpoint(FormatPeerEndpoint(777))
	if err != nil {
		t.Fatalf("ParseEndpoint: %v", err)
	}
	if err := bind.Send([][]byte{[]byte("wg-packet")}, unregEP); err == nil {
		t.Fatalf("expected Send to unregistered peer to fail, got nil")
	}

	// 2. noRelay peer with an expired direct path must invoke onPathChange asynchronously so
	//    re-entrant RemovePeer inside the callback does NOT deadlock MagicBind.Send, and must NOT relay.
	const peerID = uint64(42)
	bind.RegisterPeer(peerID, "pub-42", []string{"127.0.0.1:59999"})
	bind.SetPeerNoRelay(peerID, true)
	directAddr, _ := net.ResolveUDPAddr("udp4", "127.0.0.1:59999")
	bind.mu.Lock()
	p := bind.peers[peerID]
	p.state.UpdateCandidate(PathLAN, directAddr, 2*time.Millisecond, time.Now().Add(-DefaultPathStaleTimeout-time.Second))
	p.lastNotified.Store(uint32(PathLAN))
	bind.mu.Unlock()

	cbDone := make(chan PathChangeEvent, 1)
	bind.SetOnPathChange(func(evt PathChangeEvent) {
		// Re-entrantly mutate bind state (mimics shortcut.Manager.HandlePathChange -> RemovePeer).
		bind.RemovePeer(evt.PeerID)
		cbDone <- evt
	})

	ep, err := bind.ParseEndpoint(FormatPeerEndpoint(peerID))
	if err != nil {
		t.Fatalf("ParseEndpoint: %v", err)
	}
	sendDone := make(chan error, 1)
	go func() {
		sendDone <- bind.Send([][]byte{[]byte("wg-direct-only")}, ep)
	}()

	select {
	case err := <-sendDone:
		if err == nil {
			t.Fatalf("expected Send to expired noRelay peer to fail without relaying")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("DEADLOCK: MagicBind.Send blocked waiting on re-entrant onPathChange callback")
	}

	select {
	case evt := <-cbDone:
		if evt.PeerID != peerID || evt.NewKind != PathUnknown {
			t.Fatalf("unexpected path change event: %+v", evt)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for async onPathChange callback")
	}

	// Verify nothing was leaked to the relay socket.
	_ = relaySock.SetReadDeadline(time.Now().Add(60 * time.Millisecond))
	buf := make([]byte, 256)
	if n, _, err := relaySock.ReadFromUDP(buf); err == nil && n > 0 {
		t.Fatalf("noRelay/unregistered Send leaked %d bytes to VPS relay", n)
	}
}
