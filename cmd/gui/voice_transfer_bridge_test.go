package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ljyloi/lanparty/internal/agent/transfer"
	"github.com/ljyloi/lanparty/pkg/protocol"
)

func TestExportDiagnosticsVoiceShelfAndRedaction(t *testing.T) {
	app := NewApp()
	defer app.shutdown(nil)

	app.SetVoiceSettings(VoiceSettingsGUI{
		InputMode:       "ptt",
		PTTHotkey:       "Mouse4",
		VADThreshold:    0.03,
		AECEnabled:      true,
		DenoiseEnabled:  true,
		AGCEnabled:      false,
		BitrateKbps:     64,
		RoutePreference: "auto",
		LoopbackTest:    true,
	})

	secretHex32 := "0123456789abcdef0123456789abcdef"
	secretHex64 := "deadbeef00112233445566778899aabbccddeeff00112233445566778899aabb"

	report := app.ExportDiagnostics(
		"wss://user:topsecret@party.example.com:8443/ws?token=urlleak",
		[]string{
			"12:00:01 [TRANSFER] pull transfer_token=my_inline_tok_999 failed at /home/alice/games/palworld/mods",
			"12:00:02 [SHELF] scan dir C:\\Users\\Bob\\Downloads\\LANParty\\Pack with token=" + secretHex32,
			"12:00:03 [VOICE] survival_token=" + secretHex64 + " mac path /Users/carol/Library/Saves",
			"12:00:04 [NET] raw hex secret " + secretHex64,
		},
	)

	for _, want := range []string{
		"[语音状态]",
		"[共享架与文件传输]",
		"本地试麦预览",
		"ptt(hotkey=Mouse4",
		"AEC=true Denoise=true AGC=false",
		"码率=64kbps",
		"临时直连(/32): 0 条",
		"共享架条目: 0 个",
		"~/games/palworld/mods",
		"~/Downloads\\LANParty\\Pack",
		"~/Library/Saves",
		"[REDACTED]",
		"[REDACTED_HEX]",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("diagnostics report missing expected %q:\n%s", want, report)
		}
	}

	for _, leaked := range []string{
		"topsecret",
		"urlleak",
		"my_inline_tok_999",
		secretHex32,
		secretHex64,
		"alice",
		"Bob",
		"carol",
	} {
		if strings.Contains(report, leaked) {
			t.Errorf("diagnostics report leaked sensitive value %q:\n%s", leaked, report)
		}
	}
}

func TestSetVoiceMutedAutoUndeafens(t *testing.T) {
	app := NewApp()
	defer app.shutdown(nil)

	snap := app.SetVoiceDeafened(true)
	if !snap.Deafened || !snap.Muted {
		t.Fatalf("expected deafening to mute as well, got muted=%v deafened=%v", snap.Muted, snap.Deafened)
	}

	// Unmuting while deafened must auto-undeafen (matching KOOK/Discord UX).
	snap = app.SetVoiceMuted(false)
	if snap.Muted || snap.Deafened {
		t.Fatalf("expected unmuting to auto-undeafen, got muted=%v deafened=%v", snap.Muted, snap.Deafened)
	}

	// Muting again should leave deafened=false.
	snap = app.SetVoiceMuted(true)
	if !snap.Muted || snap.Deafened {
		t.Fatalf("expected muted=true deafened=false, got muted=%v deafened=%v", snap.Muted, snap.Deafened)
	}
}

func TestSetVoiceSettingsOfflineLoopbackLifecycle(t *testing.T) {
	app := NewApp()
	defer app.shutdown(nil)

	// Enable offline local loopback preview while disconnected.
	snap := app.SetVoiceSettings(VoiceSettingsGUI{
		InputMode:       "vad",
		VADThreshold:    0.01,
		AECEnabled:      true,
		DenoiseEnabled:  true,
		AGCEnabled:      true,
		BitrateKbps:     48,
		RoutePreference: "auto",
		LoopbackTest:    true,
	})
	if snap.Connected {
		t.Fatalf("offline loopback preview must report Connected=false")
	}
	if !snap.LocalPreviewOnly || !snap.LoopbackTest {
		t.Fatalf("expected LocalPreviewOnly=true and LoopbackTest=true, got %+v", snap)
	}

	app.voice.mu.Lock()
	pe := app.voice.previewEngine
	app.voice.mu.Unlock()
	if pe == nil {
		t.Fatalf("expected previewEngine to be running while LoopbackTest=true offline")
	}

	// Verify preview engine accepts PCM frames and can still accept PTT state without panicking.
	app.SetVoicePTTPressed(true)
	app.SetVoicePTTPressed(false)

	// Disable loopback: preview engine must tear down cleanly.
	snap = app.SetVoiceSettings(VoiceSettingsGUI{
		InputMode:       "vad",
		VADThreshold:    0.025,
		AECEnabled:      true,
		DenoiseEnabled:  true,
		AGCEnabled:      true,
		BitrateKbps:     48,
		RoutePreference: "auto",
		LoopbackTest:    false,
	})
	if snap.LocalPreviewOnly || snap.LoopbackTest {
		t.Fatalf("expected preview engine to stop when LoopbackTest=false, got %+v", snap)
	}

	app.voice.mu.Lock()
	peAfter := app.voice.previewEngine
	app.voice.mu.Unlock()
	if peAfter != nil {
		t.Fatalf("expected previewEngine to be nil after disabling LoopbackTest")
	}
}

func TestNormalizeRelayAddrSafe(t *testing.T) {
	cases := []struct {
		raw       string
		serverURL string
		want      string
	}{
		{":3478", "wss://party.example.com:8443/ws", "party.example.com:3478"},
		{"0.0.0.0:3478", "wss://party.example.com:8443/ws", "party.example.com:3478"},
		{"[::]:3478", "wss://party.example.com:8443/ws", "party.example.com:3478"},
		{"relay.example.com:3478", "wss://party.example.com:8443/ws", "relay.example.com:3478"},
		{"1.2.3.4:3478", "wss://party.example.com:8443/ws", "1.2.3.4:3478"},
		{"", "wss://party.example.com:8443/ws", ""},
	}
	for _, tc := range cases {
		if got := normalizeRelayAddr(tc.raw, tc.serverURL); got != tc.want {
			t.Errorf("normalizeRelayAddr(%q, %q) = %q, want %q", tc.raw, tc.serverURL, got, tc.want)
		}
	}
}

func TestOpenTransferFolderValidationAndBridgeHelpers(t *testing.T) {
	app := NewApp()
	defer app.shutdown(nil)

	// Empty ID and disconnected state must return errors cleanly.
	if err := app.OpenTransferFolder(""); err == nil {
		t.Fatal("expected error for empty transfer ID")
	}
	if err := app.OpenTransferFolder("tr-nonexistent"); err == nil {
		t.Fatal("expected error when not in room")
	}
	if err := app.ResumeTransfer("tr-nonexistent"); err == nil {
		t.Fatal("expected ResumeTransfer error when not in room")
	}
	if err := app.ClearCompletedTransfers(); err == nil {
		t.Fatal("expected ClearCompletedTransfers error when not in room")
	}
	if dl := app.ActiveShelfDownloads(); len(dl) != 0 {
		t.Fatalf("expected empty ActiveShelfDownloads when idle, got %+v", dl)
	}

	// Attach a real transfer.Manager and verify non-existent ID and file-not-dir rejections.
	tm := transfer.NewManager(transfer.ManagerConfig{
		LocalPeerID: 1,
		LocalName:   "Alice",
		LocalRole:   protocol.RoleHost,
		BindIP:      "127.0.0.1",
		Send:        func(protocol.MessageType, any) error { return nil },
	})
	defer tm.Close()

	app.mu.Lock()
	app.transferMgr = tm
	app.mu.Unlock()

	if err := app.OpenTransferFolder("does-not-exist"); err == nil {
		t.Fatal("expected error for unknown transfer ID")
	}

	// Verify RejectOffer / AcceptOfferIncremental path on unknown offer returns clean error.
	tmpFile := filepath.Join(t.TempDir(), "file.txt")
	if err := os.WriteFile(tmpFile, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := app.RespondTransferOffer("missing-offer", true, t.TempDir(), true); err == nil {
		t.Fatal("expected error accepting non-existent offer with incrementalSync=true")
	}
	if err := app.ClearCompletedTransfers(); err != nil {
		t.Fatalf("ClearCompletedTransfers failed on valid manager: %v", err)
	}
}

func TestLegacyServerUnsupportedSignalingHandling(t *testing.T) {
	msg := formatSignalingErrorForUser("unsupported_type", "unsupported signaling message type", "房间语音")
	if !strings.Contains(msg, "版本较旧") || !strings.Contains(msg, "lanparty-server") {
		t.Fatalf("expected friendly Chinese upgrade message, got %q", msg)
	}

	app := NewApp()
	defer func() {
		_ = app.LeaveVoiceChannel()
		app.voice.closeBridge()
	}()

	// 1. In-room voice_join waiter receives translated Chinese upgrade error on unsupported_type.
	errCh := make(chan error, 1)
	app.voice.mu.Lock()
	app.voice.joinErrCh = errCh
	app.voice.mu.Unlock()

	app.handleRoomSignalingError(protocol.ErrorPayload{
		Code:    "unsupported_type",
		Message: "unsupported signaling message type",
	})
	select {
	case err := <-errCh:
		if !strings.Contains(err.Error(), "升级") {
			t.Fatalf("expected upgrade guidance error, got %v", err)
		}
	default:
		t.Fatal("expected pending voice_join waiter to receive error")
	}

	// 2. Pending outgoing transfer offer immediately fails with clear message on unsupported_type.
	tm := transfer.NewManager(transfer.ManagerConfig{
		LocalPeerID: 2,
		LocalName:   "Bob",
		LocalRole:   protocol.RoleGuest,
		BindIP:      "127.0.0.1",
		Send:        func(protocol.MessageType, any) error { return nil },
	})
	defer tm.Close()
	app.mu.Lock()
	app.transferMgr = tm
	app.mu.Unlock()

	tmpFile := filepath.Join(t.TempDir(), "test.bin")
	if err := os.WriteFile(tmpFile, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	transferID, err := tm.SendToPeer(context.Background(), 1, tmpFile)
	if err != nil {
		t.Fatalf("SendToPeer: %v", err)
	}
	if transferID == "" {
		t.Fatalf("expected non-empty transferID")
	}

	app.handleRoomSignalingError(protocol.ErrorPayload{
		Code:    "unsupported_type",
		Message: "unsupported signaling message type",
	})

	transfers := tm.ActiveTransfers()
	if len(transfers) != 1 || transfers[0].State != transfer.StateFailed || !strings.Contains(transfers[0].Error, "版本较旧") {
		t.Fatalf("expected pending transfer to fail with legacy-server message, got %+v", transfers)
	}
}
