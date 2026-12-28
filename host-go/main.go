package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

type LogEntry struct {
	TS      int64  `json:"ts"`
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

type Server struct {
	port      int
	hostName  string
	deviceID  string
	webDir    string
	filesDir  string
	startedAt int64
	cfg       *AppConfig
	auth      *AuthStore
	signal    *SignalingHub
	inputCtrl *InputController
	privacy   *PrivacyController
	webrtc    *WebRTCManager

	logMu sync.Mutex
	logs  []LogEntry
}

func (s *Server) addLog(kind, msg string) {
	s.logMu.Lock()
	defer s.logMu.Unlock()
	entry := LogEntry{TS: time.Now().Unix(), Kind: kind, Message: msg}
	s.logs = append([]LogEntry{entry}, s.logs...)
	if len(s.logs) > 120 {
		s.logs = s.logs[:120]
	}
	log.Printf("[%s] %s", strings.ToUpper(kind), msg)
}

func (s *Server) getLogs() []LogEntry {
	s.logMu.Lock()
	defer s.logMu.Unlock()
	cp := make([]LogEntry, len(s.logs))
	copy(cp, s.logs)
	return cp
}

func isLocalRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if host != "127.0.0.1" && host != "::1" {
		return false
	}
	for _, h := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "Forwarded", "Cf-Connecting-Ip", "Tailscale-Funnel-Request"} {
		if r.Header.Get(h) != "" {
			return false
		}
	}
	reqHost := strings.ToLower(strings.Split(r.Host, ":")[0])
	return reqHost == "127.0.0.1" || reqHost == "localhost" || reqHost == "::1"
}

func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		return strings.TrimSpace(strings.Split(xff, ",")[0])
	}
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

func getIPs() (lanIPs, tsIPs []string) {
	ifaces, _ := net.Interfaces()
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipNet.IP.To4()
			if ip == nil {
				continue
			}
			if ip[0] == 169 && ip[1] == 254 {
				continue
			}
			if ip[0] == 100 && ip[1] >= 64 && ip[1] <= 127 {
				tsIPs = append(tsIPs, ip.String())
			} else {
				lanIPs = append(lanIPs, ip.String())
			}
		}
	}
	return lanIPs, tsIPs
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func safeFilename(name string) string {
	base := filepath.Base(name)
	var b strings.Builder
	for _, r := range base {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || strings.ContainsRune("._- ()", r) {
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		out = "upload.bin"
	}
	if len(out) > 120 {
		out = out[:120]
	}
	return out
}

func (s *Server) requireAuth(w http.ResponseWriter, r *http.Request) *Session {
	sess := s.auth.SessionFromRequest(r)
	if sess == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"detail": "Please sign in"})
		return nil
	}
	return sess
}

func (s *Server) requireOwner(w http.ResponseWriter, r *http.Request) *Session {
	sess := s.requireAuth(w, r)
	if sess == nil {
		return nil
	}
	owned, _, _ := s.auth.HostStatusFor(sess.Email)
	if !owned {
		writeJSON(w, http.StatusForbidden, map[string]string{"detail": "This PC belongs to a different account. Sign in with the same email used on the PC."})
		return nil
	}
	return sess
}

func getDiskFreeGB(dir string) float64 {
	var freeBytes, totalBytes, totalFree int64
	k32 := syscall.NewLazyDLL("kernel32.dll")
	proc := k32.NewProc("GetDiskFreeSpaceExW")
	p, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return 0
	}
	r, _, _ := proc.Call(
		uintptr(unsafePtrString(p)),
		uintptr(unsafePtrInt64(&freeBytes)),
		uintptr(unsafePtrInt64(&totalBytes)),
		uintptr(unsafePtrInt64(&totalFree)),
	)
	if r == 0 {
		return 0
	}
	return float64(freeBytes) / (1024 * 1024 * 1024)
}

func main() {
	exeDir, err := os.Getwd()
	if err != nil {
		exeDir = "."
	}
	webDir := filepath.Join(exeDir, "web")
	dataDir := filepath.Join(exeDir, "data")
	home, _ := os.UserHomeDir()
	// Under NT AUTHORITY\SYSTEM, UserHomeDir points to systemprofile — keep real user Downloads folder!
	if strings.Contains(strings.ToLower(home), "systemprofile") || home == "" {
		if saved, err := os.ReadFile(filepath.Join(dataDir, "files_dir.txt")); err == nil && len(strings.TrimSpace(string(saved))) > 0 {
			home = filepath.Dir(filepath.Dir(strings.TrimSpace(string(saved))))
		} else if matches, err := filepath.Glob(`C:\Users\*\Downloads\MyConnect`); err == nil && len(matches) > 0 {
			home = filepath.Dir(filepath.Dir(matches[0]))
		}
	}
	filesDir := filepath.Join(home, "Downloads", "MyConnect")
	_ = os.MkdirAll(filesDir, 0o755)
	_ = os.MkdirAll(dataDir, 0o755)
	if !strings.Contains(strings.ToLower(filesDir), "systemprofile") {
		_ = os.WriteFile(filepath.Join(dataDir, "files_dir.txt"), []byte(filesDir), 0o600)
	}

	hn, _ := os.Hostname()
	if hn == "" {
		hn = "Windows PC"
	}
	idFile := filepath.Join(dataDir, "device_id.txt")
	var devID string
	if b, err := os.ReadFile(idFile); err == nil && len(strings.TrimSpace(string(b))) > 0 {
		devID = strings.TrimSpace(string(b))
	} else {
		devID = "pc-" + randToken(6)
		_ = os.WriteFile(idFile, []byte(devID), 0o600)
	}

	cfg := loadAppConfig(dataDir)
	srv := &Server{
		port:      8765,
		hostName:  hn,
		deviceID:  devID,
		webDir:    webDir,
		filesDir:  filesDir,
		startedAt: time.Now().Unix(),
		cfg:       cfg,
		auth:      NewAuthStore(dataDir),
		signal:    NewSignalingHub(dataDir),
		inputCtrl: NewInputController(),
	}
	srv.webrtc = NewWebRTCManager(srv.inputCtrl, srv.addLog)
	srv.webrtc.SetConfig(cfg)
	srv.privacy = NewPrivacyController(srv.addLog, func(on bool) {
		srv.webrtc.BroadcastPrivacyState(on)
	})
	defer srv.privacy.Shutdown()
	capName, encName := srv.webrtc.Capabilities()
	srv.addLog("system", fmt.Sprintf("MyConnect Go Host started on :%d (%s+%s, audio=%v, turn=%v, mode=%s)",
		srv.port, capName, encName, srv.webrtc.hasAudio && cfg.AudioEnabled, cfg.TurnConfigured(), cfg.Mode))

	// Phase 4: Keep local host registered in the multi-PC account registry
	go func() {
		for {
			_, online, ownerEmail := srv.auth.HostStatusFor("")
			if ownerEmail != "" && online {
				sw, sh := getPhysicalScreenSize()
				c, e := srv.webrtc.Capabilities()
				srv.signal.Heartbeat(RegisteredHost{
					DeviceID:   srv.deviceID,
					Email:      ownerEmail,
					DeviceName: srv.hostName,
					OS:         "Windows 11",
					ScreenW:    sw,
					ScreenH:    sh,
					Capture:    c,
					Encoder:    e,
					PublicURL:  cfg.PublicBaseURL,
				})
			}
			time.Sleep(20 * time.Second)
		}
	}()

	// Live PC -> Phone Clipboard Auto-Sync (only while a viewer is connected; never logs clipboard text!)
	go func() {
		lastClip := getClipboardText()
		for {
			time.Sleep(900 * time.Millisecond)
			if srv.webrtc.ActiveCount() == 0 {
				continue
			}
			cur := getClipboardText()
			if cur == "" || cur == lastClip {
				continue
			}
			if len(cur) > 32000 {
				cur = cur[:32000]
			}
			lastClip = cur
			srv.webrtc.BroadcastClipboard(cur)
			srv.addLog("sync", fmt.Sprintf("PC→Phone clipboard auto-synced (%d chars)", len([]rune(cur))))
		}
	}()

	mux := http.NewServeMux()

	// Production Health Check
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		c, e := srv.webrtc.Capabilities()
		writeJSON(w, 200, map[string]any{
			"ok":                      true,
			"version":                 "2.0.0-go",
			"uptime_sec":              time.Now().Unix() - srv.startedAt,
			"mode":                    srv.cfg.Mode,
			"active_viewers":          srv.webrtc.ActiveCount(),
			"capture":                 c,
			"encoder":                 e,
			"ffmpeg_found":            resolveFFmpegPath() != "ffmpeg",
			"audio_available":         srv.webrtc.hasAudio && srv.cfg.AudioEnabled,
			"turn_configured":         srv.cfg.TurnConfigured(),
			"google_oauth_configured": srv.cfg.GoogleOAuthConfigured(),
		})
	})

	// Public client config (never leaks secrets — only OAuth public client ID & flags)
	mux.HandleFunc("/api/public/config", func(w http.ResponseWriter, r *http.Request) {
		_, _, ownerEmail := srv.auth.HostStatusFor("")
		writeJSON(w, 200, map[string]any{
			"mode":                    srv.cfg.Mode,
			"google_oauth_configured": srv.cfg.GoogleOAuthConfigured(),
			"google_client_id":        srv.cfg.GoogleClientID,
			"turn_configured":         srv.cfg.TurnConfigured(),
			"audio_available":         srv.webrtc.hasAudio && srv.cfg.AudioEnabled,
			"allow_public_signup":     srv.cfg.PublicSignupAllowed(ownerEmail != ""),
		})
	})

	// Authenticated ICE server list (includes TURN credentials ONLY for owner!)
	mux.HandleFunc("/api/web/config", func(w http.ResponseWriter, r *http.Request) {
		if srv.requireOwner(w, r) == nil {
			return
		}
		writeJSON(w, 200, map[string]any{
			"ice_servers":     srv.cfg.ICEServersJSON(),
			"turn_configured": srv.cfg.TurnConfigured(),
			"audio_available": srv.webrtc.hasAudio && srv.cfg.AudioEnabled,
			"monitor_idx":     srv.cfg.MonitorIdx,
			"monitors":        listMonitors(),
		})
	})

	// Live Multi-Monitor Switcher (owner only)
	mux.HandleFunc("/api/web/monitor", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]string{"detail": "Method not allowed"})
			return
		}
		if srv.requireOwner(w, r) == nil {
			return
		}
		var body struct {
			MonitorIdx int `json:"monitor_idx"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, 400, map[string]string{"detail": "Invalid JSON"})
			return
		}
		mons := listMonitors()
		if body.MonitorIdx < 0 || body.MonitorIdx >= len(mons) {
			writeJSON(w, 400, map[string]string{"detail": "Invalid monitor index"})
			return
		}
		srv.webrtc.SetMonitor(body.MonitorIdx)
		if err := srv.cfg.Save(); err != nil {
			srv.addLog("system", "Failed to save monitor_idx: "+err.Error())
		}
		srv.addLog("stream", fmt.Sprintf("Switched active display to %s (saved)", mons[body.MonitorIdx].Name))
		writeJSON(w, 200, map[string]any{"ok": true, "monitor_idx": body.MonitorIdx, "monitors": mons})
	})

	// Phase 4: Google Sign-In (enabled when google_client_id is set in data/config.json or env)
	mux.HandleFunc("/api/auth/google", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]string{"detail": "Method not allowed"})
			return
		}
		var body struct {
			IDToken string `json:"id_token"`
			Role    string `json:"role"`
			Device  string `json:"device"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, 400, map[string]string{"detail": "Invalid JSON"})
			return
		}
		if body.Role == "pc" && !isLocalRequest(r) {
			writeJSON(w, 403, map[string]string{"detail": "PC host login is local only"})
			return
		}
		email, name, err := verifyGoogleIDToken(body.IDToken, srv.cfg.GoogleClientID)
		if err != nil {
			writeJSON(w, 401, map[string]string{"detail": err.Error()})
			return
		}
		if body.Device == "" {
			if body.Role == "pc" {
				body.Device = srv.hostName
			} else {
				body.Device = "Mobile Browser (Google)"
			}
		}
		sess, acc, err := srv.auth.LoginOrCreateGoogle(email, name, body.Role, body.Device, clientIP(r))
		if err != nil {
			writeJSON(w, 400, map[string]string{"detail": err.Error()})
			return
		}
		setSessionCookie(w, r, sess.Token)
		srv.addLog("auth", fmt.Sprintf("Google Sign-In: %s (%s)", acc.Email, sess.Role))
		writeJSON(w, 200, map[string]any{"ok": true, "email": acc.Email, "display_name": acc.DisplayName, "role": sess.Role})
	})

	// Phase 4: Multi-PC Registry & WebRTC Signaling Broker (strictly scoped per user account)
	mux.HandleFunc("/api/registry/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]string{"detail": "Method not allowed"})
			return
		}
		sess := srv.requireAuth(w, r)
		if sess == nil {
			return
		}
		var h RegisteredHost
		if err := json.NewDecoder(r.Body).Decode(&h); err != nil || h.DeviceID == "" {
			writeJSON(w, 400, map[string]string{"detail": "Invalid host payload"})
			return
		}
		h.Email = sess.Email
		srv.signal.Heartbeat(h)
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	mux.HandleFunc("/api/registry/devices", func(w http.ResponseWriter, r *http.Request) {
		sess := srv.requireAuth(w, r)
		if sess == nil {
			return
		}
		writeJSON(w, 200, map[string]any{"devices": srv.signal.DevicesFor(sess.Email)})
	})
	mux.HandleFunc("/api/signal/push", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]string{"detail": "Method not allowed"})
			return
		}
		sess := srv.requireAuth(w, r)
		if sess == nil {
			return
		}
		var sig PendingSignal
		if err := json.NewDecoder(r.Body).Decode(&sig); err != nil || sig.ToID == "" || sig.SDP == "" {
			writeJSON(w, 400, map[string]string{"detail": "Invalid signal payload"})
			return
		}
		sig.Email = sess.Email
		sig.ID = randToken(8)
		srv.signal.PushSignal(sig)
		writeJSON(w, 200, map[string]any{"ok": true, "id": sig.ID})
	})
	mux.HandleFunc("/api/signal/poll", func(w http.ResponseWriter, r *http.Request) {
		sess := srv.requireAuth(w, r)
		if sess == nil {
			return
		}
		toID := strings.TrimSpace(r.URL.Query().Get("device_id"))
		if toID == "" {
			writeJSON(w, 400, map[string]string{"detail": "Missing device_id"})
			return
		}
		writeJSON(w, 200, map[string]any{"signals": srv.signal.PopSignals(toID, sess.Email)})
	})

	// Static PWA files
	mux.Handle("/web/", http.StripPrefix("/web/", http.FileServer(http.Dir(webDir))))

	// Dedicated pages: /landing (Public Marketing), /pc (Host), /app (Mobile/Remote)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		if isLocalRequest(r) {
			http.Redirect(w, r, "/pc", http.StatusFound)
			return
		}
		http.ServeFile(w, r, filepath.Join(webDir, "landing.html"))
	})

	mux.HandleFunc("/landing", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join(webDir, "landing.html"))
	})

	mux.HandleFunc("/pc", func(w http.ResponseWriter, r *http.Request) {
		if !isLocalRequest(r) {
			http.Redirect(w, r, "/app", http.StatusFound)
			return
		}
		http.ServeFile(w, r, filepath.Join(webDir, "pc.html"))
	})

	mux.HandleFunc("/app", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join(webDir, "index.html"))
	})

	// ---- Account Auth (Both Dashboards) ----
	mux.HandleFunc("/api/auth/register", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]string{"detail": "Method not allowed"})
			return
		}
		var body struct {
			Email       string `json:"email"`
			Password    string `json:"password"`
			DisplayName string `json:"display_name"`
			Role        string `json:"role"`
			Device      string `json:"device"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, 400, map[string]string{"detail": "Invalid JSON"})
			return
		}
		if body.Role == "pc" && !isLocalRequest(r) {
			writeJSON(w, 403, map[string]string{"detail": "PC host registration is only allowed locally on this computer"})
			return
		}
		if body.Device == "" {
			if body.Role == "pc" {
				body.Device = srv.hostName
			} else {
				body.Device = "Mobile Browser"
			}
		}
		_, _, ownerEmail := srv.auth.HostStatusFor("")
		if !isLocalRequest(r) && !srv.cfg.PublicSignupAllowed(ownerEmail != "") {
			srv.addLog("security", "Blocked unauthorized remote signup attempt from "+clientIP(r))
			writeJSON(w, 403, map[string]string{"detail": "Public signup is disabled on this private PC host"})
			return
		}
		sess, acc, err := srv.auth.Register(body.Email, body.Password, body.DisplayName, body.Role, body.Device, clientIP(r))
		if err != nil {
			writeJSON(w, 400, map[string]string{"detail": err.Error()})
			return
		}
		setSessionCookie(w, r, sess.Token)
		srv.addLog("auth", fmt.Sprintf("Account registered & signed in: %s (%s)", acc.Email, sess.Role))
		writeJSON(w, 200, map[string]any{"ok": true, "email": acc.Email, "display_name": acc.DisplayName, "role": sess.Role})
	})

	mux.HandleFunc("/api/auth/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]string{"detail": "Method not allowed"})
			return
		}
		var body struct {
			Email    string `json:"email"`
			Password string `json:"password"`
			TOTPCode string `json:"totp_code"`
			Role     string `json:"role"`
			Device   string `json:"device"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, 400, map[string]string{"detail": "Invalid JSON"})
			return
		}
		if body.Role == "pc" && !isLocalRequest(r) {
			writeJSON(w, 403, map[string]string{"detail": "PC host login is only allowed locally on this computer"})
			return
		}
		if body.Device == "" {
			if body.Role == "pc" {
				body.Device = srv.hostName
			} else {
				body.Device = "Mobile Browser"
			}
		}
		sess, acc, err := srv.auth.LoginWith2FA(body.Email, body.Password, body.TOTPCode, body.Role, body.Device, clientIP(r))
		if err == errNeeds2FA {
			writeJSON(w, 401, map[string]any{"requires_2fa": true, "detail": "Enter your 6-digit authenticator code (or recovery code)"})
			return
		}
		if err != nil {
			srv.addLog("security", "Failed login attempt from "+clientIP(r))
			writeJSON(w, 401, map[string]string{"detail": err.Error()})
			return
		}
		setSessionCookie(w, r, sess.Token)
		srv.addLog("auth", fmt.Sprintf("Signed in: %s (%s)", acc.Email, sess.Role))
		writeJSON(w, 200, map[string]any{"ok": true, "email": acc.Email, "display_name": acc.DisplayName, "role": sess.Role})
	})

	// ---- Security Center: TOTP 2FA, Change Password, Sign Out All Others ----
	mux.HandleFunc("/api/auth/2fa/setup", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]string{"detail": "Method not allowed"})
			return
		}
		sess := srv.requireAuth(w, r)
		if sess == nil {
			return
		}
		secret, uri, err := srv.auth.StartTOTPSetup(sess.Email)
		if err != nil {
			writeJSON(w, 400, map[string]string{"detail": err.Error()})
			return
		}
		srv.addLog("security", "Started 2FA Authenticator setup for "+sess.Email)
		writeJSON(w, 200, map[string]any{"ok": true, "secret": secret, "otpauth_url": uri})
	})

	mux.HandleFunc("/api/auth/2fa/enable", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]string{"detail": "Method not allowed"})
			return
		}
		sess := srv.requireAuth(w, r)
		if sess == nil {
			return
		}
		var body struct {
			Code string `json:"code"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, 400, map[string]string{"detail": "Invalid JSON"})
			return
		}
		codes, err := srv.auth.EnableTOTP(sess.Email, body.Code)
		if err != nil {
			writeJSON(w, 400, map[string]string{"detail": err.Error()})
			return
		}
		srv.addLog("security", "2FA Authenticator ENABLED for "+sess.Email)
		writeJSON(w, 200, map[string]any{"ok": true, "recovery_codes": codes})
	})

	mux.HandleFunc("/api/auth/2fa/disable", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]string{"detail": "Method not allowed"})
			return
		}
		sess := srv.requireAuth(w, r)
		if sess == nil {
			return
		}
		var body struct {
			Password string `json:"password"`
			Code     string `json:"code"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, 400, map[string]string{"detail": "Invalid JSON"})
			return
		}
		if err := srv.auth.DisableTOTP(sess.Email, body.Password, body.Code); err != nil {
			writeJSON(w, 400, map[string]string{"detail": err.Error()})
			return
		}
		srv.addLog("security", "2FA Authenticator DISABLED for "+sess.Email)
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/auth/password", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]string{"detail": "Method not allowed"})
			return
		}
		sess := srv.requireAuth(w, r)
		if sess == nil {
			return
		}
		var body struct {
			CurrentPassword string `json:"current_password"`
			NewPassword     string `json:"new_password"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, 400, map[string]string{"detail": "Invalid JSON"})
			return
		}
		revoked, err := srv.auth.ChangePassword(sess.Email, body.CurrentPassword, body.NewPassword, sess.TokenHash)
		if err != nil {
			writeJSON(w, 400, map[string]string{"detail": err.Error()})
			return
		}
		srv.addLog("security", fmt.Sprintf("Password changed for %s (revoked %d other sessions)", sess.Email, revoked))
		writeJSON(w, 200, map[string]any{"ok": true, "revoked": revoked})
	})

	mux.HandleFunc("/api/auth/logout-all", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]string{"detail": "Method not allowed"})
			return
		}
		sess := srv.requireAuth(w, r)
		if sess == nil {
			return
		}
		revoked := srv.auth.LogoutAllOther(sess.Email, sess.TokenHash)
		srv.addLog("security", fmt.Sprintf("Signed out %d other device(s) for %s", revoked, sess.Email))
		writeJSON(w, 200, map[string]any{"ok": true, "revoked": revoked})
	})

	mux.HandleFunc("/api/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		if sess := srv.auth.SessionFromRequest(r); sess != nil && len(sess.TokenHash) >= 12 {
			srv.webrtc.CloseSession(sess.TokenHash[:12])
		}
		srv.auth.Logout(r)
		clearSessionCookie(w)
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/auth/me", func(w http.ResponseWriter, r *http.Request) {
		sess := srv.auth.SessionFromRequest(r)
		if sess == nil {
			writeJSON(w, 200, map[string]any{"authenticated": false})
			return
		}
		acc := srv.auth.GetAccount(sess.Email)
		owned, online, ownerEmail := srv.auth.HostStatusFor(sess.Email)
		sw, sh := getPhysicalScreenSize()
		capName, encName := srv.webrtc.Capabilities()
		pcs := []map[string]any{}
		if owned && online {
			pcs = append(pcs, map[string]any{
				"device_id":              srv.deviceID,
				"device_name":            srv.hostName,
				"os":                     "Windows 11",
				"online":                 true,
				"screen_width":           sw,
				"screen_height":          sh,
				"capture":                capName,
				"encoder":                encName,
				"remote_control_enabled": srv.inputCtrl.IsEnabled(),
			})
		}
		name := sess.Email
		totpOn := false
		if acc != nil {
			name = acc.DisplayName
			totpOn = acc.TOTPEnabled
		}
		writeJSON(w, 200, map[string]any{
			"authenticated": true,
			"email":         sess.Email,
			"display_name":  name,
			"role":          sess.Role,
			"totp_enabled":  totpOn,
			"owns_this_pc":  owned,
			"host_online":   online,
			"owner_set":     ownerEmail != "",
			"pcs":           pcs,
		})
	})

	// ---- PC Dashboard Endpoints (localhost + owner account) ----
	mux.HandleFunc("/api/pc/overview", func(w http.ResponseWriter, r *http.Request) {
		if !isLocalRequest(r) {
			writeJSON(w, 403, map[string]string{"detail": "Local PC dashboard only"})
			return
		}
		sess := srv.requireAuth(w, r)
		if sess == nil {
			return
		}
		lanIPs, tsIPs := getIPs()
		sw, sh := getPhysicalScreenSize()
		capName, encName := srv.webrtc.Capabilities()
		owned, hostOnline, _ := srv.auth.HostStatusFor(sess.Email)
		batPct, batChg, batOK := getBatteryStatus()
		var batVal any
		if batOK {
			batVal = batPct
		}
		frames, idrs, plis, recoveries := srv.webrtc.StreamMetrics()
		writeJSON(w, 200, map[string]any{
			"device_id":              srv.deviceID,
			"device_name":            srv.hostName,
			"email":                  sess.Email,
			"owns_this_pc":           owned,
			"host_online":            hostOnline,
			"capture":                capName,
			"encoder":                encName,
			"screen_width":           sw,
			"screen_height":          sh,
			"ram_used_pct":           getMemoryLoadPct(),
			"disk_free_gb":           round1(getDiskFreeGB(home)),
			"battery_pct":            batVal,
			"battery_charging":       batChg,
			"lan_ips":                lanIPs,
			"tailscale_ips":          tsIPs,
			"active_viewers":         srv.webrtc.ActiveCount(),
			"sent_frames":            frames,
			"sent_idrs":              idrs,
			"pli_count":              plis,
			"recovery_restarts":      recoveries,
			"audio_available":        srv.webrtc.hasAudio && srv.cfg.AudioEnabled,
			"turn_configured":        srv.cfg.TurnConfigured(),
			"google_oauth_configured": srv.cfg.GoogleOAuthConfigured(),
			"monitor_idx":            srv.cfg.MonitorIdx,
			"monitors":               listMonitors(),
			"mode":                   srv.cfg.Mode,
			"remote_control_enabled": srv.inputCtrl.IsEnabled(),
			"privacy_mode":           srv.privacy.IsEnabled(),
			"totp_enabled":           func() bool { a := srv.auth.GetAccount(sess.Email); return a != nil && a.TOTPEnabled }(),
			"allow_public_signup":    srv.cfg.PublicSignupAllowed(true),
			"devices":                srv.auth.DevicesForAccount(sess.Email),
			"logs":                   srv.getLogs(),
		})
	})

	mux.HandleFunc("/api/pc/host-toggle", func(w http.ResponseWriter, r *http.Request) {
		if !isLocalRequest(r) {
			writeJSON(w, 403, map[string]string{"detail": "Local PC only"})
			return
		}
		sess := srv.requireOwner(w, r)
		if sess == nil {
			return
		}
		var body struct {
			Online bool `json:"online"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		srv.auth.SetHostOnline(sess.Email, body.Online)
		if !body.Online {
			srv.webrtc.CloseAll()
		}
		srv.addLog("host", fmt.Sprintf("PC hosting %s by %s", map[bool]string{true: "ONLINE", false: "OFFLINE"}[body.Online], sess.Email))
		writeJSON(w, 200, map[string]any{"online": body.Online})
	})

	mux.HandleFunc("/api/pc/disconnect-all", func(w http.ResponseWriter, r *http.Request) {
		if !isLocalRequest(r) {
			writeJSON(w, 403, map[string]string{"detail": "Local PC only"})
			return
		}
		sess := srv.requireOwner(w, r)
		if sess == nil {
			return
		}
		srv.webrtc.CloseAll()
		srv.addLog("security", "Disconnected all active viewers from PC dashboard")
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/pc/revoke/", func(w http.ResponseWriter, r *http.Request) {
		if !isLocalRequest(r) {
			writeJSON(w, 403, map[string]string{"detail": "Local PC only"})
			return
		}
		sess := srv.requireOwner(w, r)
		if sess == nil {
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/api/pc/revoke/")
		if !srv.auth.RevokeDeviceByPrefix(sess.Email, id) {
			writeJSON(w, 404, map[string]string{"detail": "Device session not found"})
			return
		}
		srv.webrtc.CloseSession(id)
		srv.addLog("security", "Revoked device session "+id)
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	// ---- WebRTC Signaling (Account-Isolated!) ----
	mux.HandleFunc("/api/web/offer", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]string{"detail": "Method not allowed"})
			return
		}
		sess := srv.requireOwner(w, r)
		if sess == nil {
			return
		}
		_, online, _ := srv.auth.HostStatusFor(sess.Email)
		if !online {
			writeJSON(w, 503, map[string]string{"detail": "PC hosting is turned off on the PC dashboard"})
			return
		}
		var body struct {
			SDP     string `json:"sdp"`
			Type    string `json:"type"`
			Profile string `json:"profile"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, 400, map[string]string{"detail": "Invalid offer JSON"})
			return
		}
		sid := sess.TokenHash
		if len(sid) > 12 {
			sid = sid[:12]
		}
		res, err := srv.webrtc.HandleOffer(sid, sess.Email, body.SDP, body.Type, body.Profile)
		if err != nil {
			srv.addLog("webrtc", "Offer failed: "+err.Error())
			writeJSON(w, 500, map[string]string{"detail": err.Error()})
			return
		}
		writeJSON(w, 200, res)
	})

	mux.HandleFunc("/api/web/disconnect", func(w http.ResponseWriter, r *http.Request) {
		sess := srv.requireAuth(w, r)
		if sess == nil {
			return
		}
		sid := sess.TokenHash
		if len(sid) > 12 {
			sid = sid[:12]
		}
		srv.webrtc.CloseSession(sid)
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	// ---- O+ Features: Stats, Clipboard, Files, Screenshot, Quick Launch, Media, Lock ----
	mux.HandleFunc("/api/web/stats", func(w http.ResponseWriter, r *http.Request) {
		if srv.requireOwner(w, r) == nil {
			return
		}
		sw, sh := getPhysicalScreenSize()
		batPct, batChg, batOK := getBatteryStatus()
		var batVal any
		if batOK {
			batVal = batPct
		}
		writeJSON(w, 200, map[string]any{
			"ram_used_pct":           getMemoryLoadPct(),
			"disk_free_gb":           round1(getDiskFreeGB(home)),
			"battery_pct":            batVal,
			"battery_charging":       batChg,
			"screen":                 fmt.Sprintf("%dx%d", sw, sh),
			"remote_control_enabled": srv.inputCtrl.IsEnabled(),
			"privacy_mode":           srv.privacy.IsEnabled(),
		})
	})

	mux.HandleFunc("/api/web/clipboard", func(w http.ResponseWriter, r *http.Request) {
		if srv.requireOwner(w, r) == nil {
			return
		}
		if r.Method == http.MethodGet {
			writeJSON(w, 200, map[string]any{"text": getClipboardText()})
			return
		}
		var body struct {
			Text string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, 400, map[string]string{"detail": "Invalid JSON"})
			return
		}
		setClipboardText(body.Text)
		srv.addLog("sync", fmt.Sprintf("Clipboard updated (%d chars)", len(body.Text)))
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/web/files/list", func(w http.ResponseWriter, r *http.Request) {
		if srv.requireOwner(w, r) == nil {
			return
		}
		entries, _ := os.ReadDir(srv.filesDir)
		type fi struct {
			Name  string `json:"name"`
			Size  int64  `json:"size"`
			MTime int64  `json:"mtime"`
		}
		list := make([]fi, 0)
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			list = append(list, fi{Name: e.Name(), Size: info.Size(), MTime: info.ModTime().Unix()})
		}
		sort.Slice(list, func(i, j int) bool { return list[i].MTime > list[j].MTime })
		if len(list) > 100 {
			list = list[:100]
		}
		writeJSON(w, 200, map[string]any{"folder": srv.filesDir, "files": list})
	})

	mux.HandleFunc("/api/web/files/upload", func(w http.ResponseWriter, r *http.Request) {
		if srv.requireOwner(w, r) == nil {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 500<<20)
		if err := r.ParseMultipartForm(16 << 20); err != nil {
			writeJSON(w, 400, map[string]string{"detail": "Upload error: " + err.Error()})
			return
		}
		file, hdr, err := r.FormFile("file")
		if err != nil {
			writeJSON(w, 400, map[string]string{"detail": "Missing file"})
			return
		}
		defer file.Close()
		safe := safeFilename(hdr.Filename)
		dest := filepath.Join(srv.filesDir, safe)
		if _, err := os.Stat(dest); err == nil {
			ext := filepath.Ext(safe)
			stem := strings.TrimSuffix(safe, ext)
			dest = filepath.Join(srv.filesDir, fmt.Sprintf("%s_%d%s", stem, time.Now().Unix(), ext))
		}
		out, err := os.Create(dest)
		if err != nil {
			writeJSON(w, 500, map[string]string{"detail": err.Error()})
			return
		}
		h := sha256.New()
		n, err := io.Copy(io.MultiWriter(out, h), file)
		_ = out.Close()
		if err != nil {
			_ = os.Remove(dest)
			writeJSON(w, 500, map[string]string{"detail": err.Error()})
			return
		}
		sum := strings.ToUpper(hex.EncodeToString(h.Sum(nil))[:16])
		srv.addLog("file", fmt.Sprintf("Uploaded %s (%d bytes, sha256=%s)", filepath.Base(dest), n, sum))
		writeJSON(w, 200, map[string]any{"ok": true, "name": filepath.Base(dest), "size": n, "sha256": sum})
	})

	mux.HandleFunc("/api/web/files/download/", func(w http.ResponseWriter, r *http.Request) {
		if srv.requireOwner(w, r) == nil {
			return
		}
		name := safeFilename(strings.TrimPrefix(r.URL.Path, "/api/web/files/download/"))
		target := filepath.Join(srv.filesDir, name)
		absDir, _ := filepath.Abs(srv.filesDir)
		absTarget, _ := filepath.Abs(target)
		if !strings.HasPrefix(absTarget, absDir+string(filepath.Separator)) {
			writeJSON(w, 403, map[string]string{"detail": "Invalid path"})
			return
		}
		if _, err := os.Stat(absTarget); err != nil {
			writeJSON(w, 404, map[string]string{"detail": "File not found"})
			return
		}
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
		http.ServeFile(w, r, absTarget)
	})

	mux.HandleFunc("/api/web/screenshot", func(w http.ResponseWriter, r *http.Request) {
		if srv.requireOwner(w, r) == nil {
			return
		}
		cmd := exec.Command(resolveFFmpegPath(), "-hide_banner", "-loglevel", "error",
			"-f", "gdigrab", "-i", "desktop", "-frames:v", "1", "-f", "image2pipe", "-vcodec", "png", "pipe:1")
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		pngData, err := cmd.Output()
		if err != nil || len(pngData) == 0 {
			writeJSON(w, 500, map[string]string{"detail": "Screenshot failed"})
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Content-Disposition", `attachment; filename="myconnect-screenshot.png"`)
		_, _ = w.Write(pngData)
	})

	mux.HandleFunc("/api/web/system/", func(w http.ResponseWriter, r *http.Request) {
		if srv.requireOwner(w, r) == nil {
			return
		}
		act := strings.ToLower(strings.TrimPrefix(r.URL.Path, "/api/web/system/"))
		switch act {
		case "unlock":
			if r.Method != http.MethodPost {
				writeJSON(w, 405, map[string]string{"detail": "Method not allowed"})
				return
			}
			pwBytes, err := os.ReadFile(filepath.Join(dataDir, "unlock_secret.txt"))
			if err != nil {
				writeJSON(w, 400, map[string]string{"detail": "No unlock password configured on host"})
				return
			}
			pw := strings.TrimSpace(string(pwBytes))
			if pw == "" {
				writeJSON(w, 400, map[string]string{"detail": "Unlock password file is empty"})
				return
			}
			srv.inputCtrl.SetEnabled(true)
			srv.addLog("security", "Auto-unlock triggered by owner")
			go func(password string) {
				// 1. Wake screen / dismiss lock-screen cover
				sendVK(0x20, false)
				time.Sleep(15 * time.Millisecond)
				sendVK(0x20, true)
				time.Sleep(650 * time.Millisecond)
				// 2. Type password directly into active winlogon desktop
				sendUnicodeText(password)
				time.Sleep(120 * time.Millisecond)
				// 3. Submit Enter
				sendVK(0x0D, false)
				time.Sleep(15 * time.Millisecond)
				sendVK(0x0D, true)
			}(pw)
			writeJSON(w, 200, map[string]any{"ok": true})
		case "lock":
			lockWorkstation()
			srv.addLog("security", "Locked PC")
			writeJSON(w, 200, map[string]any{"ok": true})
		case "monitor_off":
			monitorOff()
			srv.addLog("power", "Turned physical monitor off (session stays unlocked & live)")
			writeJSON(w, 200, map[string]any{"ok": true})
		case "privacy", "toggle_privacy":
			if r.Method != http.MethodPost {
				writeJSON(w, 405, map[string]string{"detail": "Method not allowed"})
				return
			}
			next := !srv.privacy.IsEnabled()
			if act == "privacy" {
				var body struct {
					Enabled *bool `json:"enabled"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				if body.Enabled != nil {
					next = *body.Enabled
				}
			}
			if err := srv.privacy.SetEnabled(next); err != nil {
				srv.addLog("security", "Privacy Screen error: "+err.Error())
				writeJSON(w, 500, map[string]string{"detail": err.Error()})
				return
			}
			writeJSON(w, 200, map[string]any{"ok": true, "privacy_mode": srv.privacy.IsEnabled()})
		case "restart":
			if r.Method != http.MethodPost {
				writeJSON(w, 405, map[string]string{"detail": "Method not allowed"})
				return
			}
			var body struct {
				Confirm bool `json:"confirm"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if !body.Confirm {
				writeJSON(w, 400, map[string]string{"detail": "Confirmation required to restart PC"})
				return
			}
			srv.addLog("power", "Remote PC restart initiated (5s delay)")
			startDetached("shutdown.exe", "/r", "/t", "5", "/c", "MyConnect remote restart")
			writeJSON(w, 200, map[string]any{"ok": true, "delay_sec": 5})
		case "shutdown":
			if r.Method != http.MethodPost {
				writeJSON(w, 405, map[string]string{"detail": "Method not allowed"})
				return
			}
			var body struct {
				Confirm bool `json:"confirm"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if !body.Confirm {
				writeJSON(w, 400, map[string]string{"detail": "Confirmation required to shut down PC"})
				return
			}
			srv.addLog("power", "Remote PC shutdown initiated (5s delay)")
			startDetached("shutdown.exe", "/s", "/t", "5", "/c", "MyConnect remote shutdown")
			writeJSON(w, 200, map[string]any{"ok": true, "delay_sec": 5})
		case "sleep":
			if r.Method != http.MethodPost {
				writeJSON(w, 405, map[string]string{"detail": "Method not allowed"})
				return
			}
			var body struct {
				Confirm bool `json:"confirm"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if !body.Confirm {
				writeJSON(w, 400, map[string]string{"detail": "Confirmation required to sleep PC"})
				return
			}
			srv.addLog("power", "Remote PC sleep initiated")
			startDetached("rundll32.exe", "powrprof.dll,SetSuspendState", "0,1,0")
			writeJSON(w, 200, map[string]any{"ok": true})
		case "toggle_control":
			next := !srv.inputCtrl.IsEnabled()
			srv.inputCtrl.SetEnabled(next)
			srv.webrtc.BroadcastControlState(next)
			srv.addLog("security", fmt.Sprintf("Remote control %s", map[bool]string{true: "ENABLED", false: "PAUSED"}[next]))
			writeJSON(w, 200, map[string]any{"ok": true, "remote_control_enabled": next})
		case "enable_control":
			srv.inputCtrl.SetEnabled(true)
			srv.webrtc.BroadcastControlState(true)
			srv.addLog("security", "Remote control ENABLED")
			writeJSON(w, 200, map[string]any{"ok": true, "remote_control_enabled": true})
		case "vol_up", "vol_down", "vol_mute", "media_play", "media_next", "media_prev":
			srv.inputCtrl.HandleJSONCommand(map[string]any{"type": "KEY_PRESS", "key": act})
			writeJSON(w, 200, map[string]any{"ok": true})
		case "open_explorer":
			startDetached("explorer.exe")
			writeJSON(w, 200, map[string]any{"ok": true})
		case "open_notepad":
			startDetached("notepad.exe")
			writeJSON(w, 200, map[string]any{"ok": true})
		case "open_calc":
			startDetached("calc.exe")
			writeJSON(w, 200, map[string]any{"ok": true})
		case "open_taskmgr":
			srv.inputCtrl.HandleJSONCommand(map[string]any{"type": "HOTKEY", "keys": []any{"ctrl", "shift", "esc"}})
			srv.addLog("action", "Opened Task Manager via Ctrl+Shift+Esc")
			writeJSON(w, 200, map[string]any{"ok": true})
		case "open_chrome":
			startDetached("cmd.exe", "/c", "start", "https://www.google.com")
			writeJSON(w, 200, map[string]any{"ok": true})
		case "open_youtube":
			startDetached("cmd.exe", "/c", "start", "https://www.youtube.com")
			writeJSON(w, 200, map[string]any{"ok": true})
		default:
			writeJSON(w, 400, map[string]string{"detail": "Unsupported action"})
		}
	})

	addr := fmt.Sprintf("0.0.0.0:%d", srv.port)
	log.Printf("PC Dashboard:     http://127.0.0.1:%d/pc", srv.port)
	log.Printf("Mobile Dashboard: http://127.0.0.1:%d/app", srv.port)
	log.Fatal(http.ListenAndServe(addr, securityMiddleware(mux)))
}

// securityMiddleware adds hardened browser security headers and strict Origin CSRF checks on POST requests.
func securityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Permissions-Policy", "camera=(), geolocation=(), payment=()")

		// Prevent mobile browsers/WebViews from serving stale cached UI after restarts or updates.
		p := r.URL.Path
		if p == "/" || p == "/app" || p == "/pc" || p == "/landing" || strings.HasPrefix(p, "/web/") {
			w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
			w.Header().Set("Pragma", "no-cache")
			w.Header().Set("Expires", "0")
		}

		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete {
			if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
				host := strings.ToLower(r.Host)
				if fHost := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); fHost != "" {
					host = strings.ToLower(fHost)
				}
				lo := strings.ToLower(origin)
				if !strings.HasPrefix(lo, "http://"+host) && !strings.HasPrefix(lo, "https://"+host) {
					writeJSON(w, http.StatusForbidden, map[string]string{"detail": "Cross-origin request blocked"})
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) HostStatus(srv *Server, email string) (owned bool, online bool, owner string) {
	return srv.auth.HostStatusFor(email)
}

func startDetached(name string, args ...string) {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Start()
}

func round1(v float64) float64 {
	return float64(int(v*10+0.5)) / 10
}
