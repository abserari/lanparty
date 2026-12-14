package protocol

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestClassifyPacket(t *testing.T) {
	// STUN Binding Request (0x00 0x01) with RFC 5389 magic cookie
	stunReq := make([]byte, 20)
	stunReq[0], stunReq[1] = 0x00, 0x01
	binary.BigEndian.PutUint32(stunReq[4:8], STUNMagicCookie)

	// STUN Binding Response (0x01 0x01) - shares 0x01 first byte with WireGuard Handshake Initiation!
	stunResp := make([]byte, 20)
	stunResp[0], stunResp[1] = 0x01, 0x01
	binary.BigEndian.PutUint32(stunResp[4:8], STUNMagicCookie)

	// WireGuard Handshake Initiation (type 1, reserved 0,0,0)
	wgInit := make([]byte, 148)
	wgInit[0] = 0x01

	// WireGuard Transport Data (type 4, reserved 0,0,0)
	wgData := make([]byte, 32)
	wgData[0] = 0x04

	// Relay frame
	relay := EncodeRelayFrame(RelayFrame{SessionToken: 1, TargetPeerID: 2, Payload: wgData})

	// Punch ping / pong
	ping := EncodePunchFrame(PunchFrame{IsPong: false, Nonce: 42})
	pong := EncodePunchFrame(PunchFrame{IsPong: true, Nonce: 42})

	// STUN with 8-byte attribute body (28 bytes total, 4-byte aligned)
	stunWithAttr := make([]byte, 28)
	stunWithAttr[0], stunWithAttr[1] = 0x00, 0x01
	binary.BigEndian.PutUint16(stunWithAttr[2:4], 8)
	binary.BigEndian.PutUint32(stunWithAttr[4:8], STUNMagicCookie)

	// Invalid STUN: mismatched body length (claims 8 bytes but total is 20)
	stunBadLen := make([]byte, 20)
	stunBadLen[0], stunBadLen[1] = 0x00, 0x01
	binary.BigEndian.PutUint16(stunBadLen[2:4], 8)
	binary.BigEndian.PutUint32(stunBadLen[4:8], STUNMagicCookie)

	// Invalid STUN: non-4-byte aligned body length
	stunUnaligned := make([]byte, 22)
	stunUnaligned[0], stunUnaligned[1] = 0x00, 0x01
	binary.BigEndian.PutUint16(stunUnaligned[2:4], 2)
	binary.BigEndian.PutUint32(stunUnaligned[4:8], STUNMagicCookie)

	cases := []struct {
		name string
		data []byte
		want PacketKind
	}{
		{"stun_request", stunReq, PacketSTUN},
		{"stun_response_disambiguation", stunResp, PacketSTUN},
		{"stun_with_attributes", stunWithAttr, PacketSTUN},
		{"stun_bad_length", stunBadLen, PacketUnknown},
		{"stun_unaligned_length", stunUnaligned, PacketUnknown},
		{"wireguard_initiation", wgInit, PacketWireGuard},
		{"wireguard_transport", wgData, PacketWireGuard},
		{"relay_data", relay, PacketRelayData},
		{"punch_ping", ping, PacketPunchPing},
		{"punch_pong", pong, PacketPunchPong},
		{"echo_req", []byte{CustomMagic, FrameEchoReq}, PacketEchoReq},
		{"echo_resp", []byte{CustomMagic, FrameEchoResp}, PacketEchoResp},
		{"short_unknown", []byte{0x01}, PacketUnknown},
		{"random_unknown", []byte{0x99, 0x88, 0x77, 0x66}, PacketUnknown},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyPacket(tc.data); got != tc.want {
				t.Fatalf("ClassifyPacket(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

func TestRelayFrameRoundTrip(t *testing.T) {
	payload := []byte{0x04, 0x00, 0x00, 0x00, 0xde, 0xad, 0xbe, 0xef}
	orig := RelayFrame{
		SessionToken: 0x1122334455667788,
		TargetPeerID: 0x0102030405060708,
		Payload:      payload,
	}

	raw := EncodeRelayFrame(orig)
	got, err := DecodeRelayFrame(raw)
	if err != nil {
		t.Fatalf("DecodeRelayFrame failed: %v", err)
	}
	if got.SessionToken != orig.SessionToken || got.TargetPeerID != orig.TargetPeerID {
		t.Fatalf("header mismatch: got %+v, want %+v", got, orig)
	}
	if !bytes.Equal(got.Payload, orig.Payload) {
		t.Fatalf("payload mismatch: got %x, want %x", got.Payload, orig.Payload)
	}
}

func TestPunchFrameRoundTrip(t *testing.T) {
	orig := PunchFrame{
		IsPong:    true,
		Nonce:     987654321,
		SenderID:  12345,
		Timestamp: 1733610000000,
	}

	raw := EncodePunchFrame(orig)
	got, err := DecodePunchFrame(raw)
	if err != nil {
		t.Fatalf("DecodePunchFrame failed: %v", err)
	}
	if got != orig {
		t.Fatalf("punch mismatch: got %+v, want %+v", got, orig)
	}
}

func TestVoiceFrameRoundTripAndClassify(t *testing.T) {
	flags := WithVoiceCodec(VoiceFlagSpeaking|VoiceFlagFEC, VoiceCodecADPCM24k)
	if CodecFromVoiceFlags(flags) != VoiceCodecADPCM24k {
		t.Fatalf("codec mismatch: got %v", CodecFromVoiceFlags(flags))
	}
	orig := VoiceFrame{
		SessionToken: 0xAABBCCDDEEFF0011,
		ChannelID:    0x123456789ABCDEF0,
		SenderPeerID: 42,
		Epoch:        3,
		Seq:          999,
		Timestamp:    480000,
		Flags:        flags,
		Payload:      []byte{1, 2, 3, 4, 5, 6, 7, 8},
	}
	raw := EncodeVoiceFrame(orig)
	if ClassifyPacket(raw) != PacketVoiceData {
		t.Fatalf("ClassifyPacket(voice) = %v, want PacketVoiceData", ClassifyPacket(raw))
	}
	got, err := DecodeVoiceFrame(raw)
	if err != nil {
		t.Fatalf("DecodeVoiceFrame: %v", err)
	}
	if got.SessionToken != orig.SessionToken || got.ChannelID != orig.ChannelID ||
		got.SenderPeerID != orig.SenderPeerID || got.Epoch != orig.Epoch ||
		got.Seq != orig.Seq || got.Timestamp != orig.Timestamp || got.Flags != orig.Flags ||
		!bytes.Equal(got.Payload, orig.Payload) {
		t.Fatalf("voice frame mismatch: got %+v, want %+v", got, orig)
	}

	ping := VoicePingFrame{
		IsPong:       false,
		SessionToken: 111,
		ChannelID:    222,
		SenderPeerID: 333,
		Nonce:        444,
		Timestamp:    555,
	}
	rawPing := EncodeVoicePingFrame(ping)
	if ClassifyPacket(rawPing) != PacketVoicePing {
		t.Fatalf("ClassifyPacket(voicePing) = %v", ClassifyPacket(rawPing))
	}
	gotPing, err := DecodeVoicePingFrame(rawPing)
	if err != nil || gotPing != ping {
		t.Fatalf("DecodeVoicePingFrame: got=%+v err=%v", gotPing, err)
	}

	ping.IsPong = true
	rawPong := EncodeVoicePingFrame(ping)
	if ClassifyPacket(rawPong) != PacketVoicePong {
		t.Fatalf("ClassifyPacket(voicePong) = %v", ClassifyPacket(rawPong))
	}
	gotPong, err := DecodeVoicePingFrame(rawPong)
	if err != nil || gotPong != ping {
		t.Fatalf("DecodeVoicePingFrame(pong): got=%+v err=%v", gotPong, err)
	}

	// Challenge-bearing VoicePing/VoicePong round-trip (50 bytes).
	chal := ping
	chal.Challenge = 0xDEADBEEFCAFEBABE
	rawChal := EncodeVoicePingFrame(chal)
	if len(rawChal) != VoicePingChallengeSize {
		t.Fatalf("len(rawChal) = %d, want %d", len(rawChal), VoicePingChallengeSize)
	}
	gotChal, err := DecodeVoicePingFrame(rawChal)
	if err != nil || gotChal != chal {
		t.Fatalf("DecodeVoicePingFrame(challenge): got=%+v err=%v", gotChal, err)
	}

	// EncodeVoiceFrameInto must return 0 safely if dst is too small.
	if n := EncodeVoiceFrameInto(make([]byte, VoiceHeaderSize+len(orig.Payload)-1), orig); n != 0 {
		t.Fatalf("EncodeVoiceFrameInto with short buffer returned %d, want 0", n)
	}
}
