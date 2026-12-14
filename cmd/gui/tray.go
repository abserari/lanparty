package main

import (
	_ "embed"
	"encoding/binary"
	"fmt"
	"strings"
	"sync"
)

//go:embed tray_assets/icon.ico
var trayIconICO []byte

//go:embed tray_assets/icon.png
var trayIconPNG []byte

type trayState struct {
	InRoom       bool
	RoomCode     string
	Role         string
	InviteCode   string
	MemberCount  int
	InVoice      bool
	VoiceChannel string
	Muted        bool
	Deafened     bool
}

type trayMenuSnapshot struct {
	Tooltip       string
	StatusLabel   string
	ShowLabel     string
	CopyLabel     string
	CopyEnabled   bool
	MuteLabel     string
	MuteEnabled   bool
	DeafenLabel   string
	DeafenEnabled bool
	QuitLabel     string
}

type trayCallbacks struct {
	OnShow       func()
	OnCopyInvite func()
	OnToggleMute func()
	OnToggleDeaf func()
	OnQuit       func()
}

type platformTray interface {
	Start(cb trayCallbacks, initial trayMenuSnapshot) bool
	Update(snap trayMenuSnapshot)
	Stop()
}

type trayController struct {
	mu        sync.Mutex
	impl      platformTray
	started   bool
	available bool
	lastSnap  trayMenuSnapshot
}

func newTrayController() *trayController {
	return &trayController{
		impl: newPlatformTray(),
	}
}

func (tc *trayController) start(cb trayCallbacks, st trayState) bool {
	snap := buildTrayMenu(st)
	tc.mu.Lock()
	if tc.started {
		avail := tc.available
		tc.mu.Unlock()
		return avail
	}
	impl := tc.impl
	tc.started = true
	tc.lastSnap = snap
	tc.mu.Unlock()

	if impl == nil {
		return false
	}
	ok := impl.Start(cb, snap)
	tc.mu.Lock()
	tc.available = ok
	tc.mu.Unlock()
	return ok
}

func (tc *trayController) update(st trayState) {
	snap := buildTrayMenu(st)
	tc.mu.Lock()
	if !tc.started || !tc.available || tc.impl == nil {
		tc.mu.Unlock()
		return
	}
	if snap == tc.lastSnap {
		tc.mu.Unlock()
		return
	}
	tc.lastSnap = snap
	impl := tc.impl
	tc.mu.Unlock()

	impl.Update(snap)
}

func (tc *trayController) availableNow() bool {
	tc.mu.Lock()
	defer tc.mu.Unlock()
	return tc.started && tc.available
}

func (tc *trayController) stop() {
	tc.mu.Lock()
	if !tc.started {
		tc.mu.Unlock()
		return
	}
	impl := tc.impl
	avail := tc.available
	tc.started = false
	tc.available = false
	tc.mu.Unlock()

	if avail && impl != nil {
		impl.Stop()
	}
}

func buildTrayMenu(st trayState) trayMenuSnapshot {
	snap := trayMenuSnapshot{
		Tooltip:     "LANParty · 待机中",
		StatusLabel: "状态：未加入房间",
		ShowLabel:   "显示主窗口",
		CopyLabel:   "复制房间邀请口令",
		MuteLabel:   "语音：未入麦",
		DeafenLabel: "耳机：未入麦",
		QuitLabel:   "退出 LANParty",
	}

	var statusParts []string
	var tipParts []string

	if st.InRoom {
		room := strings.TrimSpace(st.RoomCode)
		if room == "" {
			room = "房间"
		} else {
			room = "#" + room
		}
		roleLabel := "成员"
		if st.Role == "host" {
			roleLabel = "房主"
		}
		if st.MemberCount > 0 {
			statusParts = append(statusParts, fmt.Sprintf("房间 %s · %s (%d 人)", room, roleLabel, st.MemberCount))
			tipParts = append(tipParts, fmt.Sprintf("房间 %s (%d人)", room, st.MemberCount))
		} else {
			statusParts = append(statusParts, fmt.Sprintf("房间 %s · %s", room, roleLabel))
			tipParts = append(tipParts, fmt.Sprintf("房间 %s", room))
		}
	}

	if st.InVoice {
		voiceName := strings.TrimSpace(st.VoiceChannel)
		if voiceName == "" {
			voiceName = "语音频道"
		}
		if st.Deafened {
			statusParts = append(statusParts, "语音已静音")
			tipParts = append(tipParts, "语音已闭耳")
		} else if st.Muted {
			statusParts = append(statusParts, "已闭麦")
			tipParts = append(tipParts, "已闭麦")
		} else {
			statusParts = append(statusParts, "开麦中")
			tipParts = append(tipParts, "语音："+voiceName)
		}
		snap.MuteEnabled = true
		snap.DeafenEnabled = true
		if st.Muted {
			snap.MuteLabel = "语音：已闭麦（点击开麦）"
		} else {
			snap.MuteLabel = "语音：开麦中（点击闭麦）"
		}
		if st.Deafened {
			snap.DeafenLabel = "耳机：已静音（点击恢复）"
		} else {
			snap.DeafenLabel = "耳机：收听中（点击静音）"
		}
	}

	if len(statusParts) > 0 {
		snap.StatusLabel = strings.Join(statusParts, " · ")
	}
	if len(tipParts) > 0 {
		snap.Tooltip = "LANParty · " + strings.Join(tipParts, " · ")
	}
	if st.InRoom && strings.TrimSpace(st.InviteCode) != "" {
		snap.CopyEnabled = true
	}
	return snap
}

// selectBestICOEntry extracts the raw image bytes of the icon entry in a Windows .ico
// container closest to targetSize (typically 32px for HiDPI trays).
func selectBestICOEntry(ico []byte, targetSize int) ([]byte, int, int, error) {
	if len(ico) < 6 {
		return nil, 0, 0, fmt.Errorf("ico too small")
	}
	reserved := binary.LittleEndian.Uint16(ico[0:2])
	imgType := binary.LittleEndian.Uint16(ico[2:4])
	count := int(binary.LittleEndian.Uint16(ico[4:6]))
	if reserved != 0 || imgType != 1 || count <= 0 {
		return nil, 0, 0, fmt.Errorf("invalid ico header")
	}
	if len(ico) < 6+count*16 {
		return nil, 0, 0, fmt.Errorf("truncated ico directory")
	}

	bestIdx := -1
	bestScore := 1 << 30
	bestW, bestH := 0, 0
	var bestOff, bestLen uint32

	for i := 0; i < count; i++ {
		base := 6 + i*16
		w := int(ico[base])
		if w == 0 {
			w = 256
		}
		h := int(ico[base+1])
		if h == 0 {
			h = 256
		}
		size := binary.LittleEndian.Uint32(ico[base+8 : base+12])
		offset := binary.LittleEndian.Uint32(ico[base+12 : base+16])
		if uint64(offset)+uint64(size) > uint64(len(ico)) || size == 0 {
			continue
		}
		diff := w - targetSize
		if diff < 0 {
			diff = -diff * 2 // slightly prefer downscaling over upscaling
		}
		if diff < bestScore {
			bestScore = diff
			bestIdx = i
			bestW, bestH = w, h
			bestOff, bestLen = offset, size
		}
	}
	if bestIdx < 0 {
		return nil, 0, 0, fmt.Errorf("no valid ico image entry")
	}
	return ico[bestOff : bestOff+bestLen], bestW, bestH, nil
}
