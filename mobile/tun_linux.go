//go:build linux

package mobile

import (
	"github.com/ljyloi/lanparty/internal/agent/tunnel"
	"golang.zx2c4.com/wireguard/tun"
)

func newMobileFDTUN(fd int, name string, mtu int) (tun.Device, error) {
	return tunnel.NewFDTUN(fd, name, mtu)
}
