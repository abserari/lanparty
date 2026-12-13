//go:build linux

package tunnel

import (
	"bytes"
	"testing"

	"golang.org/x/sys/unix"
	"golang.zx2c4.com/wireguard/tun"
)

func TestFDTUNReadWriteAndClose(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET, 0)
	if err != nil {
		t.Fatalf("Socketpair failed: %v", err)
	}
	defer unix.Close(fds[1])

	dev, err := NewFDTUN(fds[0], "android-tun0", 1280)
	if err != nil {
		unix.Close(fds[0])
		t.Fatalf("NewFDTUN failed: %v", err)
	}
	defer dev.Close()

	if name, err := dev.Name(); err != nil || name != "android-tun0" {
		t.Fatalf("Name() = (%q, %v), want (android-tun0, nil)", name, err)
	}
	if mtu, err := dev.MTU(); err != nil || mtu != 1280 {
		t.Fatalf("MTU() = (%d, %v), want (1280, nil)", mtu, err)
	}
	if dev.BatchSize() != 1 {
		t.Fatalf("BatchSize() = %d, want 1", dev.BatchSize())
	}

	ev := <-dev.Events()
	if ev != tun.EventUp {
		t.Fatalf("initial event = %v, want EventUp", ev)
	}

	// Simulate OS -> WireGuard read path.
	wantIn := []byte{0x45, 0x00, 0x00, 0x1c, 0xde, 0xad, 0xbe, 0xef}
	if _, err := unix.Write(fds[1], wantIn); err != nil {
		t.Fatalf("peer write failed: %v", err)
	}
	const offset = 16
	bufs := [][]byte{make([]byte, offset+64)}
	sizes := make([]int, 1)
	nPkts, err := dev.Read(bufs, sizes, offset)
	if err != nil || nPkts != 1 {
		t.Fatalf("Read() = (%d, %v), want (1, nil)", nPkts, err)
	}
	if got := bufs[0][offset : offset+sizes[0]]; !bytes.Equal(got, wantIn) {
		t.Fatalf("Read packet = %x, want %x", got, wantIn)
	}

	// Simulate WireGuard -> OS write path.
	wantOut := []byte{0x45, 0x00, 0x00, 0x20, 0xca, 0xfe, 0xba, 0xbe}
	outBuf := make([]byte, offset+len(wantOut))
	copy(outBuf[offset:], wantOut)
	written, err := dev.Write([][]byte{outBuf}, offset)
	if err != nil || written != 1 {
		t.Fatalf("Write() = (%d, %v), want (1, nil)", written, err)
	}
	peerBuf := make([]byte, 64)
	n, err := unix.Read(fds[1], peerBuf)
	if err != nil {
		t.Fatalf("peer read failed: %v", err)
	}
	if !bytes.Equal(peerBuf[:n], wantOut) {
		t.Fatalf("Write packet = %x, want %x", peerBuf[:n], wantOut)
	}

	// Close must be idempotent and close Events().
	if err := dev.Close(); err != nil {
		t.Fatalf("first Close failed: %v", err)
	}
	if err := dev.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}
	if _, ok := <-dev.Events(); ok {
		t.Fatal("expected Events channel to be closed after Close()")
	}
}
