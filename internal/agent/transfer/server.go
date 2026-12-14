package transfer

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ljyloi/lanparty/pkg/roomcrypto"
)

const (
	// TransferTokenHeader carries the one-time secret grant token on every transfer HTTP request.
	TransferTokenHeader = "X-LP-Transfer-Token"

	// DefaultMaxConcurrentDownloads is the default cap on simultaneous remote downloader sessions.
	DefaultMaxConcurrentDownloads = 3

	// DefaultGrantTTL is the default validity window for a transfer grant token.
	DefaultGrantTTL = 2 * time.Hour

	bundlePrecheckMaxBytes = 16 << 20
	maxBundleRequestBody   = 4 << 20
	maxRequestsPerToken    = 8
	maxBundleFilesPerReq   = 256
	serverIdleTimeout      = 60 * time.Second
	serverRequestTimeout   = 2 * time.Minute
)

var (
	// ErrInvalidBindIP is returned when Serve is called with an empty or unspecified (0.0.0.0 / ::) address.
	ErrInvalidBindIP = errors.New("transfer server must bind to a specific virtual IP, never 0.0.0.0")
)

// ActivityHook is invoked by Server whenever payload bytes are served for a valid grant
// (and with bytesServed == 0 on manifest requests for shortcut keepalive).
type ActivityHook func(grant Grant, bytesServed int64)

// Grant authorizes a remote peer holding Token to pull files described by Manifest from BasePath.
type Grant struct {
	Token         string
	TransferID    string
	ShareID       string
	BasePath      string
	Manifest      *Manifest
	MaxConcurrent int
	TTL           time.Duration
	ExpiresAt     time.Time
	PeerID        uint64
	OnActivity    func(token string, peerID uint64, bytesServed int64)
}

type storedGrant struct {
	grant        Grant
	key          [32]byte
	ttl          time.Duration
	expiresAt    time.Time
	manifestJSON []byte
	manifestGzip []byte
}

type activeDownload struct {
	requests int
	shareID  string
}

// Server serves transfer manifests, chunks, and LPB1 small-file bundles strictly on the
// agent's virtual IP (or 127.0.0.1 in tests), never on 0.0.0.0.
type Server struct {
	mu            sync.RWMutex
	maxConcurrent int
	grants        map[[32]byte]*storedGrant
	activeTokens  map[[32]byte]*activeDownload
	uploadLimiter *RateLimiter
	activityHook  ActivityHook

	listener net.Listener
	httpSrv  *http.Server
	bindIP   string
	port     uint16
	closed   bool
}

// NewServer creates a transfer HTTP server with the given max concurrent download sessions.
func NewServer(maxConcurrent int) *Server {
	if maxConcurrent <= 0 {
		maxConcurrent = DefaultMaxConcurrentDownloads
	}
	return &Server{
		maxConcurrent: maxConcurrent,
		grants:        make(map[[32]byte]*storedGrant),
		activeTokens:  make(map[[32]byte]*activeDownload),
		uploadLimiter: NewRateLimiter(0),
	}
}

// SetActivityHook registers a server-wide callback fired whenever chunks, bundles, or manifests are served.
func (s *Server) SetActivityHook(fn ActivityHook) {
	s.mu.Lock()
	s.activityHook = fn
	s.mu.Unlock()
}

// Serve binds the HTTP server exclusively to bindIP on an ephemeral TCP port and starts serving.
// Calling Serve with "", "0.0.0.0", or "::" is explicitly rejected.
func (s *Server) Serve(bindIP string) (uint16, error) {
	ip := net.ParseIP(strings.TrimSpace(bindIP))
	if ip == nil || ip.IsUnspecified() {
		return 0, fmt.Errorf("%w: got %q", ErrInvalidBindIP, bindIP)
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0, errors.New("transfer server closed")
	}
	if s.listener != nil {
		port := s.port
		s.mu.Unlock()
		return port, nil
	}

	ln, err := net.Listen("tcp", net.JoinHostPort(ip.String(), "0"))
	if err != nil {
		s.mu.Unlock()
		return 0, fmt.Errorf("listen on %s: %w", ip.String(), err)
	}
	tcpAddr := ln.Addr().(*net.TCPAddr)

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/manifest", s.handleManifest)
	mux.HandleFunc("/v1/chunk", s.handleChunk)
	mux.HandleFunc("/v1/bundle", s.handleBundle)

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       serverIdleTimeout,
	}
	s.listener = ln
	s.httpSrv = srv
	s.bindIP = ip.String()
	s.port = uint16(tcpAddr.Port)
	port := s.port
	s.mu.Unlock()

	go func() {
		_ = srv.Serve(ln)
	}()
	return port, nil
}

// BindIP returns the IP address the server is bound to.
func (s *Server) BindIP() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.bindIP
}

// Port returns the ephemeral TCP port the server is listening on.
func (s *Server) Port() uint16 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.port
}

// BaseURL returns the HTTP base URL (e.g. "http://10.10.0.2:49152") once Serve has started.
func (s *Server) BaseURL() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.bindIP == "" || s.port == 0 {
		return ""
	}
	return "http://" + net.JoinHostPort(s.bindIP, strconv.Itoa(int(s.port)))
}

// SetUploadRateLimit dynamically adjusts the server's aggregate upload rate limit (<= 0 unlimited).
func (s *Server) SetUploadRateLimit(bytesPerSec int64) {
	s.uploadLimiter.SetLimit(bytesPerSec)
}

// UploadRateLimit returns the current upload rate limit in bytes/sec.
func (s *Server) UploadRateLimit() int64 {
	return s.uploadLimiter.Limit()
}

// MaxConcurrent returns the configured maximum concurrent download sessions.
func (s *Server) MaxConcurrent() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.maxConcurrent
}

// ActiveDownloadCount returns the number of distinct download sessions currently transferring.
func (s *Server) ActiveDownloadCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.activeTokens)
}

// ActiveDownloadsByShare returns the number of active remote download sessions grouped by ShareID.
func (s *Server) ActiveDownloadsByShare() map[string]int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]int)
	for _, ad := range s.activeTokens {
		if ad.shareID != "" {
			out[ad.shareID]++
		}
	}
	return out
}

// RegisterGrant registers an active download grant with a sliding TTL and returns its secret token.
func (s *Server) RegisterGrant(g Grant) (string, error) {
	if g.Manifest == nil {
		return "", errors.New("grant requires non-nil manifest")
	}
	if g.BasePath == "" {
		return "", errors.New("grant requires non-empty base path")
	}
	if g.Token == "" {
		tok, err := generateRandomToken(32)
		if err != nil {
			return "", fmt.Errorf("generate transfer token: %w", err)
		}
		g.Token = tok
	}

	rawManifest, err := json.Marshal(g.Manifest)
	if err != nil {
		return "", fmt.Errorf("marshal grant manifest: %w", err)
	}
	var gzManifest []byte
	if len(rawManifest) >= BundleGzipMinSize {
		var buf bytes.Buffer
		if gz, gerr := gzip.NewWriterLevel(&buf, gzip.BestSpeed); gerr == nil {
			if _, werr := gz.Write(rawManifest); werr == nil && gz.Close() == nil && buf.Len() < len(rawManifest) {
				gzManifest = buf.Bytes()
			}
		}
	}

	now := time.Now()
	ttl := g.TTL
	if ttl <= 0 {
		if !g.ExpiresAt.IsZero() {
			if rem := g.ExpiresAt.Sub(now); rem > 0 {
				ttl = rem
			}
		} else {
			ttl = DefaultGrantTTL
		}
	}
	if g.ExpiresAt.IsZero() {
		g.ExpiresAt = now.Add(ttl)
	}
	g.TTL = ttl
	if g.MaxConcurrent <= 0 {
		g.MaxConcurrent = s.MaxConcurrent()
	}

	key := sha256.Sum256([]byte(g.Token))
	s.mu.Lock()
	s.pruneExpiredLocked(now)
	s.grants[key] = &storedGrant{
		grant:        g,
		key:          key,
		ttl:          ttl,
		expiresAt:    g.ExpiresAt,
		manifestJSON: rawManifest,
		manifestGzip: gzManifest,
	}
	s.mu.Unlock()
	return g.Token, nil
}

// RevokeGrant removes a grant by its token.
func (s *Server) RevokeGrant(token string) {
	if token == "" {
		return
	}
	key := sha256.Sum256([]byte(token))
	s.mu.Lock()
	delete(s.grants, key)
	s.mu.Unlock()
}

// RevokeByTransferID revokes all grants associated with transferID.
func (s *Server) RevokeByTransferID(transferID string) {
	if transferID == "" {
		return
	}
	s.mu.Lock()
	for k, sg := range s.grants {
		if sg.grant.TransferID == transferID {
			delete(s.grants, k)
		}
	}
	s.mu.Unlock()
}

// RevokeByShareID revokes all grants associated with shareID.
func (s *Server) RevokeByShareID(shareID string) {
	if shareID == "" {
		return
	}
	s.mu.Lock()
	for k, sg := range s.grants {
		if sg.grant.ShareID == shareID {
			delete(s.grants, k)
		}
	}
	s.mu.Unlock()
}

// Close shuts down the HTTP listener and revokes all grants.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	srv := s.httpSrv
	ln := s.listener
	s.httpSrv = nil
	s.listener = nil
	s.grants = make(map[[32]byte]*storedGrant)
	s.mu.Unlock()

	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			_ = srv.Close()
		}
	}
	if ln != nil {
		_ = ln.Close()
	}
	return nil
}

func (s *Server) pruneExpiredLocked(now time.Time) {
	for k, sg := range s.grants {
		if now.After(sg.expiresAt) {
			delete(s.grants, k)
		}
	}
}

func (s *Server) authenticate(r *http.Request) (Grant, [32]byte, []byte, []byte, bool) {
	rawToken := r.Header.Get(TransferTokenHeader)
	if rawToken == "" {
		return Grant{}, [32]byte{}, nil, nil, false
	}
	key := sha256.Sum256([]byte(rawToken))
	now := time.Now()

	s.mu.Lock()
	sg, ok := s.grants[key]
	if !ok || sg == nil {
		s.mu.Unlock()
		return Grant{}, [32]byte{}, nil, nil, false
	}
	if subtle.ConstantTimeCompare([]byte(rawToken), []byte(sg.grant.Token)) != 1 {
		s.mu.Unlock()
		return Grant{}, [32]byte{}, nil, nil, false
	}
	if now.After(sg.expiresAt) {
		delete(s.grants, key)
		s.mu.Unlock()
		return Grant{}, [32]byte{}, nil, nil, false
	}
	// Sliding Grant TTL: extend expiry on every valid authenticated request so
	// large multi-hour game transfers never expire mid-transfer.
	if sg.ttl > 0 {
		sg.expiresAt = now.Add(sg.ttl)
		sg.grant.ExpiresAt = sg.expiresAt
	}
	g := sg.grant
	rawManifest := sg.manifestJSON
	gzManifest := sg.manifestGzip
	s.mu.Unlock()
	return g, key, rawManifest, gzManifest, true
}

func (s *Server) notifyActivity(g Grant, bytesServed int64) {
	if g.OnActivity != nil {
		g.OnActivity(g.Token, g.PeerID, bytesServed)
	}
	s.mu.RLock()
	hook := s.activityHook
	s.mu.RUnlock()
	if hook != nil {
		hook(g, bytesServed)
	}
}

func (s *Server) acquireDownloadSlot(key [32]byte, shareID string, grantMax int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if ad, exists := s.activeTokens[key]; exists && ad.requests > 0 {
		if ad.requests >= maxRequestsPerToken {
			return false
		}
		ad.requests++
		return true
	}
	limit := s.maxConcurrent
	if grantMax > 0 && grantMax < limit {
		limit = grantMax
	}
	if len(s.activeTokens) >= limit {
		return false
	}
	s.activeTokens[key] = &activeDownload{
		requests: 1,
		shareID:  shareID,
	}
	return true
}

func (s *Server) releaseDownloadSlot(key [32]byte) {
	s.mu.Lock()
	if ad, exists := s.activeTokens[key]; exists {
		if ad.requests <= 1 {
			delete(s.activeTokens, key)
		} else {
			ad.requests--
		}
	}
	s.mu.Unlock()
}

func (s *Server) handleManifest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(serverRequestTimeout))

	g, _, raw, gzRaw, ok := s.authenticate(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	s.notifyActivity(g, 0)

	if len(raw) == 0 {
		var err error
		raw, err = json.Marshal(g.Manifest)
		if err != nil {
			http.Error(w, "marshal manifest failed", http.StatusInternalServerError)
			return
		}
	}

	w.Header().Set("Content-Type", "application/json")
	if acceptsGzip(r) && len(gzRaw) > 0 {
		w.Header().Set("Content-Encoding", "gzip")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(gzRaw)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

const serverIdleWriteTimeout = 30 * time.Second

type activityWriter struct {
	dst             io.Writer
	rc              *http.ResponseController
	idleTimeout     time.Duration
	wireTotal       int64
	logicalTotal    int64
	wireWritten     int64
	logicalReported int64
	onBytes         func(delta int64)
}

func (a *activityWriter) Write(p []byte) (int, error) {
	if a.rc != nil && a.idleTimeout > 0 {
		_ = a.rc.SetWriteDeadline(time.Now().Add(a.idleTimeout))
	}
	n, err := a.dst.Write(p)
	if n > 0 && a.onBytes != nil {
		a.wireWritten += int64(n)
		var targetLogical int64
		if a.wireTotal <= 0 || a.wireWritten >= a.wireTotal {
			targetLogical = a.logicalTotal
		} else {
			targetLogical = (a.wireWritten * a.logicalTotal) / a.wireTotal
		}
		if delta := targetLogical - a.logicalReported; delta > 0 {
			a.logicalReported += delta
			a.onBytes(delta)
		}
	}
	return n, err
}

func (s *Server) handleChunk(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(serverIdleWriteTimeout))

	g, key, _, _, ok := s.authenticate(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if !s.acquireDownloadSlot(key, g.ShareID, g.MaxConcurrent) {
		w.Header().Set("Retry-After", "1")
		http.Error(w, "max concurrent downloads reached", http.StatusServiceUnavailable)
		return
	}
	defer s.releaseDownloadSlot(key)

	fileIdx, err := strconv.Atoi(r.URL.Query().Get("file"))
	if err != nil || fileIdx < 0 || fileIdx >= len(g.Manifest.Entries) {
		http.Error(w, "invalid file index", http.StatusBadRequest)
		return
	}
	chunkIdx, err := strconv.Atoi(r.URL.Query().Get("chunk"))
	entry := g.Manifest.Entries[fileIdx]
	if err != nil || chunkIdx < 0 || chunkIdx >= len(entry.Chunks) {
		http.Error(w, "invalid chunk index", http.StatusBadRequest)
		return
	}
	chunk := entry.Chunks[chunkIdx]

	fullPath, err := resolveGrantFilePath(g, entry.Path)
	if err != nil {
		http.Error(w, "unsafe file path", http.StatusForbidden)
		return
	}

	data, changed, err := readAndVerifyChunk(fullPath, entry.Size, chunk)
	if changed {
		http.Error(w, "file modified on sender", http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, "read chunk failed", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	payload := data
	if entry.Compressible && acceptsGzip(r) && len(data) >= BundleGzipMinSize {
		var buf bytes.Buffer
		gz, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
		if err == nil {
			if _, werr := gz.Write(data); werr == nil && gz.Close() == nil && buf.Len() < len(data) {
				payload = buf.Bytes()
				w.Header().Set("Content-Encoding", "gzip")
			}
		}
	}

	w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
	w.WriteHeader(http.StatusOK)

	if len(payload) == 0 {
		s.notifyActivity(g, 0)
		return
	}
	aw := &activityWriter{
		dst:          w,
		rc:           rc,
		idleTimeout:  serverIdleWriteTimeout,
		wireTotal:    int64(len(payload)),
		logicalTotal: int64(len(data)),
		onBytes: func(delta int64) {
			s.notifyActivity(g, delta)
		},
	}
	lw := s.uploadLimiter.WrapWriter(r.Context(), aw)
	_, _ = lw.Write(payload)
}

type bundleRequest struct {
	Files []int `json:"files"`
}

func (s *Server) handleBundle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(15 * time.Second))
	_ = rc.SetWriteDeadline(time.Now().Add(serverIdleWriteTimeout))

	g, key, _, _, ok := s.authenticate(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	var req bundleRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBundleRequestBody)).Decode(&req); err != nil {
		http.Error(w, "invalid bundle request", http.StatusBadRequest)
		return
	}
	if len(req.Files) == 0 {
		http.Error(w, "empty file list", http.StatusBadRequest)
		return
	}
	if len(req.Files) > maxBundleFilesPerReq {
		http.Error(w, "too many files in bundle request", http.StatusBadRequest)
		return
	}

	entries := g.Manifest.Entries
	seen := make(map[int]struct{}, len(req.Files))
	for _, idx := range req.Files {
		if idx < 0 || idx >= len(entries) {
			http.Error(w, "file index out of range", http.StatusBadRequest)
			return
		}
		if _, dup := seen[idx]; dup {
			http.Error(w, "duplicate file index in bundle", http.StatusBadRequest)
			return
		}
		seen[idx] = struct{}{}
		entry := entries[idx]
		if entry.IsChunked() || entry.Size > bundlePrecheckMaxBytes || entry.Size > MaxBundlePayloadLen {
			http.Error(w, "file too large for bundle", http.StatusBadRequest)
			return
		}
	}

	if !s.acquireDownloadSlot(key, g.ShareID, g.MaxConcurrent) {
		w.Header().Set("Retry-After", "1")
		http.Error(w, "max concurrent downloads reached", http.StatusServiceUnavailable)
		return
	}
	defer s.releaseDownloadSlot(key)

	// Pre-verify up to bundlePrecheckMaxBytes before writing HTTP 200 so modified files
	// cleanly yield 409 Conflict for standard client batches while strictly bounding memory.
	type readyEntry struct {
		idx          int
		data         []byte
		compressible bool
	}
	var preloaded []readyEntry
	var preloadedBytes int64
	streamFrom := len(req.Files)

	for i, idx := range req.Files {
		entry := entries[idx]
		if preloadedBytes+entry.Size > bundlePrecheckMaxBytes {
			streamFrom = i
			break
		}
		fullPath, err := resolveGrantFilePath(g, entry.Path)
		if err != nil {
			http.Error(w, "unsafe file path", http.StatusForbidden)
			return
		}
		data, changed, err := readAndVerifyWholeFile(fullPath, entry)
		if changed {
			http.Error(w, "file modified on sender", http.StatusConflict)
			return
		}
		if err != nil {
			http.Error(w, "read file failed", http.StatusInternalServerError)
			return
		}
		preloaded = append(preloaded, readyEntry{
			idx:          idx,
			data:         data,
			compressible: entry.Compressible,
		})
		preloadedBytes += entry.Size
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)

	bw := &activityWriter{
		dst:         w,
		rc:          rc,
		idleTimeout: serverIdleWriteTimeout,
	}
	lw := s.uploadLimiter.WrapWriter(r.Context(), bw)
	for _, item := range preloaded {
		if _, err := WriteBundleEntry(lw, uint32(item.idx), item.data, item.compressible); err != nil {
			return
		}
		s.notifyActivity(g, int64(len(item.data)))
	}

	for i := streamFrom; i < len(req.Files); i++ {
		if r.Context().Err() != nil {
			return
		}
		idx := req.Files[i]
		entry := entries[idx]
		fullPath, err := resolveGrantFilePath(g, entry.Path)
		if err != nil {
			return
		}
		data, changed, err := readAndVerifyWholeFile(fullPath, entry)
		if changed || err != nil {
			// Status 200 already sent; abort connection by panicking with http.ErrAbortHandler
			// so the client detects a truncated stream instead of accepting partial data.
			panic(http.ErrAbortHandler)
		}
		if _, err := WriteBundleEntry(lw, uint32(idx), data, entry.Compressible); err != nil {
			return
		}
		s.notifyActivity(g, int64(len(data)))
	}
}

func resolveGrantFilePath(g Grant, entryPath string) (string, error) {
	if g.Manifest.Kind == "file" {
		if entryPath != g.Manifest.Name {
			return "", roomcrypto.ErrUnsafePath
		}
		return g.BasePath, nil
	}
	return roomcrypto.SafeJoinPath(g.BasePath, entryPath)
}

func readAndVerifyChunk(fullPath string, expectedFileSize int64, chunk ChunkMeta) ([]byte, bool, error) {
	lst, err := os.Lstat(fullPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, true, err
		}
		return nil, false, err
	}
	if lst.Mode()&os.ModeSymlink != 0 || !lst.Mode().IsRegular() {
		return nil, true, roomcrypto.ErrUnsafePath
	}

	f, err := os.Open(fullPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, true, err
		}
		return nil, false, err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if !st.Mode().IsRegular() || st.Size() != expectedFileSize {
		return nil, true, nil
	}

	buf := make([]byte, chunk.Size)
	n, err := f.ReadAt(buf, chunk.Offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, false, err
	}
	if int64(n) != chunk.Size {
		return nil, true, nil
	}

	sum := sha256.Sum256(buf)
	if hex.EncodeToString(sum[:]) != chunk.SHA256 {
		return nil, true, nil
	}
	return buf, false, nil
}

func readAndVerifyWholeFile(fullPath string, entry FileEntry) ([]byte, bool, error) {
	lst, err := os.Lstat(fullPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, true, err
		}
		return nil, false, err
	}
	if lst.Mode()&os.ModeSymlink != 0 || !lst.Mode().IsRegular() {
		return nil, true, roomcrypto.ErrUnsafePath
	}

	f, err := os.Open(fullPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, true, err
		}
		return nil, false, err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if !st.Mode().IsRegular() || st.Size() != entry.Size {
		return nil, true, nil
	}

	data := make([]byte, entry.Size)
	if entry.Size > 0 {
		if _, err := io.ReadFull(f, data); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil, true, nil
			}
			return nil, false, err
		}
	}

	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != entry.SHA256 {
		return nil, true, nil
	}
	return data, false, nil
}

func acceptsGzip(r *http.Request) bool {
	return strings.Contains(strings.ToLower(r.Header.Get("Accept-Encoding")), "gzip")
}

func generateRandomToken(numBytes int) (string, error) {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
