package roomcrypto

import (
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/curve25519"
	"golang.org/x/crypto/hkdf"
)

const (
	KeySize   = 32
	NonceSize = chacha20poly1305.NonceSize
)

var (
	ErrInvalidKey       = errors.New("invalid 32-byte key")
	ErrUnknownEpoch     = errors.New("unknown voice key epoch")
	ErrDecryptFailed    = errors.New("aead decryption failed")
	ErrInvalidNonceSize = errors.New("invalid nonce length")
	ErrReplayedFrame    = errors.New("replayed voice frame")
	ErrEpochConflict    = errors.New("conflicting key for existing voice epoch")
	ErrEpochExhausted   = errors.New("voice key epoch frame limit reached")
)

// MaxEncryptFramesPerEpoch is strictly below 2^15 (32768) so 16-bit RTP sequence
// numbers never wrap within a single key epoch and ChaCha20-Poly1305 nonces cannot collide.
const MaxEncryptFramesPerEpoch = 30000

// KeyPair is a Curve25519 key pair used for voice E2EE key distribution
// (and compatible with WireGuard base64 public keys).
type KeyPair struct {
	Private [KeySize]byte
	Public  [KeySize]byte
}

// GenerateKeyPair creates a fresh clamped Curve25519 key pair.
func GenerateKeyPair() (KeyPair, error) {
	var kp KeyPair
	if _, err := io.ReadFull(rand.Reader, kp.Private[:]); err != nil {
		return KeyPair{}, fmt.Errorf("read random private key: %w", err)
	}
	kp.Private[0] &= 248
	kp.Private[31] &= 127
	kp.Private[31] |= 64
	pub, err := curve25519.X25519(kp.Private[:], curve25519.Basepoint)
	if err != nil {
		return KeyPair{}, fmt.Errorf("derive public key: %w", err)
	}
	copy(kp.Public[:], pub)
	return kp, nil
}

// PublicKeyBase64 encodes the Curve25519 public key in standard base64 (same format as WireGuard).
func (kp KeyPair) PublicKeyBase64() string {
	return base64.StdEncoding.EncodeToString(kp.Public[:])
}

// ParseKeyBase64 decodes a 32-byte base64 key.
func ParseKeyBase64(b64 string) ([KeySize]byte, error) {
	var out [KeySize]byte
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(raw) != KeySize {
		return out, ErrInvalidKey
	}
	copy(out[:], raw)
	return out, nil
}

// ParseKeyHex decodes a 32-byte hex key (same format as WireGuard private keys).
func ParseKeyHex(h string) ([KeySize]byte, error) {
	var out [KeySize]byte
	raw, err := hex.DecodeString(h)
	if err != nil || len(raw) != KeySize {
		return out, ErrInvalidKey
	}
	copy(out[:], raw)
	return out, nil
}

// RandomKey generates a cryptographically secure 32-byte symmetric key.
func RandomKey() ([KeySize]byte, error) {
	var key [KeySize]byte
	if _, err := io.ReadFull(rand.Reader, key[:]); err != nil {
		return key, err
	}
	return key, nil
}

// RandomTokenHex generates a random hex token of nBytes entropy (2*nBytes hex chars).
func RandomTokenHex(nBytes int) (string, error) {
	if nBytes <= 0 {
		nBytes = 16
	}
	b := make([]byte, nBytes)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func derivePublicKey(priv [KeySize]byte) ([KeySize]byte, error) {
	var pub [KeySize]byte
	raw, err := curve25519.X25519(priv[:], curve25519.Basepoint)
	if err != nil {
		return pub, fmt.Errorf("derive x25519 public key: %w", err)
	}
	copy(pub[:], raw)
	return pub, nil
}

func directionalKeyAAD(senderPub, recipientPub [KeySize]byte, contextInfo string) []byte {
	aad := make([]byte, 0, len(contextInfo)+1+KeySize*2)
	aad = append(aad, contextInfo...)
	aad = append(aad, ':')
	aad = append(aad, senderPub[:]...)
	aad = append(aad, recipientPub[:]...)
	return aad
}

func derivePairwiseKey(priv, peerPub, senderPub, recipientPub [KeySize]byte, contextInfo string) ([KeySize]byte, error) {
	var out [KeySize]byte
	shared, err := curve25519.X25519(priv[:], peerPub[:])
	if err != nil {
		return out, fmt.Errorf("x25519 key agreement: %w", err)
	}
	info := make([]byte, 0, len("lanparty-roomcrypto-v2:")+len(contextInfo)+1+KeySize*2)
	info = append(info, "lanparty-roomcrypto-v2:"...)
	info = append(info, contextInfo...)
	info = append(info, ':')
	info = append(info, senderPub[:]...)
	info = append(info, recipientPub[:]...)
	r := hkdf.New(sha256.New, shared, nil, info)
	if _, err := io.ReadFull(r, out[:]); err != nil {
		return out, fmt.Errorf("hkdf derive: %w", err)
	}
	return out, nil
}

// SealKey encrypts a 32-byte room key for recipientPub using X25519 + HKDF-SHA256 + ChaCha20-Poly1305.
// Both contextInfo (e.g. channelID + epoch) and directional senderPub || recipientPub are bound
// into HKDF info and AEAD AAD to prevent cross-channel replay and reflection attacks.
func SealKey(senderPriv, recipientPub, roomKey [KeySize]byte, contextInfo string) (nonceB64, sealedB64 string, err error) {
	senderPub, err := derivePublicKey(senderPriv)
	if err != nil {
		return "", "", err
	}
	pwKey, err := derivePairwiseKey(senderPriv, recipientPub, senderPub, recipientPub, contextInfo)
	if err != nil {
		return "", "", err
	}
	aead, err := chacha20poly1305.New(pwKey[:])
	if err != nil {
		return "", "", err
	}
	var nonce [NonceSize]byte
	if _, err := io.ReadFull(rand.Reader, nonce[:]); err != nil {
		return "", "", err
	}
	aad := directionalKeyAAD(senderPub, recipientPub, contextInfo)
	ct := aead.Seal(nil, nonce[:], roomKey[:], aad)
	return base64.StdEncoding.EncodeToString(nonce[:]), base64.StdEncoding.EncodeToString(ct), nil
}

// OpenKey decrypts a sealed 32-byte room key sent by senderPub.
func OpenKey(recipientPriv, senderPub [KeySize]byte, nonceB64, sealedB64, contextInfo string) ([KeySize]byte, error) {
	var roomKey [KeySize]byte
	nonce, err := base64.StdEncoding.DecodeString(nonceB64)
	if err != nil || len(nonce) != NonceSize {
		return roomKey, ErrInvalidNonceSize
	}
	ct, err := base64.StdEncoding.DecodeString(sealedB64)
	if err != nil {
		return roomKey, ErrDecryptFailed
	}
	recipientPub, err := derivePublicKey(recipientPriv)
	if err != nil {
		return roomKey, err
	}
	pwKey, err := derivePairwiseKey(recipientPriv, senderPub, senderPub, recipientPub, contextInfo)
	if err != nil {
		return roomKey, err
	}
	aead, err := chacha20poly1305.New(pwKey[:])
	if err != nil {
		return roomKey, err
	}
	aad := directionalKeyAAD(senderPub, recipientPub, contextInfo)
	plain, err := aead.Open(nil, nonce, ct, aad)
	if err != nil || len(plain) != KeySize {
		return roomKey, ErrDecryptFailed
	}
	copy(roomKey[:], plain)
	return roomKey, nil
}

type voiceReplayKey struct {
	sender uint64
	epoch  uint16
}

type voiceReplayWindow struct {
	initialized bool
	maxSeq      uint16
	maxTS       uint32
	bitmap      uint64
}

// maxVoiceReorderSamples bounds how far behind maxTS an out-of-order frame in the
// 64-packet jitter window may be (10 seconds at 48 kHz).
const maxVoiceReorderSamples = 48000 * 10

func (w *voiceReplayWindow) checkAndUpdate(seq uint16, timestamp uint32) bool {
	if !w.initialized {
		w.initialized = true
		w.maxSeq = seq
		w.maxTS = timestamp
		w.bitmap = 1
		return true
	}
	diff := int16(seq - w.maxSeq)
	tsDiff := int32(timestamp - w.maxTS)
	if diff > 0 {
		// Reject frames claiming a newer 16-bit seq with an older RTP timestamp
		// (prevents 16-bit seq wraparound replays from advancing maxSeq and blackholing live audio).
		if tsDiff < 0 {
			return false
		}
		shift := uint(diff)
		if shift >= 64 {
			w.bitmap = 1
		} else {
			w.bitmap = (w.bitmap << shift) | 1
		}
		w.maxSeq = seq
		w.maxTS = timestamp
		return true
	}
	if diff == 0 {
		return false
	}
	// Older out-of-order packet cannot carry a strictly newer timestamp or be absurdly old.
	if tsDiff > 0 || tsDiff < -maxVoiceReorderSamples {
		return false
	}
	age := uint(-diff)
	if age >= 64 {
		return false
	}
	bit := uint64(1) << age
	if w.bitmap&bit != 0 {
		return false
	}
	w.bitmap |= bit
	return true
}

const maxVoiceReplayEntries = 2048

type voiceEpochAEAD struct {
	aead    cipher.AEAD
	txCount atomic.Uint32
}

// VoiceCipher manages epoch-keyed ChaCha20-Poly1305 encryption for room voice frames.
// Retaining recent previous epochs briefly avoids glitches during key rotation while expiring
// superseded epochs after a short monotonic grace window so departed peers lose decryption access quickly.
type VoiceCipher struct {
	mu               sync.RWMutex
	currentEpoch     uint16
	hasEpoch         bool
	aeads            map[uint16]*voiceEpochAEAD
	keys             map[uint16][KeySize]byte
	supersededExpiry map[uint16]time.Time
	purgedEpochs     map[uint16]struct{}
	replay           map[voiceReplayKey]*voiceReplayWindow
	graceDuration    time.Duration
}

// NewVoiceCipher constructs an empty VoiceCipher ready for epoch keys.
func NewVoiceCipher() *VoiceCipher {
	return &VoiceCipher{
		aeads:            make(map[uint16]*voiceEpochAEAD),
		keys:             make(map[uint16][KeySize]byte),
		supersededExpiry: make(map[uint16]time.Time),
		purgedEpochs:     make(map[uint16]struct{}),
		replay:           make(map[voiceReplayKey]*voiceReplayWindow),
		graceDuration:    5 * time.Second, // 5s transition grace for in-flight packets during rotation
	}
}

// Reset clears all installed epoch keys, expiry records, and replay state (used on channel rejoin/reconnect).
func (vc *VoiceCipher) Reset() {
	vc.mu.Lock()
	defer vc.mu.Unlock()
	vc.currentEpoch = 0
	vc.hasEpoch = false
	clear(vc.aeads)
	clear(vc.keys)
	clear(vc.supersededExpiry)
	clear(vc.purgedEpochs)
	clear(vc.replay)
}

func epochAhead(candidate, current uint16) bool {
	if candidate == current {
		return false
	}
	return uint16(candidate-current) < 0x8000
}

func (vc *VoiceCipher) purgeEpochLocked(ep uint16) {
	delete(vc.aeads, ep)
	delete(vc.keys, ep)
	delete(vc.supersededExpiry, ep)
	if vc.purgedEpochs == nil {
		vc.purgedEpochs = make(map[uint16]struct{})
	}
	vc.purgedEpochs[ep] = struct{}{}
	for rk := range vc.replay {
		if rk.epoch == ep {
			delete(vc.replay, rk)
		}
	}
}

// SetEpochKey installs a 32-byte symmetric key for the given epoch and promotes it
// to the active send epoch when it is the first epoch or ahead of currentEpoch (wrap-safe).
// Re-installing an existing epoch with a different key is rejected to prevent key-collision
// or downgrade tampering, and purged/superseded epochs can never be resurrected.
func (vc *VoiceCipher) SetEpochKey(epoch uint16, key [KeySize]byte) error {
	aead, err := chacha20poly1305.New(key[:])
	if err != nil {
		return err
	}
	now := time.Now()
	vc.mu.Lock()
	defer vc.mu.Unlock()

	if existing, exists := vc.keys[epoch]; exists {
		if existing != key {
			return ErrEpochConflict
		}
		return nil
	}

	if vc.hasEpoch && !epochAhead(epoch, vc.currentEpoch) {
		// Reject stale or previously purged epochs so expired keys cannot be resurrected
		// or have their anti-replay history wiped.
		if uint16(vc.currentEpoch-epoch) > 3 {
			return ErrUnknownEpoch
		}
		if _, purged := vc.purgedEpochs[epoch]; purged {
			return ErrUnknownEpoch
		}
		vc.aeads[epoch] = &voiceEpochAEAD{aead: aead}
		vc.keys[epoch] = key
		vc.supersededExpiry[epoch] = now.Add(vc.graceDuration)
		return nil
	}

	vc.aeads[epoch] = &voiceEpochAEAD{aead: aead}
	vc.keys[epoch] = key
	delete(vc.supersededExpiry, epoch)
	delete(vc.purgedEpochs, epoch)

	prev := vc.currentEpoch
	hadPrev := vc.hasEpoch
	vc.currentEpoch = epoch
	vc.hasEpoch = true
	if hadPrev && prev != epoch {
		vc.supersededExpiry[prev] = now.Add(vc.graceDuration)
	}

	// Wrap-safe retention of at most 4 recent epochs to prevent unbounded memory growth.
	for ep := range vc.aeads {
		if ep == vc.currentEpoch {
			continue
		}
		if uint16(vc.currentEpoch-ep) > 3 {
			vc.purgeEpochLocked(ep)
		}
	}
	for ep := range vc.purgedEpochs {
		if uint16(vc.currentEpoch-ep) > 16 {
			delete(vc.purgedEpochs, ep)
		}
	}
	return nil
}

// CurrentEpoch returns the active send epoch and key (if installed).
func (vc *VoiceCipher) CurrentEpoch() (uint16, [KeySize]byte, bool) {
	vc.mu.RLock()
	defer vc.mu.RUnlock()
	if !vc.hasEpoch {
		return 0, [KeySize]byte{}, false
	}
	k, ok := vc.keys[vc.currentEpoch]
	return vc.currentEpoch, k, ok
}

// buildVoiceNonceAndAAD builds a unique 12-byte nonce and non-malleable 26-byte AAD from voice frame metadata.
func buildVoiceNonceAndAAD(channelID, senderPeerID uint64, epoch, seq uint16, timestamp uint32, flags uint16) ([NonceSize]byte, [26]byte) {
	var nonce [NonceSize]byte
	// Nonce: SenderPeerID lower 6 bytes || Epoch(2B) || Timestamp(2B high) || Seq(2B)
	nonce[0] = byte(senderPeerID >> 40)
	nonce[1] = byte(senderPeerID >> 32)
	nonce[2] = byte(senderPeerID >> 24)
	nonce[3] = byte(senderPeerID >> 16)
	nonce[4] = byte(senderPeerID >> 8)
	nonce[5] = byte(senderPeerID)
	binary.BigEndian.PutUint16(nonce[6:8], epoch)
	binary.BigEndian.PutUint16(nonce[8:10], uint16(timestamp>>16))
	binary.BigEndian.PutUint16(nonce[10:12], seq)

	var aad [26]byte
	binary.BigEndian.PutUint64(aad[0:8], channelID)
	binary.BigEndian.PutUint64(aad[8:16], senderPeerID)
	binary.BigEndian.PutUint16(aad[16:18], epoch)
	binary.BigEndian.PutUint16(aad[18:20], seq)
	binary.BigEndian.PutUint32(aad[20:24], timestamp)
	binary.BigEndian.PutUint16(aad[24:26], flags)
	return nonce, aad
}

// EncryptVoice seals an audio frame payload under the current epoch key.
func (vc *VoiceCipher) EncryptVoice(channelID, senderPeerID uint64, seq uint16, timestamp uint32, flags uint16, plaintext []byte) (epoch uint16, ciphertext []byte, err error) {
	vc.mu.RLock()
	has := vc.hasEpoch
	epoch = vc.currentEpoch
	entry := vc.aeads[epoch]
	vc.mu.RUnlock()
	if !has || entry == nil || entry.aead == nil {
		return 0, nil, ErrUnknownEpoch
	}
	if entry.txCount.Add(1) > MaxEncryptFramesPerEpoch {
		return 0, nil, ErrEpochExhausted
	}
	nonce, aad := buildVoiceNonceAndAAD(channelID, senderPeerID, epoch, seq, timestamp, flags)
	return epoch, entry.aead.Seal(nil, nonce[:], plaintext, aad[:]), nil
}

// DecryptVoice opens an encrypted voice frame payload for the given epoch and metadata,
// rejecting expired epochs and replayed/duplicate (sender, epoch, seq, timestamp) frames.
func (vc *VoiceCipher) DecryptVoice(channelID, senderPeerID uint64, epoch, seq uint16, timestamp uint32, flags uint16, ciphertext []byte) ([]byte, error) {
	now := time.Now()
	vc.mu.RLock()
	entry := vc.aeads[epoch]
	exp, hasExp := vc.supersededExpiry[epoch]
	vc.mu.RUnlock()
	if entry == nil || entry.aead == nil {
		return nil, ErrUnknownEpoch
	}
	if hasExp && now.After(exp) {
		vc.mu.Lock()
		if curExp, ok := vc.supersededExpiry[epoch]; ok && now.After(curExp) && epoch != vc.currentEpoch {
			vc.purgeEpochLocked(epoch)
		}
		vc.mu.Unlock()
		return nil, ErrUnknownEpoch
	}
	nonce, aad := buildVoiceNonceAndAAD(channelID, senderPeerID, epoch, seq, timestamp, flags)
	plain, err := entry.aead.Open(nil, nonce[:], ciphertext, aad[:])
	if err != nil {
		return nil, ErrDecryptFailed
	}

	// Update per-(sender, epoch) anti-replay window only after AEAD authentication succeeds.
	rk := voiceReplayKey{sender: senderPeerID, epoch: epoch}
	vc.mu.Lock()
	if _, stillValid := vc.aeads[epoch]; !stillValid {
		vc.mu.Unlock()
		return nil, ErrUnknownEpoch
	}
	w := vc.replay[rk]
	if w == nil {
		if len(vc.replay) >= maxVoiceReplayEntries {
			// Evict stale entries not belonging to the current epoch first.
			for k := range vc.replay {
				if k.epoch != vc.currentEpoch {
					delete(vc.replay, k)
				}
			}
			if len(vc.replay) >= maxVoiceReplayEntries {
				clear(vc.replay)
			}
		}
		w = &voiceReplayWindow{}
		vc.replay[rk] = w
	}
	ok := w.checkAndUpdate(seq, timestamp)
	vc.mu.Unlock()
	if !ok {
		return nil, ErrReplayedFrame
	}
	return plain, nil
}
