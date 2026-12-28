package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

type VideoProfile struct {
	Name     string `json:"name"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	FPS      int    `json:"fps"`
	BitrateK int    `json:"bitrate_k"`
	GOP      int    `json:"gop"`
}

var videoProfiles = map[string]VideoProfile{
	"low":      {Name: "low", Width: 960, Height: 540, FPS: 30, BitrateK: 1600, GOP: 20},
	"balanced": {Name: "balanced", Width: 1280, Height: 720, FPS: 30, BitrateK: 2800, GOP: 20},
	"sharp":    {Name: "sharp", Width: 1600, Height: 900, FPS: 30, BitrateK: 4200, GOP: 25},
	"ultra":    {Name: "ultra", Width: 1280, Height: 720, FPS: 60, BitrateK: 4500, GOP: 40},
}

type WebRTCManager struct {
	mu              sync.Mutex
	inputCtrl       *InputController
	onLog           func(kind, msg string)
	cfg             *AppConfig
	sessions        map[string]*rtcSession
	encoder         string
	hasDda          bool
	hasAudio        bool
	totalFrames     atomic.Int64
	totalIDRs       atomic.Int64
	totalPLIs       atomic.Int64
	totalRecoveries atomic.Int64
}

type rtcSession struct {
	id                string
	owner             string
	pc                *webrtc.PeerConnection
	track             *webrtc.TrackLocalStaticSample
	audioTrack        *webrtc.TrackLocalStaticSample
	writeMu           sync.Mutex
	profile           VideoProfile
	capture           string
	stopCh            chan struct{}
	once              sync.Once
	ctrlDC            *webrtc.DataChannel
	cmdMu             sync.Mutex
	cmd               *deskProc
	audioMu           sync.Mutex
	audioCmd          *exec.Cmd
	streamOnce        sync.Once
	curDesktop        string
	sentFrames        atomic.Int64
	sentBytes         atomic.Int64
	sentIDRs          atomic.Int64
	pliCount          atomic.Int64
	recoveryRestarts  atomic.Int64
	lastIDRUnixMs     atomic.Int64
	lastPLIUnixMs     atomic.Int64
	lastRestartUnixMs atomic.Int64
	pliBurst          atomic.Int32
	needIDR           atomic.Bool
	forceRestart      atomic.Bool
	idrMu             sync.RWMutex
	lastIDR           []byte
	lastIDRAtMs       int64
}

func (s *rtcSession) stop() {
	s.once.Do(func() {
		close(s.stopCh)
		s.cmdMu.Lock()
		if s.cmd != nil {
			s.cmd.Kill()
		}
		s.cmdMu.Unlock()
		s.audioMu.Lock()
		if s.audioCmd != nil && s.audioCmd.Process != nil {
			_ = s.audioCmd.Process.Kill()
		}
		s.audioMu.Unlock()
		if s.pc != nil {
			_ = s.pc.Close()
		}
	})
}

func NewWebRTCManager(ic *InputController, onLog func(string, string)) *WebRTCManager {
	return &WebRTCManager{
		inputCtrl: ic,
		onLog:     onLog,
		cfg:       &AppConfig{AudioEnabled: true},
		sessions:  make(map[string]*rtcSession),
		encoder:   detectEncoder(),
		hasDda:    detectDdagrab(),
		hasAudio:  detectAudioAvailable(),
	}
}

func (m *WebRTCManager) SetConfig(cfg *AppConfig) {
	if cfg != nil {
		m.cfg = cfg
	}
}

var (
	ffmpegOnce sync.Once
	ffmpegBin  string
)

// resolveFFmpegPath finds ffmpeg.exe even when running as NT AUTHORITY\SYSTEM
// whose PATH does not include the user's WinGet Links directory.
func resolveFFmpegPath() string {
	ffmpegOnce.Do(func() {
		if p, err := exec.LookPath("ffmpeg"); err == nil && p != "" {
			ffmpegBin = p
			return
		}
		candidates := []string{
			`C:\ffmpeg\bin\ffmpeg.exe`,
			`C:\Program Files\ffmpeg\bin\ffmpeg.exe`,
			`C:\Program Files\Gyan\FFmpeg\bin\ffmpeg.exe`,
		}
		globs := []string{
			`C:\Users\*\AppData\Local\Microsoft\WinGet\Links\ffmpeg.exe`,
			`C:\Users\*\AppData\Local\Microsoft\WinGet\Packages\*FFmpeg*\*\bin\ffmpeg.exe`,
			`C:\Users\*\AppData\Local\Microsoft\WinGet\Packages\*ffmpeg*\*\bin\ffmpeg.exe`,
		}
		for _, g := range globs {
			if matches, err := filepath.Glob(g); err == nil {
				candidates = append(candidates, matches...)
			}
		}
		for _, c := range candidates {
			if st, err := os.Stat(c); err == nil && !st.IsDir() {
				ffmpegBin = c
				return
			}
		}
		ffmpegBin = "ffmpeg"
	})
	return ffmpegBin
}

func detectEncoder() string {
	cmd := exec.Command(resolveFFmpegPath(), "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=size=320x180:rate=15",
		"-frames:v", "1", "-c:v", "h264_qsv", "-f", "null", "-")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Run(); err == nil {
		return "h264_qsv"
	}
	return "libx264"
}

func detectDdagrab() bool {
	cmd := exec.Command(resolveFFmpegPath(), "-hide_banner", "-loglevel", "error",
		"-filter_complex", "ddagrab=output_idx=0:framerate=15,hwdownload,format=bgra",
		"-frames:v", "1", "-f", "null", "-")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Run() == nil
}

func (m *WebRTCManager) ActiveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions)
}

func (m *WebRTCManager) Capabilities() (capture, encoder string) {
	if m.hasDda {
		capture = "ddagrab"
	} else {
		capture = "gdigrab"
	}
	return capture, m.encoder
}

func (m *WebRTCManager) StreamMetrics() (frames, idrs, plis, recoveries int64) {
	return m.totalFrames.Load(), m.totalIDRs.Load(), m.totalPLIs.Load(), m.totalRecoveries.Load()
}

// handlePLI handles incoming RTCP PLI/FIR keyframe requests with two-stage smart recovery:
//  1) If a complete SPS+PPS+IDR was captured very recently (<= 250ms), resend it immediately (zero stall).
//  2) Otherwise (or on repeated PLI bursts), rate-limit and trigger a clean fast encoder restart
//     so a brand-new live IDR keyframe is emitted without waiting for the next GOP boundary.
func (m *WebRTCManager) handlePLI(s *rtcSession, reason string) {
	if s == nil {
		return
	}
	now := time.Now().UnixMilli()
	s.pliCount.Add(1)
	m.totalPLIs.Add(1)

	lastIDR := s.lastIDRUnixMs.Load()
	if lastIDR > 0 && now-lastIDR <= 120 {
		// An IDR was just sent moments ago; ignore duplicate PLI noise.
		return
	}

	prevPLI := s.lastPLIUnixMs.Swap(now)
	var burst int32
	if prevPLI > 0 && now-prevPLI <= 1500 {
		burst = s.pliBurst.Add(1)
	} else {
		s.pliBurst.Store(1)
		burst = 1
	}
	s.needIDR.Store(true)

	// Stage 1: Instant zero-stall resend if the cached IDR is still fresh (<= 250ms) and not a sustained burst.
	if burst == 1 {
		s.idrMu.RLock()
		cached := s.lastIDR
		cachedAt := s.lastIDRAtMs
		s.idrMu.RUnlock()
		age := now - cachedAt
		if len(cached) > 0 && age >= 0 && age <= 250 {
			frameDur := time.Second / time.Duration(s.profile.FPS)
			s.writeMu.Lock()
			wErr := s.track.WriteSample(media.Sample{Data: cached, Duration: frameDur})
			s.writeMu.Unlock()
			if wErr == nil {
				s.sentIDRs.Add(1)
				m.totalIDRs.Add(1)
				s.lastIDRUnixMs.Store(now)
				s.needIDR.Store(false)
				m.onLog("stream", fmt.Sprintf("%s → instant IDR resend (age %dms, %d bytes)", reason, age, len(cached)))
				return
			}
		}
	}

	// Stage 2: Fast rate-limited encoder restart for guaranteed fresh live IDR.
	// Only restart on a repeated PLI burst (>=2) or if no IDR has arrived in >900ms
	// so minor single-packet Wi-Fi drops never cause unnecessary mid-session flickers.
	lastRestart := s.lastRestartUnixMs.Load()
	idrAge := int64(-1)
	if lastIDR > 0 {
		idrAge = now - lastIDR
	}
	if burst < 2 && idrAge >= 0 && idrAge <= 900 {
		return
	}
	if lastRestart > 0 && now-lastRestart < 1800 {
		return
	}
	s.lastRestartUnixMs.Store(now)
	s.pliBurst.Store(0)
	s.forceRestart.Store(true)
	restarts := s.recoveryRestarts.Add(1)
	m.totalRecoveries.Add(1)
	m.onLog("stream", fmt.Sprintf("%s → fast keyframe recovery restart #%d (burst=%d, lastIDR=%dms ago)",
		reason, restarts, burst, idrAge))

	s.cmdMu.Lock()
	if s.cmd != nil {
		s.cmd.Kill()
	}
	s.cmdMu.Unlock()
}

func (m *WebRTCManager) BroadcastControlState(enabled bool) {
	m.mu.Lock()
	list := make([]*rtcSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	m.mu.Unlock()
	payload, _ := json.Marshal(map[string]any{"type": "CONTROL_STATE", "remote_control_enabled": enabled})
	for _, s := range list {
		if s.ctrlDC != nil && s.ctrlDC.ReadyState() == webrtc.DataChannelStateOpen {
			_ = s.ctrlDC.SendText(string(payload))
		}
	}
}

func (m *WebRTCManager) BroadcastPrivacyState(enabled bool) {
	m.mu.Lock()
	list := make([]*rtcSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	m.mu.Unlock()
	payload, _ := json.Marshal(map[string]any{"type": "PRIVACY_STATE", "privacy_mode": enabled})
	for _, s := range list {
		if s.ctrlDC != nil && s.ctrlDC.ReadyState() == webrtc.DataChannelStateOpen {
			_ = s.ctrlDC.SendText(string(payload))
		}
	}
}

func (m *WebRTCManager) BroadcastClipboard(text string) {
	if text == "" {
		return
	}
	m.mu.Lock()
	list := make([]*rtcSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	m.mu.Unlock()
	if len(list) == 0 {
		return
	}
	payload, _ := json.Marshal(map[string]any{"type": "CLIPBOARD_AUTO", "text": text})
	for _, s := range list {
		if s.ctrlDC != nil && s.ctrlDC.ReadyState() == webrtc.DataChannelStateOpen {
			_ = s.ctrlDC.SendText(string(payload))
		}
	}
}

func (m *WebRTCManager) SetMonitor(idx int) {
	if idx < 0 {
		idx = 0
	}
	if m.cfg != nil {
		m.cfg.MonitorIdx = idx
	}
	m.mu.Lock()
	list := make([]*rtcSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	m.mu.Unlock()
	for _, s := range list {
		s.forceRestart.Store(true)
		s.cmdMu.Lock()
		if s.cmd != nil {
			s.cmd.Kill()
		}
		s.cmdMu.Unlock()
	}
}

func (m *WebRTCManager) CloseSession(id string) {
	m.mu.Lock()
	s := m.sessions[id]
	delete(m.sessions, id)
	m.mu.Unlock()
	if s != nil {
		s.stop()
	}
}

func (m *WebRTCManager) CloseAll() {
	m.mu.Lock()
	all := make([]*rtcSession, 0, len(m.sessions))
	for id, s := range m.sessions {
		all = append(all, s)
		delete(m.sessions, id)
	}
	m.mu.Unlock()
	for _, s := range all {
		s.stop()
	}
}

type OfferResult struct {
	SDP                  string `json:"sdp"`
	Type                 string `json:"type"`
	Capture              string `json:"capture"`
	Encoder              string `json:"encoder"`
	Width                int    `json:"width"`
	Height               int    `json:"height"`
	FPS                  int    `json:"fps"`
	PhysicalWidth        int    `json:"physical_width"`
	PhysicalHeight       int    `json:"physical_height"`
	RemoteControlEnabled bool   `json:"remote_control_enabled"`
}

func (m *WebRTCManager) HandleOffer(sessionID, ownerEmail, sdp, sdpType, profileName string) (*OfferResult, error) {
	m.CloseSession(sessionID)

	prof, ok := videoProfiles[profileName]
	if !ok {
		prof = videoProfiles["balanced"]
	}

	me := &webrtc.MediaEngine{}
	// Register BOTH Baseline (42001f — exact Intel h264_qsv output!) and Constrained Baseline (42e01f)
	for _, pt := range []struct {
		code webrtc.PayloadType
		fmtp string
	}{
		{102, "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f"},
		{104, "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f"},
	} {
		if err := me.RegisterCodec(webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{
				MimeType:    webrtc.MimeTypeH264,
				ClockRate:   90000,
				SDPFmtpLine: pt.fmtp,
			},
			PayloadType: pt.code,
		}, webrtc.RTPCodecTypeVideo); err != nil {
			return nil, err
		}
	}
	// Register Opus audio codec for live PC -> Phone sound streaming
	_ = me.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeOpus,
			ClockRate:   48000,
			Channels:    2,
			SDPFmtpLine: "minptime=10;useinbandfec=1",
		},
		PayloadType: 111,
	}, webrtc.RTPCodecTypeAudio)

	api := webrtc.NewAPI(webrtc.WithMediaEngine(me))
	pc, err := api.NewPeerConnection(webrtc.Configuration{
		ICEServers: m.cfg.ICEServers(),
	})
	if err != nil {
		return nil, err
	}

	track, err := webrtc.NewTrackLocalStaticSample(
		webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeH264,
			ClockRate:   90000,
			SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f",
		},
		"video",
		"myconnect-pc",
	)
	if err != nil {
		_ = pc.Close()
		return nil, err
	}
	rtpSender, err := pc.AddTrack(track)
	if err != nil {
		_ = pc.Close()
		return nil, err
	}

	var audioTrack *webrtc.TrackLocalStaticSample
	if m.cfg != nil && m.cfg.AudioEnabled && m.hasAudio {
		if at, aErr := makeOpusAudioTrack(); aErr == nil {
			if _, aAddErr := pc.AddTrack(at); aAddErr == nil {
				audioTrack = at
			}
		}
	}

	captureName := "gdigrab"
	if m.hasDda {
		captureName = "ddagrab"
	}
	sess := &rtcSession{
		id:         sessionID,
		owner:      ownerEmail,
		pc:         pc,
		track:      track,
		audioTrack: audioTrack,
		profile:    prof,
		capture:    captureName,
		stopCh:     make(chan struct{}),
	}

	m.mu.Lock()
	m.sessions[sessionID] = sess
	m.mu.Unlock()

	// Drain incoming RTCP & honor browser PLI/FIR keyframe requests immediately!
	go func() {
		for {
			pkts, _, err := rtpSender.ReadRTCP()
			if err != nil {
				return
			}
			for _, pkt := range pkts {
				switch pkt.(type) {
				case *rtcp.PictureLossIndication:
					m.handlePLI(sess, "PLI")
				case *rtcp.FullIntraRequest:
					m.handlePLI(sess, "FIR")
				}
			}
		}
	}()

	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		if dc.Label() == "ctrl" {
			sess.ctrlDC = dc
		}
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			if !msg.IsString {
				m.inputCtrl.HandleUIBC(msg.Data)
				// Smart Auto-Keyboard: after a left-click/release, tell the phone if Windows focused a text input!
				if len(msg.Data) == 8 && (msg.Data[0] == uibcClick || msg.Data[0] == uibcUp) && (msg.Data[1]&0x03) == 0 {
					go func(ctrl *webrtc.DataChannel, stop <-chan struct{}) {
						select {
						case <-time.After(110 * time.Millisecond):
						case <-stop:
							return
						}
						if ctrl != nil && ctrl.ReadyState() == webrtc.DataChannelStateOpen {
							active := isTextInputActive()
							out, _ := json.Marshal(map[string]any{"type": "INPUT_FOCUS", "active": active})
							_ = ctrl.SendText(string(out))
							if active {
								m.onLog("key", "Text box detected on PC (INPUT_FOCUS=true)")
							}
						}
					}(sess.ctrlDC, sess.stopCh)
				}
				return
			}
			var obj map[string]any
			if err := json.Unmarshal(msg.Data, &obj); err != nil {
				return
			}
			t, _ := obj["type"].(string)
			switch t {
			case "CLIPBOARD_SET":
				txt, _ := obj["text"].(string)
				setClipboardText(txt)
				_ = dc.SendText(`{"type":"CLIPBOARD_ACK","ok":true}`)
			case "CLIPBOARD_GET":
				out, _ := json.Marshal(map[string]any{"type": "CLIPBOARD_DATA", "text": getClipboardText()})
				_ = dc.SendText(string(out))
			case "KEY_CHECK":
				out, _ := json.Marshal(map[string]any{"type": "INPUT_FOCUS", "active": isTextInputActive()})
				_ = dc.SendText(string(out))
			case "PING":
				out, _ := json.Marshal(map[string]any{"type": "PONG", "ts": obj["ts"]})
				_ = dc.SendText(string(out))
			default:
				ok := m.inputCtrl.HandleJSONCommand(obj)
				if ok && (t == "KEY_TYPE" || t == "KEY_PRESS") {
					if t == "KEY_PRESS" {
						k, _ := obj["key"].(string)
						m.onLog("key", fmt.Sprintf("Key press: %s", k))
					} else {
						txt, _ := obj["text"].(string)
						m.onLog("key", fmt.Sprintf("Typed %d char(s)", len([]rune(txt))))
					}
				} else if !ok && !m.inputCtrl.IsEnabled() {
					_ = dc.SendText(`{"type":"CONTROL_STATE","remote_control_enabled":false}`)
				}
			}
		})
	})

	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		m.onLog("webrtc", fmt.Sprintf("Viewer %s state: %s", shortID(sessionID), state.String()))
		if state == webrtc.PeerConnectionStateConnected {
			sess.streamOnce.Do(func() {
				go m.streamH264ZeroCopy(sess)
				if sess.audioTrack != nil {
					go m.streamWASAPIAudio(sess)
				}
			})
		}
		if state == webrtc.PeerConnectionStateFailed || state == webrtc.PeerConnectionStateClosed || state == webrtc.PeerConnectionStateDisconnected {
			m.CloseSession(sessionID)
		}
	})

	offer := webrtc.SessionDescription{Type: webrtc.NewSDPType(sdpType), SDP: sdp}
	if err := pc.SetRemoteDescription(offer); err != nil {
		m.CloseSession(sessionID)
		return nil, err
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		m.CloseSession(sessionID)
		return nil, err
	}
	gatherDone := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(answer); err != nil {
		m.CloseSession(sessionID)
		return nil, err
	}
	select {
	case <-gatherDone:
	case <-time.After(2500 * time.Millisecond):
	}

	sw, sh := getPhysicalScreenSize()
	local := pc.LocalDescription()
	m.onLog("webrtc", fmt.Sprintf("Zero-copy %s+%s session ready (%dx%d@%d)", captureName, m.encoder, prof.Width, prof.Height, prof.FPS))
	return &OfferResult{
		SDP:                  local.SDP,
		Type:                 local.Type.String(),
		Capture:              captureName,
		Encoder:              m.encoder,
		Width:                prof.Width,
		Height:               prof.Height,
		FPS:                  prof.FPS,
		PhysicalWidth:        sw,
		PhysicalHeight:       sh,
		RemoteControlEnabled: m.inputCtrl.IsEnabled(),
	}, nil
}

func (m *WebRTCManager) buildFFmpegArgs(p VideoProfile, useDda bool) []string {
	args := []string{
		"-hide_banner", "-loglevel", "error",
		"-fflags", "nobuffer", "-flags", "low_delay",
	}
	if useDda {
		pix := "yuv420p"
		if m.encoder == "h264_qsv" {
			pix = "nv12"
		}
		monIdx := 0
		if m.cfg != nil && m.cfg.MonitorIdx > 0 {
			monIdx = m.cfg.MonitorIdx
		}
		args = append(args, "-filter_complex",
			fmt.Sprintf("ddagrab=output_idx=%d:framerate=%d:draw_mouse=1,hwdownload,format=bgra,scale=%d:%d,format=%s", monIdx, p.FPS, p.Width, p.Height, pix))
	} else {
		args = append(args, "-f", "gdigrab", "-framerate", fmt.Sprintf("%d", p.FPS),
			"-draw_mouse", "1", "-i", "desktop",
			"-vf", fmt.Sprintf("scale=%d:%d", p.Width, p.Height))
	}
	if m.encoder == "h264_qsv" {
		args = append(args,
			"-c:v", "h264_qsv",
			"-b:v", fmt.Sprintf("%dk", p.BitrateK),
			"-maxrate", fmt.Sprintf("%dk", p.BitrateK*5/4),
			"-bufsize", fmt.Sprintf("%dk", p.BitrateK),
			"-g", fmt.Sprintf("%d", p.GOP),
			"-bf", "0",
			"-profile:v", "baseline",
			"-look_ahead", "0",
			"-forced_idr", "1",
			"-async_depth", "1",
		)
	} else {
		args = append(args,
			"-c:v", "libx264",
			"-preset", "ultrafast",
			"-tune", "zerolatency",
			"-b:v", fmt.Sprintf("%dk", p.BitrateK),
			"-maxrate", fmt.Sprintf("%dk", p.BitrateK*5/4),
			"-bufsize", fmt.Sprintf("%dk", p.BitrateK),
			"-g", fmt.Sprintf("%d", p.GOP),
			"-bf", "0",
			"-profile:v", "baseline",
			"-pix_fmt", "yuv420p",
		)
	}
	args = append(args, "-f", "h264", "pipe:1")
	return args
}

// findAnnexBStartCode locates either a 3-byte (00 00 01) or 4-byte (00 00 00 01) Annex-B start code.
// Intel h264_qsv uses 4-byte start codes for SPS/PPS/SEI and 3-byte start codes for IDR/P slices!
func findAnnexBStartCode(buf []byte, from int) (idx int, scLen int) {
	n := len(buf)
	for i := from; i <= n-3; i++ {
		if buf[i] == 0 && buf[i+1] == 0 {
			if buf[i+2] == 1 {
				return i, 3
			}
			if i+3 < n && buf[i+2] == 0 && buf[i+3] == 1 {
				return i, 4
			}
		}
	}
	return -1, 0
}

var startCode4 = []byte{0, 0, 0, 1}

// streamH264ZeroCopy reads raw Annex-B H.264 NAL units from hardware h264_qsv (supporting BOTH
// 3-byte and 4-byte start codes!), automatically switching between Default and Winlogon desktops
// so Lock Screen, Login Screen, and UAC prompts stream live.
func (m *WebRTCManager) streamH264ZeroCopy(s *rtcSession) {
	frameDur := time.Second / time.Duration(s.profile.FPS)
	attempts := 0

	// Lightweight desktop watcher: restarts ffmpeg onto the new desktop whenever Windows locks/unlocks or opens UAC.
	go func() {
		t := time.NewTicker(300 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-s.stopCh:
				return
			case <-t.C:
				desk := activeInputDesktopName()
				s.cmdMu.Lock()
				cur := s.curDesktop
				p := s.cmd
				s.cmdMu.Unlock()
				if cur != "" && !strings.EqualFold(desk, cur) {
					m.onLog("stream", fmt.Sprintf("Desktop switched %s → %s; restarting capture", cur, desk))
					s.forceRestart.Store(true)
					if p != nil {
						p.Kill()
					}
				}
			}
		}
	}()

	for {
		select {
		case <-s.stopCh:
			return
		default:
		}
		attempts++
		if attempts > 6 {
			return
		}
		desk := activeInputDesktopName()
		isSecureDesk := strings.EqualFold(desk, "Winlogon") || strings.EqualFold(desk, "Screen-saver")
		// DXGI ddagrab is often denied on Winlogon Secure Desktop — use gdigrab cleanly on Lock/UAC screens!
		useDda := m.hasDda && !isSecureDesk && attempts <= 2
		args := m.buildFFmpegArgs(s.profile, useDda)
		ff := resolveFFmpegPath()
		proc, err := spawnFFmpegOnDesktop(ff, args, desk)
		if err != nil {
			m.onLog("stream", fmt.Sprintf("ffmpeg start error (%s, desk=%s): %v", ff, desk, err))
			time.Sleep(300 * time.Millisecond)
			continue
		}
		stdout := proc.stdout
		s.cmdMu.Lock()
		s.cmd = proc
		s.curDesktop = desk
		s.cmdMu.Unlock()

		m.onLog("stream", fmt.Sprintf("H.264 capture active (%s+%s desk=%s %dx%d@%d)",
			map[bool]string{true: "ddagrab", false: "gdigrab"}[useDda], m.encoder, desk, s.profile.Width, s.profile.Height, s.profile.FPS))

		gotBytes := 0
		buf := make([]byte, 0, 512*1024)
		tmp := make([]byte, 32*1024)
		var sps, pps []byte
		loggedFirst := false

		for {
			select {
			case <-s.stopCh:
				proc.Kill()
				proc.Wait()
				return
			default:
			}
			n, err := stdout.Read(tmp)
			if n > 0 {
				gotBytes += n
				buf = append(buf, tmp[:n]...)

				first, firstScLen := findAnnexBStartCode(buf, 0)
				if first < 0 {
					if len(buf) > 1024*1024 {
						buf = buf[:0]
					}
					continue
				}
				consumed := first
				pos := first
				scLen := firstScLen

				for {
					next, nextScLen := findAnnexBStartCode(buf, pos+scLen)
					if next < 0 {
						consumed = pos
						break
					}
					nalBody := buf[pos+scLen : next]
					if len(nalBody) > 0 {
						ntype := nalBody[0] & 0x1F
						switch ntype {
						case 7: // SPS — store normalized with 4-byte start code
							sps = make([]byte, 4+len(nalBody))
							copy(sps, startCode4)
							copy(sps[4:], nalBody)
						case 8: // PPS — store normalized with 4-byte start code
							pps = make([]byte, 4+len(nalBody))
							copy(pps, startCode4)
							copy(pps[4:], nalBody)
						case 5: // IDR Keyframe — ALWAYS prepend SPS + PPS so late/reconnected browsers decode instantly!
							if len(sps) > 0 && len(pps) > 0 {
								sample := make([]byte, 0, len(sps)+len(pps)+4+len(nalBody))
								sample = append(sample, sps...)
								sample = append(sample, pps...)
								sample = append(sample, startCode4...)
								sample = append(sample, nalBody...)
								s.writeMu.Lock()
								wErr := s.track.WriteSample(media.Sample{Data: sample, Duration: frameDur})
								s.writeMu.Unlock()
								if wErr == nil {
									nowMs := time.Now().UnixMilli()
									s.sentFrames.Add(1)
									s.sentBytes.Add(int64(len(sample)))
									s.sentIDRs.Add(1)
									s.lastIDRUnixMs.Store(nowMs)
									s.needIDR.Store(false)
									s.pliBurst.Store(0)
									m.totalFrames.Add(1)
									m.totalIDRs.Add(1)
									s.idrMu.Lock()
									s.lastIDR = sample
									s.lastIDRAtMs = nowMs
									s.idrMu.Unlock()
									if !loggedFirst {
										loggedFirst = true
										m.onLog("stream", fmt.Sprintf("First H.264 IDR keyframe sent (%d bytes)", len(sample)))
									}
								}
							}
						case 1: // P-frame (non-IDR slice)
							sample := make([]byte, 4+len(nalBody))
							copy(sample, startCode4)
							copy(sample[4:], nalBody)
							s.writeMu.Lock()
							wErr := s.track.WriteSample(media.Sample{Data: sample, Duration: frameDur})
							s.writeMu.Unlock()
							if wErr == nil {
								s.sentFrames.Add(1)
								s.sentBytes.Add(int64(len(sample)))
								m.totalFrames.Add(1)
							}
						}
					}
					consumed = next
					pos = next
					scLen = nextScLen
				}
				if consumed > 0 {
					remaining := len(buf) - consumed
					copy(buf, buf[consumed:])
					buf = buf[:remaining]
				}
			}
			if err != nil {
				if err != io.EOF && !s.forceRestart.Load() {
					m.onLog("webrtc", fmt.Sprintf("capture read ended: %v", err))
				}
				break
			}
		}
		proc.Wait()
		if s.forceRestart.Swap(false) {
			attempts = 0
			time.Sleep(20 * time.Millisecond)
			continue
		}
		if gotBytes > 200_000 {
			attempts = 0
		}
		time.Sleep(350 * time.Millisecond)
	}
}

func shortID(id string) string {
	if len(id) > 6 {
		return id[:6]
	}
	return id
}
