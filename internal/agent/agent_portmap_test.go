package agent

import (
	"net"
	"testing"
	"time"

	"github.com/ljyloi/lanparty/internal/agent/netstack"
	"github.com/ljyloi/lanparty/pkg/protocol"
)

func TestPortMappingRenewInterval(t *testing.T) {
	cases := []struct {
		lease uint32
		want  time.Duration
	}{
		{0, 0},
		{10, 15 * time.Second},
		{120, 60 * time.Second},
		{300, 150 * time.Second},
		{3600, 25 * time.Minute},
		{86400, 25 * time.Minute},
	}
	for _, tc := range cases {
		if got := portMappingRenewInterval(tc.lease); got != tc.want {
			t.Errorf("portMappingRenewInterval(%d) = %s, want %s", tc.lease, got, tc.want)
		}
	}
}

func TestApplyVerifiedPortMappingCGNATAndDoubleNATGuard(t *testing.T) {
	t.Run("public WAN matching Echo upgrades to NATPublic", func(t *testing.T) {
		eps := protocol.Endpoints{
			V4:         "203.0.113.10:50001",
			NATType:    protocol.NATSymmetricSeq,
			PortStride: 1,
		}
		m := &netstack.PortMapping{
			Protocol:     "UPnP-IGD",
			InternalPort: 45000,
			ExternalIP:   net.IPv4(203, 0, 113, 10),
			ExternalPort: 45000,
		}
		if !applyVerifiedPortMapping(m, &eps) {
			t.Fatal("expected matching public WAN mapping to succeed")
		}
		if eps.V4 != "203.0.113.10:45000" || eps.NATType != protocol.NATPublic || eps.PortStride != 0 {
			t.Fatalf("unexpected upgraded endpoints: %+v", eps)
		}
	})

	t.Run("rejects CGNAT router WAN IP", func(t *testing.T) {
		eps := protocol.Endpoints{V4: "203.0.113.10:50001", NATType: protocol.NATCone}
		m := &netstack.PortMapping{
			Protocol:     "UPnP-IGD",
			ExternalIP:   net.IPv4(100, 64, 12, 34),
			ExternalPort: 45000,
		}
		if applyVerifiedPortMapping(m, &eps) {
			t.Fatal("expected CGNAT WAN IP mapping to be rejected")
		}
		if eps.V4 != "203.0.113.10:50001" || eps.NATType != protocol.NATCone {
			t.Fatalf("endpoints should remain untouched: %+v", eps)
		}
	})

	t.Run("rejects double NAT when router WAN differs from Echo IP", func(t *testing.T) {
		eps := protocol.Endpoints{V4: "198.51.100.9:50001", NATType: protocol.NATCone}
		m := &netstack.PortMapping{
			Protocol:     "NAT-PMP",
			ExternalIP:   net.IPv4(203, 0, 113, 10),
			ExternalPort: 45000,
		}
		if applyVerifiedPortMapping(m, &eps) {
			t.Fatal("expected double-NAT mismatched WAN IP to be rejected")
		}
	})

	t.Run("accepts public WAN when Echo V4 was empty (IPv6-only relay)", func(t *testing.T) {
		eps := protocol.Endpoints{V6: "[240e:3b0::1]:45000"}
		m := &netstack.PortMapping{
			Protocol:     "UPnP-IGD",
			ExternalIP:   net.IPv4(203, 0, 113, 10),
			ExternalPort: 45000,
		}
		if !applyVerifiedPortMapping(m, &eps) {
			t.Fatal("expected public WAN mapping to succeed when Echo V4 is empty")
		}
		if eps.V4 != "203.0.113.10:45000" || eps.NATType != protocol.NATPublic {
			t.Fatalf("unexpected endpoints: %+v", eps)
		}
	})
}
