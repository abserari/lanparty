package tunnel

import (
	"encoding/binary"
	"testing"
)

func buildTestIPv4Packet(proto byte, srcPort, dstPort uint16, marker byte) []byte {
	pkt := make([]byte, 32)
	pkt[0] = 0x45
	binary.BigEndian.PutUint16(pkt[2:4], uint16(len(pkt)))
	pkt[8] = 64
	pkt[9] = proto
	copy(pkt[12:16], []byte{10, 10, 0, 2})
	copy(pkt[16:20], []byte{10, 10, 0, 1})
	binary.BigEndian.PutUint16(pkt[20:22], srcPort)
	binary.BigEndian.PutUint16(pkt[22:24], dstPort)
	pkt[28] = marker
	return pkt
}

func TestInterceptTUNStrictVoiceQoSPriority(t *testing.T) {
	mem := NewMemoryTUN("qos0", 1280)
	it := NewInterceptTUN(mem, "10.10.0.2", "10.10.0.0/24", false)
	defer it.Close()
	it.SetVoicePriorityPort(48100)

	// Enqueue 10 bulk TCP transfer packets BEFORE enqueueing 2 voice UDP packets.
	for i := 0; i < 10; i++ {
		it.enqueueToWG(buildTestIPv4Packet(6, 50000, 9000, byte(i)))
	}
	it.enqueueToWG(buildTestIPv4Packet(17, 55000, 48100, 0xAA))
	it.enqueueToWG(buildTestIPv4Packet(17, 48100, 55000, 0xBB))

	bufs := make([][]byte, 12)
	sizes := make([]int, 12)
	for i := range bufs {
		bufs[i] = make([]byte, 256)
	}
	n, err := it.Read(bufs, sizes, 0)
	if err != nil {
		t.Fatalf("InterceptTUN.Read: %v", err)
	}
	if n < 3 {
		t.Fatalf("expected >= 3 packets, got %d", n)
	}
	// First two packets drained MUST be the voice UDP frames (0xAA, 0xBB) ahead of all bulk TCP packets.
	if bufs[0][28] != 0xAA || bufs[1][28] != 0xBB {
		t.Fatalf("expected voice packets 0xAA, 0xBB strictly before bulk TCP, got 0x%X, 0x%X", bufs[0][28], bufs[1][28])
	}
	if bufs[2][9] != 6 {
		t.Fatalf("expected bulk TCP packet after voice packets, got proto=%d", bufs[2][9])
	}
}
