package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/ljyloi/lanparty/pkg/roomcrypto"
)

const (
	ManifestVersion        = 1
	DefaultChunkSize       = 4 << 20  // 4 MiB
	SmallFileThreshold     = 4 << 20  // 4 MiB
	ShortcutThresholdBytes = 20 << 20 // 20 MiB

	maxManifestScanWorkers = 8
	scanReadBufferSize     = 128 * 1024
)

var (
	// ErrInvalidManifest indicates a malformed or inconsistent transfer manifest.
	ErrInvalidManifest = errors.New("invalid transfer manifest")
)

var incompressibleExts = map[string]struct{}{
	".zip": {}, ".7z": {}, ".rar": {}, ".gz": {}, ".xz": {}, ".zst": {},
	".jar": {}, ".pak": {}, ".mp4": {}, ".mkv": {}, ".webm": {},
	".png": {}, ".jpg": {}, ".jpeg": {}, ".webp": {},
	".ogg": {}, ".mp3": {}, ".flac": {},
	".dds": {}, ".wem": {}, ".pck": {},
}

// ChunkMeta describes one fixed-size slice of a large file in a Manifest.
type ChunkMeta struct {
	Index  int    `json:"index"`
	Offset int64  `json:"offset"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// FileEntry describes a single file within a transfer Manifest.
type FileEntry struct {
	Path         string      `json:"path"`
	Size         int64       `json:"size"`
	MtimeUnix    int64       `json:"mtime_unix"`
	Mode         string      `json:"mode"`
	Compressible bool        `json:"compressible"`
	SHA256       string      `json:"sha256"`
	Chunks       []ChunkMeta `json:"chunks,omitempty"`
}

// IsChunked reports whether this file should be transferred via chunk endpoints rather than LPB1 bundles.
func (e FileEntry) IsChunked() bool {
	return len(e.Chunks) > 0
}

// Manifest describes a file or directory tree ready for P2P transfer or Room Shared Shelf distribution.
type Manifest struct {
	Version    int         `json:"version"`
	TransferID string      `json:"transfer_id"`
	Name       string      `json:"name"`
	Kind       string      `json:"kind"` // "file" | "directory"
	ChunkSize  int64       `json:"chunk_size"`
	TotalBytes int64       `json:"total_bytes"`
	FileCount  int         `json:"file_count"`
	RootHash   string      `json:"root_hash"`
	Entries    []FileEntry `json:"entries"`
}

// IsCompressible reports whether a filename is likely to benefit from gzip compression
// (returns false for known already-compressed archive, media, and game asset formats).
func IsCompressible(filename string) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	_, skip := incompressibleExts[ext]
	return !skip
}

type manifestScanJob struct {
	fullPath string
	relPath  string
	info     os.FileInfo
}

// BuildManifest scans a single regular file or a directory recursively and produces a
// deterministic Manifest with SHA-256 file hashes, per-chunk SHA-256 hashes for large files,
// and an overall RootHash. Symlinks are skipped (or rejected if localPath itself is a symlink).
func BuildManifest(ctx context.Context, transferID, localPath string, chunkSize int64) (*Manifest, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if chunkSize <= 0 {
		chunkSize = DefaultChunkSize
	}

	absPath, err := filepath.Abs(localPath)
	if err != nil {
		return nil, fmt.Errorf("resolve local path: %w", err)
	}
	info, err := os.Lstat(absPath)
	if err != nil {
		return nil, fmt.Errorf("stat local path: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("symlinks are not supported as transfer roots: %w", roomcrypto.ErrUnsafePath)
	}

	baseName := filepath.Base(absPath)
	if _, err := roomcrypto.ValidateRelativePath(baseName); err != nil {
		return nil, fmt.Errorf("invalid transfer name %q: %w", baseName, err)
	}

	m := &Manifest{
		Version:    ManifestVersion,
		TransferID: transferID,
		Name:       baseName,
		ChunkSize:  chunkSize,
	}

	if info.Mode().IsRegular() {
		m.Kind = "file"
		buf := make([]byte, scanReadBufferSize)
		entry, err := scanFileEntry(ctx, absPath, baseName, info, chunkSize, buf)
		if err != nil {
			return nil, err
		}
		m.Entries = []FileEntry{entry}
		m.TotalBytes = entry.Size
		m.FileCount = 1
		m.RootHash = computeRootHash(m)
		return m, nil
	}

	if !info.IsDir() {
		return nil, fmt.Errorf("unsupported file type for %q", localPath)
	}

	m.Kind = "directory"
	var jobs []manifestScanJob

	err = filepath.WalkDir(absPath, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if p == absPath {
			return nil
		}
		// Skip symlinks and irregular entries (including Windows NTFS directory junctions).
		if d.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			relOS, err := filepath.Rel(absPath, p)
			if err != nil {
				return err
			}
			rel := filepath.ToSlash(relOS)
			if _, err := roomcrypto.ValidateRelativePath(rel); err != nil {
				return fmt.Errorf("unsafe directory path %q: %w", rel, err)
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}

		relOS, err := filepath.Rel(absPath, p)
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(relOS)
		cleanRel, err := roomcrypto.ValidateRelativePath(rel)
		if err != nil {
			return fmt.Errorf("unsafe file path %q: %w", rel, err)
		}

		fi, err := d.Info()
		if err != nil {
			return err
		}
		jobs = append(jobs, manifestScanJob{
			fullPath: p,
			relPath:  cleanRel,
			info:     fi,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	entries := make([]FileEntry, len(jobs))
	if len(jobs) > 0 {
		workers := runtime.GOMAXPROCS(0)
		if workers > maxManifestScanWorkers {
			workers = maxManifestScanWorkers
		}
		if workers < 1 {
			workers = 1
		}
		if workers > len(jobs) {
			workers = len(jobs)
		}

		scanCtx, cancelScan := context.WithCancel(ctx)
		defer cancelScan()

		jobCh := make(chan int, len(jobs))
		for i := range jobs {
			jobCh <- i
		}
		close(jobCh)

		var (
			errMu    sync.Mutex
			firstErr error
			wg       sync.WaitGroup
		)
		setErr := func(e error) {
			errMu.Lock()
			if firstErr == nil {
				firstErr = e
				cancelScan()
			}
			errMu.Unlock()
		}

		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				buf := make([]byte, scanReadBufferSize)
				for idx := range jobCh {
					if err := scanCtx.Err(); err != nil {
						setErr(err)
						return
					}
					j := jobs[idx]
					entry, err := scanFileEntry(scanCtx, j.fullPath, j.relPath, j.info, chunkSize, buf)
					if err != nil {
						setErr(err)
						return
					}
					entries[idx] = entry
				}
			}()
		}
		wg.Wait()

		if firstErr != nil {
			return nil, firstErr
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Path < entries[j].Path
	})

	var totalBytes int64
	for _, e := range entries {
		totalBytes += e.Size
	}

	m.Entries = entries
	m.TotalBytes = totalBytes
	m.FileCount = len(entries)
	m.RootHash = computeRootHash(m)
	return m, nil
}

func scanFileEntry(ctx context.Context, fullPath, relPath string, info os.FileInfo, chunkSize int64, buf []byte) (FileEntry, error) {
	f, err := os.Open(fullPath)
	if err != nil {
		return FileEntry{}, fmt.Errorf("open %q: %w", relPath, err)
	}
	defer f.Close()

	size := info.Size()
	fileHasher := sha256.New()
	isLarge := size >= chunkSize

	var chunks []ChunkMeta
	if isLarge {
		chunkCount := int((size + chunkSize - 1) / chunkSize)
		chunks = make([]ChunkMeta, 0, chunkCount)
	}

	if len(buf) == 0 {
		buf = make([]byte, scanReadBufferSize)
	}
	var offset int64
	chunkIndex := 0

	if isLarge {
		for offset < size {
			if err := ctx.Err(); err != nil {
				return FileEntry{}, err
			}
			want := chunkSize
			if remaining := size - offset; remaining < want {
				want = remaining
			}
			chunkHasher := sha256.New()
			var readInChunk int64
			for readInChunk < want {
				if err := ctx.Err(); err != nil {
					return FileEntry{}, err
				}
				toRead := int64(len(buf))
				if left := want - readInChunk; left < toRead {
					toRead = left
				}
				n, rerr := f.Read(buf[:toRead])
				if n > 0 {
					_, _ = fileHasher.Write(buf[:n])
					_, _ = chunkHasher.Write(buf[:n])
					readInChunk += int64(n)
				}
				if rerr != nil {
					if errors.Is(rerr, io.EOF) && readInChunk == want {
						break
					}
					return FileEntry{}, fmt.Errorf("read chunk %d of %q: %w", chunkIndex, relPath, rerr)
				}
			}
			chunks = append(chunks, ChunkMeta{
				Index:  chunkIndex,
				Offset: offset,
				Size:   readInChunk,
				SHA256: hex.EncodeToString(chunkHasher.Sum(nil)),
			})
			offset += readInChunk
			chunkIndex++
		}
		// Ensure file did not grow past its statted size during scanning.
		if extra, rerr := f.Read(buf[:1]); extra > 0 {
			return FileEntry{}, fmt.Errorf("file %q grew during scan (expected %d bytes)", relPath, size)
		} else if rerr != nil && !errors.Is(rerr, io.EOF) {
			return FileEntry{}, fmt.Errorf("verify end of %q: %w", relPath, rerr)
		}
	} else {
		var totalRead int64
		for {
			if err := ctx.Err(); err != nil {
				return FileEntry{}, err
			}
			n, rerr := f.Read(buf)
			if n > 0 {
				_, _ = fileHasher.Write(buf[:n])
				totalRead += int64(n)
				if totalRead > size {
					return FileEntry{}, fmt.Errorf("file %q grew during scan (expected %d bytes)", relPath, size)
				}
			}
			if rerr != nil {
				if errors.Is(rerr, io.EOF) {
					break
				}
				return FileEntry{}, fmt.Errorf("read %q: %w", relPath, rerr)
			}
		}
		if totalRead != size {
			return FileEntry{}, fmt.Errorf("file %q size changed during scan (read %d, expected %d)", relPath, totalRead, size)
		}
	}

	perm := info.Mode().Perm()
	if perm == 0 {
		perm = 0o644
	}
	return FileEntry{
		Path:         relPath,
		Size:         size,
		MtimeUnix:    info.ModTime().Unix(),
		Mode:         fmt.Sprintf("%04o", perm),
		Compressible: IsCompressible(relPath),
		SHA256:       hex.EncodeToString(fileHasher.Sum(nil)),
		Chunks:       chunks,
	}, nil
}

func computeRootHash(m *Manifest) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "v=%d\nkind=%s\nchunk_size=%d\n", m.Version, m.Kind, m.ChunkSize)
	for _, e := range m.Entries {
		_, _ = fmt.Fprintf(h, "f|%s|%d|%s|%s\n", e.Path, e.Size, e.Mode, e.SHA256)
		for _, c := range e.Chunks {
			_, _ = fmt.Fprintf(h, "c|%d|%d|%d|%s\n", c.Index, c.Offset, c.Size, c.SHA256)
		}
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

const (
	MaxChunkSize       = 16 << 20 // 16 MiB upper bound on manifest chunk size
	maxManifestEntries = 200_000
	maxChunksPerFile   = 250_000
)

func isValidHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// ValidateManifest checks structural integrity, RootHash consistency, overflow/memory bounds,
// and validates every entry path against path traversal, drive letters, and Windows reserved device names.
func ValidateManifest(m *Manifest) error {
	if m == nil {
		return fmt.Errorf("%w: nil manifest", ErrInvalidManifest)
	}
	if m.Version != ManifestVersion {
		return fmt.Errorf("%w: unsupported version %d", ErrInvalidManifest, m.Version)
	}
	if m.Kind != "file" && m.Kind != "directory" {
		return fmt.Errorf("%w: invalid kind %q", ErrInvalidManifest, m.Kind)
	}
	if m.Name == "" || strings.ContainsAny(m.Name, "/\\") {
		return fmt.Errorf("%w: invalid manifest name %q", ErrInvalidManifest, m.Name)
	}
	if _, err := roomcrypto.ValidateRelativePath(m.Name); err != nil {
		return fmt.Errorf("%w: unsafe manifest name %q", ErrInvalidManifest, m.Name)
	}
	if m.ChunkSize <= 0 || m.ChunkSize > MaxChunkSize {
		return fmt.Errorf("%w: invalid chunk_size %d", ErrInvalidManifest, m.ChunkSize)
	}
	if m.FileCount != len(m.Entries) {
		return fmt.Errorf("%w: file_count %d != entries %d", ErrInvalidManifest, m.FileCount, len(m.Entries))
	}
	if len(m.Entries) > maxManifestEntries {
		return fmt.Errorf("%w: entry count %d exceeds limit %d", ErrInvalidManifest, len(m.Entries), maxManifestEntries)
	}
	if m.Kind == "file" {
		if len(m.Entries) != 1 || m.Entries[0].Path != m.Name {
			return fmt.Errorf("%w: single-file manifest must contain exactly one entry matching name %q", ErrInvalidManifest, m.Name)
		}
	}

	seen := make(map[string]struct{}, len(m.Entries))
	var sumBytes int64
	for i, e := range m.Entries {
		clean, err := roomcrypto.ValidateRelativePath(e.Path)
		if err != nil {
			return fmt.Errorf("manifest entry %d (%q): %w", i, e.Path, err)
		}
		if clean != e.Path {
			return fmt.Errorf("manifest entry %d (%q) is not normalized: %w", i, e.Path, roomcrypto.ErrUnsafePath)
		}
		lower := strings.ToLower(clean)
		if _, dup := seen[lower]; dup {
			return fmt.Errorf("%w: duplicate entry path %q", ErrInvalidManifest, e.Path)
		}
		seen[lower] = struct{}{}

		if e.Size < 0 {
			return fmt.Errorf("%w: negative size on %q", ErrInvalidManifest, e.Path)
		}
		if !isValidHexSHA256(e.SHA256) {
			return fmt.Errorf("%w: invalid sha256 on %q", ErrInvalidManifest, e.Path)
		}
		if e.Size > (1<<63-1)-sumBytes {
			return fmt.Errorf("%w: total_bytes overflow", ErrInvalidManifest)
		}
		sumBytes += e.Size

		if len(e.Chunks) > 0 {
			if len(e.Chunks) > maxChunksPerFile {
				return fmt.Errorf("%w: chunk count %d exceeds limit on %q", ErrInvalidManifest, len(e.Chunks), e.Path)
			}
			var expectedOffset int64
			for ci, c := range e.Chunks {
				if c.Index != ci {
					return fmt.Errorf("%w: chunk index mismatch on %q", ErrInvalidManifest, e.Path)
				}
				if c.Offset != expectedOffset || c.Size <= 0 || c.Size > m.ChunkSize {
					return fmt.Errorf("%w: invalid chunk offset/size on %q chunk %d", ErrInvalidManifest, e.Path, ci)
				}
				if !isValidHexSHA256(c.SHA256) {
					return fmt.Errorf("%w: invalid chunk sha256 on %q chunk %d", ErrInvalidManifest, e.Path, ci)
				}
				if c.Size > (1<<63-1)-expectedOffset {
					return fmt.Errorf("%w: chunk offset overflow on %q", ErrInvalidManifest, e.Path)
				}
				expectedOffset += c.Size
			}
			if expectedOffset != e.Size {
				return fmt.Errorf("%w: chunk sizes sum %d != file size %d on %q", ErrInvalidManifest, expectedOffset, e.Size, e.Path)
			}
		} else if e.Size > MaxBundlePayloadLen {
			return fmt.Errorf("%w: unchunked file %q size %d exceeds limit %d", ErrInvalidManifest, e.Path, e.Size, MaxBundlePayloadLen)
		}
	}
	if sumBytes != m.TotalBytes {
		return fmt.Errorf("%w: total_bytes %d != sum %d", ErrInvalidManifest, m.TotalBytes, sumBytes)
	}
	if wantRoot := computeRootHash(m); m.RootHash != wantRoot {
		return fmt.Errorf("%w: root_hash mismatch", ErrInvalidManifest)
	}
	return nil
}

// ParseFileMode parses an octal mode string like "0644" with a safe fallback.
func ParseFileMode(modeStr string) os.FileMode {
	if modeStr == "" {
		return 0o644
	}
	v, err := strconv.ParseUint(modeStr, 8, 32)
	if err != nil || v == 0 {
		return 0o644
	}
	return os.FileMode(v) & os.ModePerm
}
