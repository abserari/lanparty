package roomcrypto

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSealAndOpenKey(t *testing.T) {
	alice, err := GenerateKeyPair()
	if err != nil {
		t.Fatalf("alice keypair: %v", err)
	}
	bob, err := GenerateKeyPair()
	if err != nil {
		t.Fatalf("bob keypair: %v", err)
	}
	eve, err := GenerateKeyPair()
	if err != nil {
		t.Fatalf("eve keypair: %v", err)
	}
	roomKey, err := RandomKey()
	if err != nil {
		t.Fatalf("room key: %v", err)
	}

	nonce, sealed, err := SealKey(alice.Private, bob.Public, roomKey, "room-1:epoch-1")
	if err != nil {
		t.Fatalf("SealKey: %v", err)
	}
	got, err := OpenKey(bob.Private, alice.Public, nonce, sealed, "room-1:epoch-1")
	if err != nil {
		t.Fatalf("OpenKey: %v", err)
	}
	if got != roomKey {
		t.Fatalf("decrypted key mismatch")
	}

	// Wrong context must fail AAD check.
	if _, err := OpenKey(bob.Private, alice.Public, nonce, sealed, "room-2:epoch-1"); err == nil {
		t.Fatalf("expected error on wrong contextInfo")
	}
	// Wrong recipient must fail.
	if _, err := OpenKey(eve.Private, alice.Public, nonce, sealed, "room-1:epoch-1"); err == nil {
		t.Fatalf("expected error on wrong recipient")
	}
	// Reflection back to sender claiming it came from recipient must fail.
	if _, err := OpenKey(alice.Private, bob.Public, nonce, sealed, "room-1:epoch-1"); err == nil {
		t.Fatalf("expected error on reflected sealed key")
	}
}

func TestVoiceCipherEncryptDecryptAndRotation(t *testing.T) {
	vc := NewVoiceCipher()
	k1, _ := RandomKey()
	k2, _ := RandomKey()
	if err := vc.SetEpochKey(1, k1); err != nil {
		t.Fatalf("SetEpochKey(1): %v", err)
	}
	// Conflicting key for the same epoch must be rejected.
	if err := vc.SetEpochKey(1, k2); err != ErrEpochConflict {
		t.Fatalf("expected ErrEpochConflict on same epoch with different key, got %v", err)
	}

	plain := []byte("opus-encoded-audio-frame-20ms")
	epoch, ct, err := vc.EncryptVoice(99, 1001, 42, 48000, 0x0011, plain)
	if err != nil {
		t.Fatalf("EncryptVoice: %v", err)
	}
	if epoch != 1 {
		t.Fatalf("epoch = %d, want 1", epoch)
	}
	_, ctInFlight, err := vc.EncryptVoice(99, 1001, 44, 48960, 0x0011, plain)
	if err != nil {
		t.Fatalf("EncryptVoice in-flight: %v", err)
	}

	got, err := vc.DecryptVoice(99, 1001, epoch, 42, 48000, 0x0011, ct)
	if err != nil {
		t.Fatalf("DecryptVoice: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("plaintext mismatch")
	}
	// Replaying the exact same (sender, epoch, seq) frame must be rejected.
	if _, err := vc.DecryptVoice(99, 1001, epoch, 42, 48000, 0x0011, ct); err != ErrReplayedFrame {
		t.Fatalf("expected ErrReplayedFrame on duplicate frame, got %v", err)
	}

	// Tampered sender ID or flags must fail AAD verification.
	if _, err := vc.DecryptVoice(99, 1002, epoch, 42, 48000, 0x0011, ct); err == nil {
		t.Fatalf("expected failure with spoofed senderPeerID")
	}
	if _, err := vc.DecryptVoice(99, 1001, epoch, 42, 48000, 0x0012, ct); err == nil {
		t.Fatalf("expected failure with modified flags")
	}

	// Rotate to epoch 2: in-flight epoch 1 frames still decrypt smoothly during transition.
	if err := vc.SetEpochKey(2, k2); err != nil {
		t.Fatalf("SetEpochKey(2): %v", err)
	}
	if _, err := vc.DecryptVoice(99, 1001, 1, 44, 48960, 0x0011, ctInFlight); err != nil {
		t.Fatalf("expected in-flight epoch 1 frame to still decrypt after rotating to epoch 2: %v", err)
	}
	ep2, ct2, err := vc.EncryptVoice(99, 1001, 43, 48960, 0x0011, plain)
	if err != nil || ep2 != 2 {
		t.Fatalf("expected epoch 2 encryption, got ep=%d err=%v", ep2, err)
	}
	if got2, err := vc.DecryptVoice(99, 1001, ep2, 43, 48960, 0x0011, ct2); err != nil || !bytes.Equal(got2, plain) {
		t.Fatalf("epoch 2 decrypt failed: %v", err)
	}
}

func TestValidateAndSafeJoinPath(t *testing.T) {
	good := []string{
		"mods/create-1.20.1.jar",
		"config/server.toml",
		"save.zip",
		"dir/sub dir/file_v2.pak",
	}
	base := t.TempDir()
	for _, p := range good {
		norm, err := ValidateRelativePath(p)
		if err != nil {
			t.Fatalf("ValidateRelativePath(%q) unexpected error: %v", p, err)
		}
		joined, err := SafeJoinPath(base, norm)
		if err != nil {
			t.Fatalf("SafeJoinPath(%q) unexpected error: %v", p, err)
		}
		if !filepath.IsAbs(joined) {
			t.Fatalf("expected abs path, got %q", joined)
		}
	}

	bad := []string{
		"",
		"/",
		"/etc/passwd",
		"../evil.txt",
		"a/../../evil.txt",
		"..\\evil.txt",
		"C:\\Windows\\System32\\cmd.exe",
		"foo:bar",
		"mods/CON.txt",
		"mods/CON .txt",
		"mods/CONIN$.txt",
		"mods/nul",
		"mods/COM1.jar",
		"mods/file\x00.txt",
		"mods/trailing.",
		"mods/trailing ",
		"mods/evil\u202etxt.exe",
		"mods/bad\xffutf8.txt",
	}
	for _, p := range bad {
		if _, err := ValidateRelativePath(p); err == nil {
			t.Fatalf("ValidateRelativePath(%q) expected error, got nil", p)
		}
		if _, err := SafeJoinPath(base, p); err == nil {
			t.Fatalf("SafeJoinPath(%q) expected error, got nil", p)
		}
	}
}

func TestVoiceCipherNoAADMalleabilityAndEpochWrap(t *testing.T) {
	vc := NewVoiceCipher()
	k1, _ := RandomKey()
	if err := vc.SetEpochKey(65534, k1); err != nil {
		t.Fatalf("SetEpochKey(65534): %v", err)
	}
	plain := []byte("voice-frame-aad-check")
	ep, ct, err := vc.EncryptVoice(7, 42, 10, 0x00010004, 0x0014, plain)
	if err != nil || ep != 65534 {
		t.Fatalf("EncryptVoice: ep=%d err=%v", ep, err)
	}
	// Flipping the same low bit in BOTH timestamp and flags must be rejected (no XOR malleability).
	if _, err := vc.DecryptVoice(7, 42, ep, 10, 0x00010004^0x0001, 0x0014^0x0001, ct); err == nil {
		t.Fatalf("expected failure when flipping matching bits in timestamp and flags")
	}

	// Wrap-safe high epoch promotion: 65535 -> 0 -> 1 must not delete valid current epoch.
	k2, _ := RandomKey()
	k3, _ := RandomKey()
	if err := vc.SetEpochKey(65535, k2); err != nil {
		t.Fatalf("SetEpochKey(65535): %v", err)
	}
	if err := vc.SetEpochKey(0, k3); err != nil {
		t.Fatalf("SetEpochKey(0): %v", err)
	}
	curEp, _, ok := vc.CurrentEpoch()
	if !ok || curEp != 0 {
		t.Fatalf("expected wrapped currentEpoch=0, got %d (ok=%v)", curEp, ok)
	}
	if _, err := vc.DecryptVoice(7, 42, 65534, 10, 0x00010004, 0x0014, ct); err != nil {
		t.Fatalf("expected recent pre-wrap epoch 65534 to still decrypt within grace: %v", err)
	}
}

func TestSafeJoinPathRejectsSymlinkEscape(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()
	linkDir := filepath.Join(base, "mods")
	if err := os.Symlink(outside, linkDir); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := SafeJoinPath(base, "mods/evil.jar"); err == nil {
		t.Fatalf("SafeJoinPath allowed symlink traversal outside baseDir")
	}
}

func TestVoiceCipherSecurityHardening(t *testing.T) {
	vc := NewVoiceCipher()
	k1, _ := RandomKey()
	k2, _ := RandomKey()
	if err := vc.SetEpochKey(1, k1); err != nil {
		t.Fatalf("SetEpochKey(1): %v", err)
	}
	plain := []byte("audio-20ms")

	// 1. 16-bit seq wraparound anti-replay defense:
	// Capture an early frame (seq=10, ts=10*960), advance to seq=33000, ts=33000*960 (> 32768 frames later).
	// Replaying the old frame has int16(10 - 33000) > 0, but older timestamp must be rejected without
	// advancing maxSeq or blackholing subsequent live frame seq=33001.
	_, oldCT, err := vc.EncryptVoice(1, 7, 10, 10*960, 1, plain)
	if err != nil {
		t.Fatalf("EncryptVoice old: %v", err)
	}
	_, curCT, err := vc.EncryptVoice(1, 7, 33000, 33000*960, 1, plain)
	if err != nil {
		t.Fatalf("EncryptVoice cur: %v", err)
	}
	_, nextCT, err := vc.EncryptVoice(1, 7, 33001, 33001*960, 1, plain)
	if err != nil {
		t.Fatalf("EncryptVoice next: %v", err)
	}
	if _, err := vc.DecryptVoice(1, 7, 1, 33000, 33000*960, 1, curCT); err != nil {
		t.Fatalf("DecryptVoice cur: %v", err)
	}
	if _, err := vc.DecryptVoice(1, 7, 1, 10, 10*960, 1, oldCT); err != ErrReplayedFrame {
		t.Fatalf("expected ErrReplayedFrame on wrapped old-timestamp replay, got %v", err)
	}
	if _, err := vc.DecryptVoice(1, 7, 1, 33001, 33001*960, 1, nextCT); err != nil {
		t.Fatalf("live frame after rejected replay must not be blackholed: %v", err)
	}

	// 2. Purged superseded epoch cannot be resurrected via SetEpochKey.
	vc.mu.Lock()
	vc.graceDuration = -time.Second
	vc.mu.Unlock()
	if err := vc.SetEpochKey(2, k2); err != nil {
		t.Fatalf("SetEpochKey(2): %v", err)
	}
	// Trigger expiry purge of epoch 1.
	if _, err := vc.DecryptVoice(1, 7, 1, 33001, 33001*960, 1, nextCT); err != ErrUnknownEpoch {
		t.Fatalf("expected ErrUnknownEpoch after grace expiry, got %v", err)
	}
	if err := vc.SetEpochKey(1, k1); err != ErrUnknownEpoch {
		t.Fatalf("expected ErrUnknownEpoch when trying to resurrect purged epoch 1, got %v", err)
	}

	// 3. Per-epoch frame cap triggers ErrEpochExhausted.
	vc.mu.RLock()
	vc.aeads[2].txCount.Store(MaxEncryptFramesPerEpoch)
	vc.mu.RUnlock()
	if _, _, err := vc.EncryptVoice(1, 7, 1, 960, 1, plain); err != ErrEpochExhausted {
		t.Fatalf("expected ErrEpochExhausted at frame cap, got %v", err)
	}

	// 4. Reset clears all state so epoch 1 can be cleanly installed with a brand-new key on rejoin.
	vc.Reset()
	k3, _ := RandomKey()
	if err := vc.SetEpochKey(1, k3); err != nil {
		t.Fatalf("SetEpochKey(1) after Reset failed: %v", err)
	}
}
