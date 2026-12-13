//go:build !linux

package mobile

import (
	"errors"

	"golang.zx2c4.com/wireguard/tun"
)

func newMobileFDTUN(_ int, _ string, _ int) (tun.Device, error) {
	return nil, errors.New("FD-backed TUN is only supported on Linux/Android")
}
