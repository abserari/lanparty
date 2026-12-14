package transfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ljyloi/lanparty/internal/agent/netstack"
	"github.com/ljyloi/lanparty/pkg/protocol"
	"github.com/ljyloi/lanparty/pkg/roomcrypto"
)

func writeDeterministicFile(t *testing.T, path string, size int, seed int64, repeatableText bool) []byte {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	data := make([]byte, size)
	if repeatableText {
		line := fmt.Sprintf("lanparty-config-seed=%d-setting=true-value=abcdef0123456789\n", seed)
		for off := 0; off < size; {
			off += copy(data[off:], line)
		}
	} else {
		rng := rand.New(rand.NewSource(seed))
		_, _ = rng.Read(data)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return data
}

func assertDirMatches(t *testing.T, srcDir, dstDir string) {
	t.Helper()
	srcManifest, err := BuildManifest(context.Background(), "verify-src", srcDir, DefaultChunkSize)
	if err != nil {
		t.Fatalf("BuildManifest src: %v", err)
	}
	dstManifest, err := BuildManifest(context.Background(), "verify-dst", dstDir, DefaultChunkSize)
	if err != nil {
		t.Fatalf("BuildManifest dst: %v", err)
	}
	if srcManifest.FileCount != dstManifest.FileCount {
		t.Fatalf("file count mismatch: src=%d dst=%d", srcManifest.FileCount, dstManifest.FileCount)
	}
	if srcManifest.TotalBytes != dstManifest.TotalBytes {
		t.Fatalf("total bytes mismatch: src=%d dst=%d", srcManifest.TotalBytes, dstManifest.TotalBytes)
	}
	if srcManifest.RootHash != dstManifest.RootHash {
		t.Fatalf("root hash mismatch: src=%s dst=%s", srcManifest.RootHash, dstManifest.RootHash)
	}
	for i := range srcManifest.Entries {
		se := srcManifest.Entries[i]
		de := dstManifest.Entries[i]
		if se.Path != de.Path || se.Size != de.Size || se.SHA256 != de.SHA256 {
			t.Fatalf("entry %d mismatch: src=%+v dst=%+v", i, se, de)
		}
	}
}

func TestServerRejectsUnspecifiedBindIP(t *testing.T) {
	srv := NewServer(3)
	defer srv.Close()

	for _, bad := range []string{"", "0.0.0.0", "::", "not-an-ip"} {
		if _, err := srv.Serve(bad); !errors.Is(err, ErrInvalidBindIP) {
			t.Fatalf("Serve(%q) err = %v, want ErrInvalidBindIP", bad, err)
		}
	}
}

func TestBundleRoundTripAndGzip(t *testing.T) {
	var buf bytes.Buffer
	textPayload := bytes.Repeat([]byte("key = value\n# minecraft modpack config\n"), 64)
	binPayload := make([]byte, 1024)
	for i := range binPayload {
		binPayload[i] = byte((i * 37) % 251)
	}

	n1, err := WriteBundleEntry(&buf, 3, textPayload, true)
	if err != nil {
		t.Fatalf("WriteBundleEntry compressible: %v", err)
	}
	if n1 >= len(textPayload) {
		t.Fatalf("expected compressible payload to shrink with gzip: written=%d plain=%d", n1, len(textPayload))
	}
	if _, err := WriteBundleEntry(&buf, 7, binPayload, false); err != nil {
		t.Fatalf("WriteBundleEntry incompressible: %v", err)
	}
	if _, err := WriteBundleEntry(&buf, 9, []byte{}, true); err != nil {
		t.Fatalf("WriteBundleEntry empty: %v", err)
	}

	r := bytes.NewReader(buf.Bytes())
	idx, data, err := ReadBundleEntry(r)
	if err != nil || idx != 3 || !bytes.Equal(data, textPayload) {
		t.Fatalf("entry 1 mismatch: idx=%d err=%v len=%d", idx, err, len(data))
	}
	idx, data, err = ReadBundleEntry(r)
	if err != nil || idx != 7 || !bytes.Equal(data, binPayload) {
		t.Fatalf("entry 2 mismatch: idx=%d err=%v len=%d", idx, err, len(data))
	}
	idx, data, err = ReadBundleEntry(r)
	if err != nil || idx != 9 || len(data) != 0 {
		t.Fatalf("entry 3 mismatch: idx=%d err=%v len=%d", idx, err, len(data))
	}
	_, _, err = ReadBundleEntry(r)
	if !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF after last entry, got %v", err)
	}
}

func TestMixedDirectoryTransfer100SmallAnd2LargeFiles(t *testing.T) {
	srcDir := filepath.Join(t.TempDir(), "modpack")
	dstDir := filepath.Join(t.TempDir(), "received")

	// 100 small files across nested directories (mix of compressible text & incompressible .jar/.png).
	for i := 0; i < 100; i++ {
		if i%2 == 0 {
			p := filepath.Join(srcDir, "config", fmt.Sprintf("cfg_%03d.toml", i))
			writeDeterministicFile(t, p, 1024+i*17, int64(1000+i), true)
		} else {
			p := filepath.Join(srcDir, "mods", fmt.Sprintf("mod_%03d.jar", i))
			writeDeterministicFile(t, p, 2048+i*31, int64(2000+i), false)
		}
	}

	// 2 large multi-chunk files (>= 4 MiB each, spanning multiple 4 MiB chunks).
	writeDeterministicFile(t, filepath.Join(srcDir, "assets", "world_data.pak"), (9<<20)+12345, 9001, false)
	writeDeterministicFile(t, filepath.Join(srcDir, "assets", "dialogue_dump.txt"), (8<<20)+54321, 9002, true)

	manifest, err := BuildManifest(context.Background(), "tr_mixed", srcDir, DefaultChunkSize)
	if err != nil {
		t.Fatalf("BuildManifest: %v", err)
	}
	if manifest.FileCount != 102 {
		t.Fatalf("FileCount = %d, want 102", manifest.FileCount)
	}

	srv := NewServer(3)
	defer srv.Close()
	if _, err := srv.Serve("127.0.0.1"); err != nil {
		t.Fatalf("Server.Serve: %v", err)
	}
	tok, err := srv.RegisterGrant(Grant{
		TransferID: "tr_mixed",
		BasePath:   srcDir,
		Manifest:   manifest,
	})
	if err != nil {
		t.Fatalf("RegisterGrant: %v", err)
	}

	client := NewClient()
	var progressEvents atomic.Int32
	res, err := client.Pull(context.Background(), PullOptions{
		TransferID:  "tr_mixed",
		BaseURL:     srv.BaseURL(),
		Token:       tok,
		DestDir:     dstDir,
		Concurrency: 4,
		PathLabel:   "🟢 LAN 直连",
		OnProgress: func(Progress) {
			progressEvents.Add(1)
		},
	})
	if err != nil {
		t.Fatalf("Client.Pull: %v", err)
	}
	if res.TotalFiles != 102 || res.TransferredBytes != manifest.TotalBytes || res.SkippedBytes != 0 {
		t.Fatalf("unexpected PullResult: %+v", res)
	}
	if progressEvents.Load() == 0 {
		t.Fatalf("expected progress callbacks during pull")
	}

	assertDirMatches(t, srcDir, dstDir)
}

func TestResumeAfterMidTransferCancellation(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := t.TempDir()

	// Use 256 KiB chunk size with a 2 MiB file (8 chunks) so we can deterministically cancel midway.
	const chunkSize = 256 << 10
	srcFile := filepath.Join(srcDir, "big_patch.bin")
	writeDeterministicFile(t, srcFile, 2<<20, 7777, false)

	manifest, err := BuildManifest(context.Background(), "tr_resume", srcFile, chunkSize)
	if err != nil {
		t.Fatalf("BuildManifest: %v", err)
	}
	if len(manifest.Entries) != 1 || len(manifest.Entries[0].Chunks) != 8 {
		t.Fatalf("expected 1 file with 8 chunks, got %+v", manifest.Entries)
	}

	srv := NewServer(3)
	defer srv.Close()
	if _, err := srv.Serve("127.0.0.1"); err != nil {
		t.Fatalf("Server.Serve: %v", err)
	}
	tok, err := srv.RegisterGrant(Grant{
		TransferID: "tr_resume",
		BasePath:   srcFile,
		Manifest:   manifest,
	})
	if err != nil {
		t.Fatalf("RegisterGrant: %v", err)
	}

	client := NewClient()
	ctx1, cancel1 := context.WithCancel(context.Background())

	// Concurrency 1 with OnTouch canceling after >= 2 chunks transferred so .lp-part & .lp-state remain.
	var sawChunks atomic.Int32
	_, err = client.Pull(ctx1, PullOptions{
		TransferID:  "tr_resume",
		BaseURL:     srv.BaseURL(),
		Token:       tok,
		DestDir:     dstDir,
		Concurrency: 1,
		Limiter:     NewRateLimiter(1 << 20), // pace gently so cancel hits cleanly mid-transfer
		OnProgress: func(p Progress) {
			if p.TransferredBytes >= 2*chunkSize && sawChunks.CompareAndSwap(0, 1) {
				cancel1()
			}
		},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on mid-transfer cancel, got %v", err)
	}

	targetPath := filepath.Join(dstDir, "big_patch.bin")
	partPath := targetPath + ".lp-part"
	statePath := targetPath + ".lp-state"

	if _, err := os.Stat(partPath); err != nil {
		t.Fatalf("expected .lp-part to persist after cancel: %v", err)
	}
	if _, err := os.Stat(statePath); err != nil {
		t.Fatalf("expected .lp-state to persist after cancel: %v", err)
	}

	// Resume pull into the same dstDir.
	res, err := client.Pull(context.Background(), PullOptions{
		TransferID:  "tr_resume",
		BaseURL:     srv.BaseURL(),
		Token:       tok,
		DestDir:     dstDir,
		Concurrency: 4,
	})
	if err != nil {
		t.Fatalf("resumed Pull failed: %v", err)
	}
	if res.SkippedChunks < 2 {
		t.Fatalf("expected SkippedChunks >= 2 on resume, got %d", res.SkippedChunks)
	}
	if res.SkippedBytes < 2*chunkSize {
		t.Fatalf("expected SkippedBytes >= %d on resume, got %d", 2*chunkSize, res.SkippedBytes)
	}
	if res.TransferredBytes+res.SkippedBytes != manifest.TotalBytes {
		t.Fatalf("transferred(%d) + skipped(%d) != total(%d)", res.TransferredBytes, res.SkippedBytes, manifest.TotalBytes)
	}

	// Temp files must be cleaned up upon completion.
	if _, err := os.Stat(partPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected .lp-part removed after completion")
	}
	if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected .lp-state removed after completion")
	}

	srcBytes, _ := os.ReadFile(srcFile)
	dstBytes, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatalf("read resumed target: %v", err)
	}
	if !bytes.Equal(srcBytes, dstBytes) {
		t.Fatalf("resumed file bytes do not match source")
	}
}

func TestModIncrementalSync50FilesModify1(t *testing.T) {
	srcDir := filepath.Join(t.TempDir(), "mc_mods")
	dstDir := filepath.Join(t.TempDir(), "local_mc_mods")

	for i := 0; i < 50; i++ {
		p := filepath.Join(srcDir, "mods", fmt.Sprintf("mod_%02d.jar", i))
		writeDeterministicFile(t, p, 4096+i*100, int64(5000+i), false)
	}

	srv := NewServer(3)
	defer srv.Close()
	if _, err := srv.Serve("127.0.0.1"); err != nil {
		t.Fatalf("Server.Serve: %v", err)
	}

	m1, err := BuildManifest(context.Background(), "tr_mod_v1", srcDir, DefaultChunkSize)
	if err != nil {
		t.Fatalf("BuildManifest v1: %v", err)
	}
	tok1, err := srv.RegisterGrant(Grant{TransferID: "tr_mod_v1", BasePath: srcDir, Manifest: m1})
	if err != nil {
		t.Fatalf("RegisterGrant v1: %v", err)
	}

	client := NewClient()
	res1, err := client.Pull(context.Background(), PullOptions{
		TransferID: "tr_mod_v1",
		BaseURL:    srv.BaseURL(),
		Token:      tok1,
		DestDir:    dstDir,
	})
	if err != nil {
		t.Fatalf("initial pull: %v", err)
	}
	if res1.SkippedFiles != 0 || res1.TotalFiles != 50 {
		t.Fatalf("unexpected initial pull result: %+v", res1)
	}

	// Modify 1 file in the 50-file modpack directory.
	modifiedPath := filepath.Join(srcDir, "mods", "mod_23.jar")
	modifiedData := writeDeterministicFile(t, modifiedPath, 8192, 99999, false)

	m2, err := BuildManifest(context.Background(), "tr_mod_v2", srcDir, DefaultChunkSize)
	if err != nil {
		t.Fatalf("BuildManifest v2: %v", err)
	}
	tok2, err := srv.RegisterGrant(Grant{TransferID: "tr_mod_v2", BasePath: srcDir, Manifest: m2})
	if err != nil {
		t.Fatalf("RegisterGrant v2: %v", err)
	}

	res2, err := client.Pull(context.Background(), PullOptions{
		TransferID: "tr_mod_v2",
		BaseURL:    srv.BaseURL(),
		Token:      tok2,
		DestDir:    dstDir,
	})
	if err != nil {
		t.Fatalf("incremental sync pull: %v", err)
	}
	if res2.SkippedFiles != 49 {
		t.Fatalf("SkippedFiles = %d, want 49", res2.SkippedFiles)
	}
	if res2.TransferredBytes != int64(len(modifiedData)) {
		t.Fatalf("TransferredBytes = %d, want %d", res2.TransferredBytes, len(modifiedData))
	}

	assertDirMatches(t, srcDir, dstDir)
}

func TestSenderFileModifiedDuringPullReturns409(t *testing.T) {
	srcDir := t.TempDir()
	chunkFile := filepath.Join(srcDir, "chunked.bin")
	smallFile := filepath.Join(srcDir, "small.txt")
	writeDeterministicFile(t, chunkFile, 512<<10, 111, false)
	writeDeterministicFile(t, smallFile, 2048, 222, true)

	manifest, err := BuildManifest(context.Background(), "tr_409", srcDir, 256<<10)
	if err != nil {
		t.Fatalf("BuildManifest: %v", err)
	}

	srv := NewServer(3)
	defer srv.Close()
	if _, err := srv.Serve("127.0.0.1"); err != nil {
		t.Fatalf("Server.Serve: %v", err)
	}
	tok, err := srv.RegisterGrant(Grant{TransferID: "tr_409", BasePath: srcDir, Manifest: manifest})
	if err != nil {
		t.Fatalf("RegisterGrant: %v", err)
	}

	// Modify smallFile on disk after manifest was generated -> POST /v1/bundle must return 409.
	writeDeterministicFile(t, smallFile, 2048, 333, true)

	client := NewClient()
	_, err = client.Pull(context.Background(), PullOptions{
		TransferID: "tr_409",
		BaseURL:    srv.BaseURL(),
		Token:      tok,
		DestDir:    t.TempDir(),
	})
	if !errors.Is(err, ErrFileChanged) {
		t.Fatalf("expected ErrFileChanged on modified small file, got %v", err)
	}

	// Restore smallFile and modify chunkFile -> GET /v1/chunk must return 409.
	writeDeterministicFile(t, smallFile, 2048, 222, true)
	writeDeterministicFile(t, chunkFile, 512<<10, 444, false)

	_, err = client.Pull(context.Background(), PullOptions{
		TransferID: "tr_409",
		BaseURL:    srv.BaseURL(),
		Token:      tok,
		DestDir:    t.TempDir(),
	})
	if !errors.Is(err, ErrFileChanged) {
		t.Fatalf("expected ErrFileChanged on modified chunked file, got %v", err)
	}
}

func TestMaliciousManifestPathTraversalRejected(t *testing.T) {
	badPaths := []string{
		"../evil.txt",
		"subdir/../../evil.txt",
		`C:\evil.txt`,
		"CON.txt",
		"NUL",
		"/etc/passwd",
	}

	sum := sha256.Sum256([]byte("evil"))
	sumHex := hex.EncodeToString(sum[:])

	for _, badPath := range badPaths {
		t.Run(badPath, func(t *testing.T) {
			evilManifest := Manifest{
				Version:    ManifestVersion,
				TransferID: "tr_evil",
				Name:       "evil",
				Kind:       "directory",
				ChunkSize:  DefaultChunkSize,
				TotalBytes: 4,
				FileCount:  1,
				Entries: []FileEntry{
					{
						Path:   badPath,
						Size:   4,
						Mode:   "0644",
						SHA256: sumHex,
					},
				},
			}
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/manifest" {
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(evilManifest)
					return
				}
				t.Errorf("client should never fetch file data after rejecting malicious manifest (got %s)", r.URL.Path)
				http.Error(w, "forbidden", http.StatusForbidden)
			}))
			defer ts.Close()

			destDir := t.TempDir()
			client := NewClient()
			_, err := client.Pull(context.Background(), PullOptions{
				TransferID: "tr_evil",
				BaseURL:    ts.URL,
				Token:      "tok",
				DestDir:    destDir,
			})
			if !errors.Is(err, roomcrypto.ErrUnsafePath) {
				t.Fatalf("Pull(%q) err = %v, want roomcrypto.ErrUnsafePath", badPath, err)
			}

			// Verify nothing was written to destDir.
			entries, _ := os.ReadDir(destDir)
			if len(entries) != 0 {
				t.Fatalf("expected empty destDir after rejecting %q, got %d files", badPath, len(entries))
			}
		})
	}
}

type mockShortcut struct {
	mu          sync.Mutex
	allowDirect bool
	pathKind    netstack.PathKind
	active      map[uint64]bool
	ensureCalls []uint64
	touchCalls  atomic.Int64
}

func (s *mockShortcut) EnsureDirect(_ context.Context, targetPeerID uint64, _ string) (bool, netstack.PathKind) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureCalls = append(s.ensureCalls, targetPeerID)
	if s.allowDirect {
		if s.active == nil {
			s.active = make(map[uint64]bool)
		}
		s.active[targetPeerID] = true
		return true, s.pathKind
	}
	return false, netstack.PathUnknown
}

func (s *mockShortcut) Touch(_ uint64) {
	s.touchCalls.Add(1)
}

func (s *mockShortcut) IsDirectActive(peerID uint64) (bool, netstack.PathKind) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active[peerID] {
		return true, s.pathKind
	}
	return false, netstack.PathUnknown
}

func TestRoomSharedShelfEndToEnd(t *testing.T) {
	srcDir := filepath.Join(t.TempDir(), "coop_modpack")
	writeDeterministicFile(t, filepath.Join(srcDir, "readme.txt"), 1500, 101, true)
	writeDeterministicFile(t, filepath.Join(srcDir, "mods", "pack.jar"), 600<<10, 102, false)

	var ownerMgr, guestMgr *Manager
	var shelfMu sync.Mutex
	var roomShelf []protocol.ShelfItem

	routeSignal := func(from uint64, msgType protocol.MessageType, payload any) error {
		switch msgType {
		case protocol.MsgShelfPublish:
			req := payload.(protocol.ShelfPublishRequest)
			shelfMu.Lock()
			roomShelf = append(roomShelf, req.Item)
			syncEvt := protocol.ShelfSyncEvent{RoomCode: "ROOM1", Items: append([]protocol.ShelfItem(nil), roomShelf...)}
			shelfMu.Unlock()
			ownerMgr.HandleShelfSync(syncEvt)
			guestMgr.HandleShelfSync(syncEvt)
		case protocol.MsgShelfUnpublish:
			req := payload.(protocol.ShelfUnpublishRequest)
			shelfMu.Lock()
			var next []protocol.ShelfItem
			for _, it := range roomShelf {
				if it.ShareID != req.ShareID {
					next = append(next, it)
				}
			}
			roomShelf = next
			syncEvt := protocol.ShelfSyncEvent{RoomCode: "ROOM1", Items: append([]protocol.ShelfItem(nil), roomShelf...)}
			shelfMu.Unlock()
			ownerMgr.HandleShelfSync(syncEvt)
			guestMgr.HandleShelfSync(syncEvt)
		case protocol.MsgShelfPullRequest:
			req := payload.(protocol.ShelfPullRequest)
			req.FromPeerID = from
			go ownerMgr.HandleShelfPullRequest(req)
		case protocol.MsgShelfPullGrant:
			grant := payload.(protocol.ShelfPullGrant)
			go guestMgr.HandleShelfPullGrant(grant)
		case protocol.MsgShelfPullDeny:
			deny := payload.(protocol.ShelfPullDeny)
			go guestMgr.HandleShelfPullDeny(deny)
		}
		return nil
	}

	ownerMgr = NewManager(ManagerConfig{
		LocalPeerID: 1,
		LocalName:   "Host",
		LocalRole:   protocol.RoleHost,
		BindIP:      "127.0.0.1",
		ChunkSize:   256 << 10,
		Send:        func(mt protocol.MessageType, p any) error { return routeSignal(1, mt, p) },
	})
	defer ownerMgr.Close()

	guestMgr = NewManager(ManagerConfig{
		LocalPeerID: 2,
		LocalName:   "GuestA",
		LocalRole:   protocol.RoleGuest,
		BindIP:      "127.0.0.1",
		ChunkSize:   256 << 10,
		PeerLookup: func(peerID uint64) (protocol.Role, netstack.PathKind, bool) {
			if peerID == 1 {
				return protocol.RoleHost, netstack.PathIPv6Direct, true
			}
			return "", netstack.PathUnknown, false
		},
		Send: func(mt protocol.MessageType, p any) error { return routeSignal(2, mt, p) },
	})
	defer guestMgr.Close()

	// 1. Auto-grant shelf flow (!RequireAck).
	item, err := ownerMgr.PublishToShelf(context.Background(), srcDir, "modpack", "v1.0", false)
	if err != nil {
		t.Fatalf("PublishToShelf: %v", err)
	}
	if len(guestMgr.ListShelf()) != 1 || guestMgr.ListShelf()[0].ShareID != item.ShareID {
		t.Fatalf("guest shelf did not sync: %+v", guestMgr.ListShelf())
	}

	saveRoot := t.TempDir()
	pullID, err := guestMgr.DownloadFromShelf(item.ShareID, saveRoot, false)
	if err != nil {
		t.Fatalf("DownloadFromShelf: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	view, err := guestMgr.WaitTransfer(ctx, pullID)
	if err != nil {
		t.Fatalf("WaitTransfer: %v", err)
	}
	if view.State != StateCompleted {
		t.Fatalf("shelf pull state = %s (err=%q), want completed", view.State, view.Error)
	}
	if !strings.Contains(view.PathBadge, "P2P 直连") {
		t.Fatalf("expected P2P 直连 badge, got %q", view.PathBadge)
	}

	assertDirMatches(t, srcDir, filepath.Join(saveRoot, "coop_modpack"))

	// 2. RequireAck shelf flow: owner receives callback and manually approves.
	ackCh := make(chan protocol.ShelfPullRequest, 1)
	ownerMgr.cfg.OnShelfPullRequest = func(req protocol.ShelfPullRequest) {
		ackCh <- req
	}
	ackItem, err := ownerMgr.PublishToShelf(context.Background(), srcDir, "modpack", "need ack", true)
	if err != nil {
		t.Fatalf("PublishToShelf RequireAck: %v", err)
	}

	saveAck := t.TempDir()
	pullAckID, err := guestMgr.DownloadFromShelf(ackItem.ShareID, saveAck, true)
	if err != nil {
		t.Fatalf("DownloadFromShelf RequireAck: %v", err)
	}

	select {
	case req := <-ackCh:
		if req.PullID != pullAckID {
			t.Fatalf("unexpected pull req ID %q, want %q", req.PullID, pullAckID)
		}
		if err := ownerMgr.RespondShelfPull(req.PullID, true, ""); err != nil {
			t.Fatalf("RespondShelfPull allow: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for RequireAck callback")
	}

	viewAck, err := guestMgr.WaitTransfer(ctx, pullAckID)
	if err != nil || viewAck.State != StateCompleted {
		t.Fatalf("RequireAck transfer failed: view=%+v err=%v", viewAck, err)
	}
	assertDirMatches(t, srcDir, saveAck)

	// Unpublish removes item from room shelf.
	if err := ownerMgr.UnpublishFromShelf(item.ShareID); err != nil {
		t.Fatalf("UnpublishFromShelf: %v", err)
	}
	if len(guestMgr.ListShelf()) != 1 {
		t.Fatalf("expected 1 remaining shelf item after unpublish, got %d", len(guestMgr.ListShelf()))
	}
}

func TestDirectOfferFlowWithShortcutIntegration(t *testing.T) {
	testCases := []struct {
		name          string
		shortcutWorks bool
		wantRoute     RouteKind
		wantBadgePart string
	}{
		{
			name:          "guest_to_guest_shortcut_success",
			shortcutWorks: true,
			wantRoute:     RouteShortcutDirect,
			wantBadgePart: "🟢 临时直连",
		},
		{
			name:          "guest_to_guest_shortcut_fallback_to_host",
			shortcutWorks: false,
			wantRoute:     RouteHostForward,
			wantBadgePart: "🟡 经房主转发",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			srcFile := filepath.Join(t.TempDir(), "savegame.bin")
			srcData := writeDeterministicFile(t, srcFile, 600<<10, 4242, false)

			sc := &mockShortcut{
				allowDirect: tc.shortcutWorks,
				pathKind:    netstack.PathIPv4Direct,
			}

			var senderMgr, receiverMgr *Manager
			offerCh := make(chan protocol.TransferOffer, 1)

			route := func(from uint64, mt protocol.MessageType, payload any) error {
				switch mt {
				case protocol.MsgTransferOffer:
					o := payload.(protocol.TransferOffer)
					o.FromPeerID = from
					go receiverMgr.HandleOffer(o)
				case protocol.MsgTransferAccept:
					a := payload.(protocol.TransferAccept)
					a.FromPeerID = from
					go senderMgr.HandleAccept(a)
				case protocol.MsgTransferReject:
					r := payload.(protocol.TransferReject)
					r.FromPeerID = from
					go senderMgr.HandleReject(r)
				case protocol.MsgTransferReady:
					r := payload.(protocol.TransferReady)
					r.FromPeerID = from
					go receiverMgr.HandleReady(r)
				case protocol.MsgTransferCancel:
					c := payload.(protocol.TransferCancel)
					c.FromPeerID = from
					if from == 2 {
						go receiverMgr.HandleCancel(c)
					} else {
						go senderMgr.HandleCancel(c)
					}
				}
				return nil
			}

			peerLookup := func(peerID uint64) (protocol.Role, netstack.PathKind, bool) {
				if peerID == 2 || peerID == 3 {
					return protocol.RoleGuest, netstack.PathUnknown, true
				}
				return protocol.RoleHost, netstack.PathIPv4Direct, true
			}

			senderMgr = NewManager(ManagerConfig{
				LocalPeerID:       2,
				LocalName:         "GuestA",
				LocalRole:         protocol.RoleGuest,
				BindIP:            "127.0.0.1",
				ChunkSize:         256 << 10,
				ShortcutThreshold: 256 << 10, // lower threshold for test
				PeerLookup:        peerLookup,
				Send:              func(mt protocol.MessageType, p any) error { return route(2, mt, p) },
			})
			defer senderMgr.Close()

			receiverMgr = NewManager(ManagerConfig{
				LocalPeerID:       3,
				LocalName:         "GuestB",
				LocalRole:         protocol.RoleGuest,
				BindIP:            "127.0.0.1",
				ChunkSize:         256 << 10,
				ShortcutThreshold: 256 << 10, // trigger shortcut for 600 KiB file
				Shortcut:          sc,
				PeerLookup:        peerLookup,
				Send:              func(mt protocol.MessageType, p any) error { return route(3, mt, p) },
				OnOffer: func(o protocol.TransferOffer) {
					offerCh <- o
				},
			})
			defer receiverMgr.Close()

			trID, err := senderMgr.SendToPeer(context.Background(), 3, srcFile)
			if err != nil {
				t.Fatalf("SendToPeer: %v", err)
			}

			saveDir := t.TempDir()
			select {
			case o := <-offerCh:
				if o.TransferID != trID {
					t.Fatalf("offer transfer ID = %q, want %q", o.TransferID, trID)
				}
				if len(receiverMgr.PendingOffers()) != 1 {
					t.Fatalf("expected 1 pending offer")
				}
				if err := receiverMgr.AcceptOffer(o.TransferID, saveDir); err != nil {
					t.Fatalf("AcceptOffer: %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatalf("timed out waiting for offer")
			}

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			view, err := receiverMgr.WaitTransfer(ctx, trID)
			if err != nil {
				t.Fatalf("WaitTransfer: %v", err)
			}
			if view.State != StateCompleted {
				t.Fatalf("transfer state = %s (err=%q), want completed", view.State, view.Error)
			}
			if view.Route != tc.wantRoute {
				t.Fatalf("Route = %q, want %q", view.Route, tc.wantRoute)
			}
			if view.PathBadge != tc.wantBadgePart {
				t.Fatalf("PathBadge = %q, want %q", view.PathBadge, tc.wantBadgePart)
			}

			sc.mu.Lock()
			calls := append([]uint64(nil), sc.ensureCalls...)
			sc.mu.Unlock()
			if len(calls) != 1 || calls[0] != 2 {
				t.Fatalf("expected Shortcut.EnsureDirect(2) to be invoked once, got %v", calls)
			}

			gotData, err := os.ReadFile(filepath.Join(saveDir, "savegame.bin"))
			if err != nil {
				t.Fatalf("read received file: %v", err)
			}
			if !bytes.Equal(srcData, gotData) {
				t.Fatalf("received file bytes mismatch")
			}
		})
	}
}

func TestRateLimiterDynamicChangeAndPathPolicy(t *testing.T) {
	rl := NewRateLimiter(128 << 10) // 128 KiB/s
	start := time.Now()
	if err := rl.WaitN(context.Background(), 64<<10); err != nil {
		t.Fatalf("WaitN: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 150*time.Millisecond {
		t.Fatalf("expected rate-limited wait >= 150ms, got %v", elapsed)
	}

	// Switch to unlimited dynamically -> immediate return.
	rl.SetLimit(0)
	start = time.Now()
	if err := rl.WaitN(context.Background(), 10<<20); err != nil {
		t.Fatalf("WaitN unlimited: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Fatalf("expected unlimited WaitN to return immediately, took %v", elapsed)
	}

	// Verify PathPolicy badges and defaults.
	if p := PolicyForRoute(RouteLAN, true); p.Badge != "LAN 直连" || p.Concurrency != 6 || p.DefaultBytesPerSec != 0 {
		t.Fatalf("unexpected LAN policy: %+v", p)
	}
	if p := PolicyForRoute(RouteDirectP2P, true); p.Badge != "P2P 直连" || p.Concurrency != 4 || p.DefaultBytesPerSec != 8<<20 {
		t.Fatalf("unexpected P2P gameProtect policy: %+v", p)
	}
	if p := PolicyForRoute(RouteShortcutDirect, false); p.Badge != "临时直连" || p.Concurrency != 4 || p.DefaultBytesPerSec != 0 {
		t.Fatalf("unexpected Shortcut policy: %+v", p)
	}
	if p := PolicyForRoute(RouteHostForward, false); p.Badge != "经房主转发" || p.Concurrency != 2 || p.DefaultBytesPerSec != 4<<20 {
		t.Fatalf("unexpected HostForward policy: %+v", p)
	}
	if p := PolicyForRoute(RouteVPSRelay, false); p.Badge != "经 VPS 中继" || p.Concurrency != 1 || p.DefaultBytesPerSec != 1<<20 {
		t.Fatalf("unexpected VPSRelay policy: %+v", p)
	}
}

func TestTransferSecurityHardeningRegressions(t *testing.T) {
	// 1. ValidateManifest rejects tampered RootHash and multi-entry Kind=="file".
	srcDir := t.TempDir()
	fileA := filepath.Join(srcDir, "a.txt")
	fileB := filepath.Join(srcDir, "b.bin")
	writeDeterministicFile(t, fileA, 1024, 11, true)
	writeDeterministicFile(t, fileB, 512<<10, 22, false)

	manifest, err := BuildManifest(context.Background(), "tr_sec", srcDir, 256<<10)
	if err != nil {
		t.Fatalf("BuildManifest: %v", err)
	}
	tampered := *manifest
	tampered.RootHash = strings.Repeat("0", 64)
	if err := ValidateManifest(&tampered); err == nil {
		t.Fatalf("ValidateManifest accepted tampered RootHash")
	}
	multiFileKind := *manifest
	multiFileKind.Kind = "file"
	if err := ValidateManifest(&multiFileKind); err == nil {
		t.Fatalf("ValidateManifest accepted multi-entry Kind=='file'")
	}

	// 2. Bait-and-switch: Client.Pull with mismatched ExpectedRootHash rejects before writing anything.
	srv := NewServer(2)
	defer srv.Close()
	if _, err := srv.Serve("127.0.0.1"); err != nil {
		t.Fatalf("Server.Serve: %v", err)
	}
	tok, err := srv.RegisterGrant(Grant{TransferID: "tr_sec", BasePath: srcDir, Manifest: manifest})
	if err != nil {
		t.Fatalf("RegisterGrant: %v", err)
	}
	destDir := t.TempDir()
	client := NewClient()
	_, err = client.Pull(context.Background(), PullOptions{
		TransferID:       "tr_sec",
		BaseURL:          srv.BaseURL(),
		Token:            tok,
		DestDir:          destDir,
		ExpectedRootHash: strings.Repeat("f", 64),
	})
	if err == nil || !strings.Contains(err.Error(), "root_hash") {
		t.Fatalf("expected root_hash mismatch error, got %v", err)
	}
	if entries, _ := os.ReadDir(destDir); len(entries) != 0 {
		t.Fatalf("expected empty destDir after bait-and-switch rejection, got %d entries", len(entries))
	}

	// 3. handleBundle rejects duplicate indices, chunked files, and >256 indices with 400 Bad Request.
	smallIdx, chunkedIdx := -1, -1
	for i, e := range manifest.Entries {
		if e.IsChunked() {
			chunkedIdx = i
		} else {
			smallIdx = i
		}
	}
	if smallIdx < 0 || chunkedIdx < 0 {
		t.Fatalf("expected both small and chunked entries")
	}
	tooMany := make([]int, maxBundleFilesPerReq+1)
	for i := range tooMany {
		tooMany[i] = smallIdx
	}
	for _, tc := range []struct {
		name    string
		indices []int
	}{
		{"duplicate_index", []int{smallIdx, smallIdx}},
		{"chunked_index", []int{chunkedIdx}},
		{"too_many_indices", tooMany},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, _ := json.Marshal(bundleRequest{Files: tc.indices})
			req, _ := http.NewRequest(http.MethodPost, srv.BaseURL()+"/v1/bundle", bytes.NewReader(body))
			req.Header.Set(TransferTokenHeader, tok)
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("POST /v1/bundle: %v", err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("%s: status = %d, want 400", tc.name, resp.StatusCode)
			}
		})
	}

	// 4. Manager.Close() must preserve resume artifacts (.lp-part / .lp-state), unlike explicit CancelTransfer.
	resumeDir := t.TempDir()
	partPath := filepath.Join(resumeDir, "big.bin.lp-part")
	statePath := filepath.Join(resumeDir, "big.bin.lp-state")
	if err := os.WriteFile(partPath, []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, []byte(`{"done":[true]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(ManagerConfig{
		LocalPeerID: 2,
		LocalName:   "Guest",
		LocalRole:   protocol.RoleGuest,
		BindIP:      "127.0.0.1",
		Send:        func(protocol.MessageType, any) error { return nil },
	})
	mgr.mu.Lock()
	mgr.transfers["tr_resume_keep"] = &managedTransfer{
		view: TransferView{
			TransferID: "tr_resume_keep",
			Direction:  "receive",
			State:      StatePaused,
			DestDir:    resumeDir,
		},
	}
	mgr.mu.Unlock()
	mgr.Close()

	if _, err := os.Stat(partPath); err != nil {
		t.Fatalf("Manager.Close deleted .lp-part resume file: %v", err)
	}
	if _, err := os.Stat(statePath); err != nil {
		t.Fatalf("Manager.Close deleted .lp-state resume file: %v", err)
	}
}
