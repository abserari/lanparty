//go:build linux

package tunnel

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
	"golang.zx2c4.com/wireguard/tun"
)

// FDTUN wraps a pre-opened, raw-IP-packet TUN file descriptor (such as an Android
// VpnService.Builder.establish() detached FD) as a wireguard-go tun.Device without
// issuing TUNGETIFF/SIOCGIFMTU/NETLINK ioctls that Android SELinux may restrict.
type FDTUN struct {
	file   *os.File
	name   string
	mtu    int
	events chan tun.Event
	once   sync.Once
}

// NewFDTUN adopts ownership of fd (switching it to nonblocking I/O for Go's netpoller)
// and returns a ready tun.Device with EventUp queued.
func NewFDTUN(fd int, name string, mtu int) (tun.Device, error) {
	if fd < 0 {
		return nil, fmt.Errorf("invalid TUN file descriptor: %d", fd)
	}
	if name == "" {
		name = "tun0"
	}
	if mtu <= 0 {
		mtu = 1280
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("set TUN fd %d nonblocking: %w", fd, err)
	}
	events := make(chan tun.Event, 4)
	events <- tun.EventUp
	return &FDTUN{
		file:   os.NewFile(uintptr(fd), "/dev/tun"),
		name:   name,
		mtu:    mtu,
		events: events,
	}, nil
}

func (t *FDTUN) File() *os.File { return t.file }

func (t *FDTUN) Read(bufs [][]byte, sizes []int, offset int) (int, error) {
	if len(bufs) == 0 || len(sizes) == 0 {
		return 0, nil
	}
	if offset < 0 || offset >= len(bufs[0]) {
		return 0, errors.New("invalid read offset")
	}
	n, err := t.file.Read(bufs[0][offset:])
	if err != nil {
		if errors.Is(err, syscall.EBADFD) {
			return 0, os.ErrClosed
		}
		return 0, err
	}
	sizes[0] = n
	return 1, nil
}

func (t *FDTUN) Write(bufs [][]byte, offset int) (int, error) {
	written := 0
	for _, buf := range bufs {
		if offset < 0 || len(buf) <= offset {
			continue
		}
		if _, err := t.file.Write(buf[offset:]); err != nil {
			if errors.Is(err, syscall.EBADFD) {
				return written, os.ErrClosed
			}
			return written, err
		}
		written++
	}
	return written, nil
}

func (t *FDTUN) MTU() (int, error) { return t.mtu, nil }

func (t *FDTUN) Name() (string, error) { return t.name, nil }

func (t *FDTUN) Events() <-chan tun.Event { return t.events }

func (t *FDTUN) BatchSize() int { return 1 }

func (t *FDTUN) Close() error {
	var closeErr error
	t.once.Do(func() {
		if t.file != nil {
			closeErr = t.file.Close()
		}
		close(t.events)
	})
	return closeErr
}
