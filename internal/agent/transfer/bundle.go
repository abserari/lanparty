package transfer

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	// BundleHeaderSize is the fixed wire header size per LPB1 entry:
	// [Magic "LPB1" 4B][FileIdx uint32 4B][Flags uint8 1B][PayloadLen uint32 4B].
	BundleHeaderSize = 13

	// BundleFlagGzip indicates the entry payload is gzip-compressed.
	BundleFlagGzip uint8 = 1 << 0

	// BundleGzipMinSize is the minimum payload size eligible for gzip compression.
	BundleGzipMinSize = 512

	// MaxBundlePayloadLen caps a single LPB1 entry's compressed or uncompressed size
	// to prevent excessive memory allocation from malformed streams.
	MaxBundlePayloadLen = 64 << 20
)

var (
	// BundleMagic identifies an LPB1 small-file bundle stream entry.
	BundleMagic = [4]byte{'L', 'P', 'B', '1'}

	// ErrInvalidBundle indicates a corrupted or malformed LPB1 bundle stream.
	ErrInvalidBundle = errors.New("invalid LPB1 bundle frame")
)

// WriteBundleEntry writes one LPB1 small-file entry to w.
// When compressible is true and len(data) >= BundleGzipMinSize, the payload is gzip-compressed
// if compression actually reduces byte size.
func WriteBundleEntry(w io.Writer, fileIdx uint32, data []byte, compressible bool) (int, error) {
	if len(data) > MaxBundlePayloadLen {
		return 0, fmt.Errorf("%w: payload size %d exceeds maximum %d", ErrInvalidBundle, len(data), MaxBundlePayloadLen)
	}

	payload := data
	var flags uint8

	if compressible && len(data) >= BundleGzipMinSize {
		var buf bytes.Buffer
		gz, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
		if err == nil {
			if _, werr := gz.Write(data); werr == nil {
				if cerr := gz.Close(); cerr == nil && buf.Len() < len(data) {
					payload = buf.Bytes()
					flags |= BundleFlagGzip
				}
			}
		}
	}

	var hdr [BundleHeaderSize]byte
	copy(hdr[0:4], BundleMagic[:])
	binary.BigEndian.PutUint32(hdr[4:8], fileIdx)
	hdr[8] = flags
	binary.BigEndian.PutUint32(hdr[9:13], uint32(len(payload)))

	nHdr, err := w.Write(hdr[:])
	if err != nil {
		return nHdr, err
	}
	if len(payload) == 0 {
		return nHdr, nil
	}
	nBody, err := w.Write(payload)
	return nHdr + nBody, err
}

// ReadBundleEntry reads the next LPB1 entry from r and transparently decompresses it if gzip-flagged.
// Returns io.EOF cleanly when r ends on an entry boundary.
func ReadBundleEntry(r io.Reader) (uint32, []byte, error) {
	var hdr [BundleHeaderSize]byte
	_, err := io.ReadFull(r, hdr[:])
	if err != nil {
		if errors.Is(err, io.EOF) {
			return 0, nil, io.EOF
		}
		return 0, nil, fmt.Errorf("read LPB1 header: %w", err)
	}

	if !bytes.Equal(hdr[0:4], BundleMagic[:]) {
		return 0, nil, fmt.Errorf("%w: bad magic %q", ErrInvalidBundle, string(hdr[0:4]))
	}
	fileIdx := binary.BigEndian.Uint32(hdr[4:8])
	flags := hdr[8]
	payloadLen := binary.BigEndian.Uint32(hdr[9:13])

	if uint64(payloadLen) > uint64(MaxBundlePayloadLen) {
		return 0, nil, fmt.Errorf("%w: payload length %d exceeds limit", ErrInvalidBundle, payloadLen)
	}

	raw := make([]byte, payloadLen)
	if payloadLen > 0 {
		if _, err := io.ReadFull(r, raw); err != nil {
			return 0, nil, fmt.Errorf("read LPB1 payload: %w", err)
		}
	}

	if flags&BundleFlagGzip == 0 {
		return fileIdx, raw, nil
	}

	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return 0, nil, fmt.Errorf("%w: open gzip: %v", ErrInvalidBundle, err)
	}
	defer gz.Close()

	limited := io.LimitReader(gz, MaxBundlePayloadLen+1)
	plain, err := io.ReadAll(limited)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: gunzip payload: %v", ErrInvalidBundle, err)
	}
	if len(plain) > MaxBundlePayloadLen {
		return 0, nil, fmt.Errorf("%w: decompressed payload exceeds limit", ErrInvalidBundle)
	}
	return fileIdx, plain, nil
}
