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
)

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

func derivePairwiseKey(priv, peerPub [KeySize]byte, contextInfo string) ([KeySize]byte, error) {
	var out [KeySize]byte
	shared, err := curve25519.X25519(priv[:], peerPub[:])
	if err != nil {
		return out, fmt.Errorf("x25519 key agreement: %w", err)
	}
	r := hkdf.New(sha256.New, shared, nil, []byte("lanparty-roomcrypto-v1:"+contextInfo))
	if _, err := io.ReadFull(r, out[:]); err != nil {
		return out, fmt.Errorf("hkdf derive: %w", err)
	}
	return out, nil
}

// SealKey encrypts a 32-byte room key for recipientPub using X25519 + HKDF-SHA256 + ChaCha20-Poly1305.
// The contextInfo (e.g. channelID + epoch) is bound as AAD to prevent cross-channel replay.
func SealKey(senderPriv, recipientPub, roomKey [KeySize]byte, contextInfo string) (nonceB64, sealedB64 string, err error) {
	pwKey, err := derivePairwiseKey(senderPriv, recipientPub, contextInfo)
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
	ct := aead.Seal(nil, nonce[:], roomKey[:], []byte(contextInfo))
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
	pwKey, err := derivePairwiseKey(recipientPriv, senderPub, contextInfo)
	if err != nil {
		return roomKey, err
	}
	aead, err := chacha20poly1305.New(pwKey[:])
	if err != nil {
		return roomKey, err
	}
	plain, err := aead.Open(nil, nonce, ct, []byte(contextInfo))
	if err != nil || len(plain) != KeySize {
		return roomKey, ErrDecryptFailed
	}
	copy(roomKey[:], plain)
	return roomKey, nil
}

// VoiceCipher manages epoch-keyed ChaCha20-Poly1305 encryption for room voice frames.
// Retaining recent previous epochs briefly avoids glitches during key rotation while expiring
// superseded epochs after a short grace window so departed peers lose decryption access quickly.
type VoiceCipher struct {
	mu               sync.RWMutex
	currentEpoch     uint16
	hasEpoch         bool
	aeads            map[uint16]cipher.AEAD
	keys             map[uint16][KeySize]byte
	supersededExpiry map[uint16]int64 // unix nanos when a superseded epoch expires
	graceNanos       int64
}

// NewVoiceCipher constructs an empty VoiceCipher ready for epoch keys.
func NewVoiceCipher() *VoiceCipher {
	return &VoiceCipher{
		aeads:            make(map[uint16]cipher.AEAD),
		keys:             make(map[uint16][KeySize]byte),
		supersededExpiry: make(map[uint16]int64),
		graceNanos:       int64(5 * 1e9), // 5s transition grace for in-flight packets during rotation
	}
}

func epochAhead(candidate, current uint16) bool {
	if candidate == current {
		return false
	}
	return uint16(candidate-current) < 0x8000
}

// SetEpochKey installs a 32-byte symmetric key for the given epoch and promotes it
// to the active send epoch when it is the first epoch or ahead of currentEpoch (wrap-safe).
func (vc *VoiceCipher) SetEpochKey(epoch uint16, key [KeySize]byte) error {
	aead, err := chacha20poly1305.New(key[:])
	if err != nil {
		return err
	}
	now := time.Now().UnixNano()
	vc.mu.Lock()
	defer vc.mu.Unlock()
	vc.aeads[epoch] = aead
	vc.keys[epoch] = key
	delete(vc.supersededExpiry, epoch)

	if !vc.hasEpoch || epoch == vc.currentEpoch || epochAhead(epoch, vc.currentEpoch) {
		prev := vc.currentEpoch
		hadPrev := vc.hasEpoch
		vc.currentEpoch = epoch
		vc.hasEpoch = true
		if hadPrev && prev != epoch {
			vc.supersededExpiry[prev] = now + vc.graceNanos
		}
	}
	// Wrap-safe retention of at most 4 recent epochs to prevent unbounded memory growth.
	for ep := range vc.aeads {
		if ep == vc.currentEpoch {
			continue
		}
		if uint16(vc.currentEpoch-ep) > 3 {
			delete(vc.aeads, ep)
			delete(vc.keys, ep)
			delete(vc.supersededExpiry, ep)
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
	aead := vc.aeads[epoch]
	vc.mu.RUnlock()
	if !has || aead == nil {
		return 0, nil, ErrUnknownEpoch
	}
	nonce, aad := buildVoiceNonceAndAAD(channelID, senderPeerID, epoch, seq, timestamp, flags)
	return epoch, aead.Seal(nil, nonce[:], plaintext, aad[:]), nil
}

// DecryptVoice opens an encrypted voice frame payload for the given epoch and metadata.
func (vc *VoiceCipher) DecryptVoice(channelID, senderPeerID uint64, epoch, seq uint16, timestamp uint32, flags uint16, ciphertext []byte) ([]byte, error) {
	now := time.Now().UnixNano()
	vc.mu.RLock()
	aead := vc.aeads[epoch]
	exp, hasExp := vc.supersededExpiry[epoch]
	vc.mu.RUnlock()
	if aead == nil {
		return nil, ErrUnknownEpoch
	}
	if hasExp && now > exp {
		vc.mu.Lock()
		if curExp, ok := vc.supersededExpiry[epoch]; ok && now > curExp && epoch != vc.currentEpoch {
			delete(vc.aeads, epoch)
			delete(vc.keys, epoch)
			delete(vc.supersededExpiry, epoch)
		}
		vc.mu.Unlock()
		return nil, ErrUnknownEpoch
	}
	nonce, aad := buildVoiceNonceAndAAD(channelID, senderPeerID, epoch, seq, timestamp, flags)
	plain, err := aead.Open(nil, nonce[:], ciphertext, aad[:])
	if err != nil {
		return nil, ErrDecryptFailed
	}
	return plain, nil
}
