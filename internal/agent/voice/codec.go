package voice

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sync"

	"github.com/ljyloi/lanparty/pkg/protocol"
)

var (
	// ErrInvalidEncodedFrame is returned when an encoded voice payload is malformed or truncated.
	ErrInvalidEncodedFrame = errors.New("invalid encoded voice frame")
	// ErrOpusPassthroughOnly indicates Opus payloads are handled as passthrough frames
	// (e.g. encoded/decoded by WebView WebCodecs) rather than pure-Go PCM conversion.
	ErrOpusPassthroughOnly = errors.New("opus codec is passthrough-only in pure-Go build")
	// ErrUnsupportedCodec is returned for unknown VoiceCodec IDs.
	ErrUnsupportedCodec = errors.New("unsupported voice codec")
)

// AudioCodec encodes and decodes 48 kHz mono int16 PCM frames.
type AudioCodec interface {
	ID() protocol.VoiceCodec
	Encode(pcm48k []int16) []byte
	Decode(data []byte) ([]int16, error)
}

// NewCodec constructs an AudioCodec instance for the given protocol codec ID.
func NewCodec(id protocol.VoiceCodec) (AudioCodec, error) {
	switch id {
	case protocol.VoiceCodecADPCM24k:
		return NewADPCM24kCodec(), nil
	case protocol.VoiceCodecPCM16:
		return NewPCM16Codec(), nil
	case protocol.VoiceCodecOpus:
		return NewOpusPassthroughCodec(), nil
	default:
		return nil, fmt.Errorf("%w: %d", ErrUnsupportedCodec, id)
	}
}

// IsPassthroughCodec reports whether the codec bypasses pure-Go PCM encode/decode
// and is exchanged directly as encoded frames with an external codec (e.g. WebCodecs Opus).
func IsPassthroughCodec(id protocol.VoiceCodec) bool {
	return id == protocol.VoiceCodecOpus
}

// Standard IMA-ADPCM step-index adjustment and step-size tables.
var imaIndexTable = [16]int{
	-1, -1, -1, -1, 2, 4, 6, 8,
	-1, -1, -1, -1, 2, 4, 6, 8,
}

var imaStepTable = [89]int{
	7, 8, 9, 10, 11, 12, 13, 14, 16, 17,
	19, 21, 23, 25, 28, 31, 34, 37, 41, 45,
	50, 55, 60, 66, 73, 80, 88, 97, 107, 118,
	130, 143, 157, 173, 190, 209, 230, 253, 279, 307,
	337, 371, 408, 449, 494, 544, 598, 658, 724, 796,
	876, 963, 1060, 1166, 1282, 1411, 1552, 1707, 1878, 2066,
	2272, 2499, 2749, 3024, 3327, 3660, 4026, 4428, 4871, 5358,
	5894, 6484, 7132, 7845, 8630, 9493, 10442, 11487, 12635, 13899,
	15289, 16818, 18500, 20350, 22385, 24623, 27086, 29794, 32767,
}

const adpcmHeaderSize = 4

// ADPCM24kCodec implements a zero-CGO, sub-0.1ms wideband 24 kHz 4-bit IMA-ADPCM codec (~96 kbps).
// Each 20 ms frame (960 samples @ 48 kHz) is anti-alias filtered and downsampled to 480 samples @ 24 kHz,
// then packed into 244 bytes (4-byte self-contained predictor/step header + 240 bytes of 4-bit nibbles)
// so individual packet losses never desynchronize subsequent frames.
type ADPCM24kCodec struct {
	encMu      sync.Mutex
	encPrev48k int32
	encPred    int
	encIndex   int
	encInit    bool

	decMu      sync.Mutex
	decPrev24k int32
	decInit    bool
}

// NewADPCM24kCodec constructs a fresh stateful 24 kHz IMA-ADPCM codec instance.
func NewADPCM24kCodec() *ADPCM24kCodec {
	return &ADPCM24kCodec{}
}

// ID returns protocol.VoiceCodecADPCM24k.
func (c *ADPCM24kCodec) ID() protocol.VoiceCodec {
	return protocol.VoiceCodecADPCM24k
}

// Encode anti-alias downsamples pcm48k (typically 960 samples) to 24 kHz and encodes it
// as a self-contained IMA-ADPCM frame (244 bytes for 960 input samples).
func (c *ADPCM24kCodec) Encode(pcm48k []int16) []byte {
	n48 := len(pcm48k)
	if n48 == 0 {
		return nil
	}
	n24 := (n48 + 1) / 2
	nibbleBytes := (n24 + 1) / 2
	out := make([]byte, adpcmHeaderSize+nibbleBytes)

	c.encMu.Lock()
	defer c.encMu.Unlock()

	// 1. Downsample 48 kHz -> 24 kHz using a 3-tap [0.25, 0.5, 0.25] low-pass anti-aliasing filter.
	down := make([]int16, n24)
	prev := c.encPrev48k
	if !c.encInit {
		prev = int32(pcm48k[0])
	}
	for i := 0; i < n24; i++ {
		idx := i * 2
		cur := int32(pcm48k[idx])
		var left int32
		if idx == 0 {
			left = prev
		} else {
			left = int32(pcm48k[idx-1])
		}
		var right int32
		if idx+1 < n48 {
			right = int32(pcm48k[idx+1])
		} else {
			right = cur
		}
		// (left + 2*cur + right + 2) >> 2 implements rounded [0.25, 0.5, 0.25].
		down[i] = clampInt16(int((left + 2*cur + right + 2) >> 2))
	}
	c.encPrev48k = int32(pcm48k[n48-1])

	// 2. Initialize predictor/step index seamlessly from previous frame (or current frame start)
	// and write the state into the 4-byte frame header so each UDP frame decodes independently.
	if !c.encInit {
		c.encPred = int(down[0])
		c.encIndex = 16
		c.encInit = true
	}
	pred := c.encPred
	index := clampStepIndex(c.encIndex)

	binary.LittleEndian.PutUint16(out[0:2], uint16(int16(pred)))
	out[2] = byte(index)
	out[3] = byte(n24 & 1) // bit 0 indicates odd sample count if non-standard frame size

	// 3. Encode 24 kHz samples into 4-bit IMA-ADPCM nibbles (low nibble = even sample, high nibble = odd).
	for i, sample := range down {
		diff := int(sample) - pred
		nibble := 0
		if diff < 0 {
			nibble = 8
			diff = -diff
		}
		step := imaStepTable[index]
		vpdiff := step >> 3
		if diff >= step {
			nibble |= 4
			diff -= step
			vpdiff += step
		}
		step >>= 1
		if diff >= step {
			nibble |= 2
			diff -= step
			vpdiff += step
		}
		step >>= 1
		if diff >= step {
			nibble |= 1
			vpdiff += step
		}
		if nibble&8 != 0 {
			pred -= vpdiff
		} else {
			pred += vpdiff
		}
		pred = int(clampInt16(pred))
		index = clampStepIndex(index + imaIndexTable[nibble])

		byteIdx := adpcmHeaderSize + (i >> 1)
		if i&1 == 0 {
			out[byteIdx] = byte(nibble & 0x0F)
		} else {
			out[byteIdx] |= byte((nibble & 0x0F) << 4)
		}
	}

	c.encPred = pred
	c.encIndex = index
	return out
}

// Decode decodes a self-contained IMA-ADPCM 24 kHz frame and upsamples it cleanly to 48 kHz mono PCM.
func (c *ADPCM24kCodec) Decode(data []byte) ([]int16, error) {
	if len(data) < adpcmHeaderSize+1 {
		return nil, fmt.Errorf("%w: adpcm frame too short (%d bytes)", ErrInvalidEncodedFrame, len(data))
	}
	pred := int(int16(binary.LittleEndian.Uint16(data[0:2])))
	index := int(data[2])
	if index >= len(imaStepTable) {
		return nil, fmt.Errorf("%w: invalid adpcm step index %d", ErrInvalidEncodedFrame, index)
	}
	oddSample := data[3]&1 != 0

	nibbleBytes := len(data) - adpcmHeaderSize
	n24 := nibbleBytes * 2
	if oddSample && n24 > 0 {
		n24--
	}
	if n24 == 0 {
		return nil, fmt.Errorf("%w: empty adpcm payload", ErrInvalidEncodedFrame)
	}

	// 1. Decode 4-bit IMA-ADPCM nibbles to 24 kHz samples.
	pcm24 := make([]int16, n24)
	for i := 0; i < n24; i++ {
		b := data[adpcmHeaderSize+(i>>1)]
		var nibble int
		if i&1 == 0 {
			nibble = int(b & 0x0F)
		} else {
			nibble = int((b >> 4) & 0x0F)
		}
		step := imaStepTable[index]
		vpdiff := step >> 3
		if nibble&4 != 0 {
			vpdiff += step
		}
		if nibble&2 != 0 {
			vpdiff += step >> 1
		}
		if nibble&1 != 0 {
			vpdiff += step >> 2
		}
		if nibble&8 != 0 {
			pred -= vpdiff
		} else {
			pred += vpdiff
		}
		pred = int(clampInt16(pred))
		index = clampStepIndex(index + imaIndexTable[nibble])
		pcm24[i] = int16(pred)
	}

	// 2. Upsample 24 kHz -> 48 kHz with continuous linear interpolation across frame boundaries.
	c.decMu.Lock()
	prev := c.decPrev24k
	if !c.decInit {
		prev = int32(pcm24[0])
		c.decInit = true
	}
	pcm48 := make([]int16, n24*2)
	for i, s := range pcm24 {
		cur := int32(s)
		pcm48[i*2] = clampInt16(int((prev + cur) >> 1))
		pcm48[i*2+1] = s
		prev = cur
	}
	c.decPrev24k = prev
	c.decMu.Unlock()

	return pcm48, nil
}

// PCM16Codec provides lossless little-endian 16-bit PCM framing for local testing and lossless mode.
type PCM16Codec struct{}

// NewPCM16Codec constructs a PCM16Codec.
func NewPCM16Codec() *PCM16Codec {
	return &PCM16Codec{}
}

// ID returns protocol.VoiceCodecPCM16.
func (c *PCM16Codec) ID() protocol.VoiceCodec {
	return protocol.VoiceCodecPCM16
}

// Encode serializes int16 PCM samples as little-endian bytes.
func (c *PCM16Codec) Encode(pcm48k []int16) []byte {
	out := make([]byte, len(pcm48k)*2)
	for i, s := range pcm48k {
		binary.LittleEndian.PutUint16(out[i*2:i*2+2], uint16(s))
	}
	return out
}

// Decode deserializes little-endian bytes back into int16 PCM samples.
func (c *PCM16Codec) Decode(data []byte) ([]int16, error) {
	if len(data) == 0 || len(data)%2 != 0 {
		return nil, fmt.Errorf("%w: pcm16 byte length %d must be non-zero and even", ErrInvalidEncodedFrame, len(data))
	}
	out := make([]int16, len(data)/2)
	for i := range out {
		out[i] = int16(binary.LittleEndian.Uint16(data[i*2 : i*2+2]))
	}
	return out, nil
}

// OpusPassthroughCodec represents Opus frames encoded/decoded outside Go (e.g. WebView WebCodecs).
type OpusPassthroughCodec struct{}

// NewOpusPassthroughCodec constructs an OpusPassthroughCodec.
func NewOpusPassthroughCodec() *OpusPassthroughCodec {
	return &OpusPassthroughCodec{}
}

// ID returns protocol.VoiceCodecOpus.
func (c *OpusPassthroughCodec) ID() protocol.VoiceCodec {
	return protocol.VoiceCodecOpus
}

// Encode returns nil; callers feeding Opus frames should call Engine.FeedEncodedFrame directly.
func (c *OpusPassthroughCodec) Encode(_ []int16) []byte {
	return nil
}

// Decode returns ErrOpusPassthroughOnly; Opus packets are delivered via OnRemoteEncodedFrame.
func (c *OpusPassthroughCodec) Decode(_ []byte) ([]int16, error) {
	return nil, ErrOpusPassthroughOnly
}

func clampInt16(v int) int16 {
	if v > 32767 {
		return 32767
	}
	if v < -32768 {
		return -32768
	}
	return int16(v)
}

func clampStepIndex(idx int) int {
	if idx < 0 {
		return 0
	}
	if idx >= len(imaStepTable) {
		return len(imaStepTable) - 1
	}
	return idx
}
