package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/pion/webrtc/v4"
)

// AppConfig holds optional user-supplied settings loaded from data/config.json
// and overridden by environment variables. Zero secrets are hardcoded in code.
type AppConfig struct {
	TurnURL        string `json:"turn_url"`
	TurnUsername   string `json:"turn_username"`
	TurnCredential string `json:"turn_credential"`
	GoogleClientID string `json:"google_client_id"`
	MonitorIdx     int    `json:"monitor_idx"`
	AudioEnabled   bool   `json:"audio_enabled"`
	Mode              string `json:"mode"` // "host" (default) or "relay" (Phase 4 central signaling server)
	PublicBaseURL     string `json:"public_base_url"`
	AllowPublicSignup *bool  `json:"allow_public_signup,omitempty"`
	path              string `json:"-"`
}

func loadAppConfig(dataDir string) *AppConfig {
	cfgPath := filepath.Join(dataDir, "config.json")
	cfg := &AppConfig{
		MonitorIdx:   0,
		AudioEnabled: true,
		Mode:         "host",
		path:         cfgPath,
	}
	if b, err := os.ReadFile(cfgPath); err == nil {
		_ = json.Unmarshal(b, cfg)
	}
	if v := strings.TrimSpace(os.Getenv("MYCONNECT_TURN_URL")); v != "" {
		cfg.TurnURL = v
	}
	if v := strings.TrimSpace(os.Getenv("MYCONNECT_TURN_USER")); v != "" {
		cfg.TurnUsername = v
	}
	if v := strings.TrimSpace(os.Getenv("MYCONNECT_TURN_CRED")); v != "" {
		cfg.TurnCredential = v
	}
	if v := strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_ID")); v != "" {
		cfg.GoogleClientID = v
	}
	if v := strings.TrimSpace(os.Getenv("MYCONNECT_MONITOR_IDX")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			cfg.MonitorIdx = n
		}
	}
	if v := strings.TrimSpace(os.Getenv("MYCONNECT_AUDIO")); v != "" {
		cfg.AudioEnabled = v != "0" && strings.ToLower(v) != "false"
	}
	if v := strings.TrimSpace(os.Getenv("MYCONNECT_MODE")); v != "" {
		cfg.Mode = strings.ToLower(v)
	}
	if v := strings.TrimSpace(os.Getenv("MYCONNECT_PUBLIC_URL")); v != "" {
		cfg.PublicBaseURL = v
	}
	if cfg.Mode != "relay" {
		cfg.Mode = "host"
	}
	return cfg
}

// Save persists non-secret user preferences (such as monitor_idx) to data/config.json.
func (c *AppConfig) Save() error {
	if c == nil || c.path == "" {
		return nil
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(c.path, b, 0o600)
}

func (c *AppConfig) TurnConfigured() bool {
	return c != nil && c.TurnURL != ""
}

func (c *AppConfig) GoogleOAuthConfigured() bool {
	return c != nil && c.GoogleClientID != ""
}

// PublicSignupAllowed defaults to false in single-PC host mode (only owner can log in),
// and true in multi-user relay mode.
func (c *AppConfig) PublicSignupAllowed(ownerExists bool) bool {
	if c != nil && c.AllowPublicSignup != nil {
		return *c.AllowPublicSignup
	}
	if c != nil && c.Mode == "relay" {
		return true
	}
	return !ownerExists
}

func (c *AppConfig) ICEServers() []webrtc.ICEServer {
	servers := []webrtc.ICEServer{
		{URLs: []string{"stun:stun.cloudflare.com:3478"}},
		{URLs: []string{"stun:stun.l.google.com:19302"}},
	}
	if c != nil && c.TurnURL != "" {
		s := webrtc.ICEServer{URLs: []string{c.TurnURL}}
		if c.TurnUsername != "" {
			s.Username = c.TurnUsername
			s.Credential = c.TurnCredential
			s.CredentialType = webrtc.ICECredentialTypePassword
		}
		servers = append(servers, s)
	}
	return servers
}

// ICEServersJSON returns browser-compatible RTCIceServer objects.
func (c *AppConfig) ICEServersJSON() []map[string]any {
	out := []map[string]any{
		{"urls": []string{"stun:stun.cloudflare.com:3478"}},
		{"urls": []string{"stun:stun.l.google.com:19302"}},
	}
	if c != nil && c.TurnURL != "" {
		m := map[string]any{"urls": []string{c.TurnURL}}
		if c.TurnUsername != "" {
			m["username"] = c.TurnUsername
			m["credential"] = c.TurnCredential
		}
		out = append(out, m)
	}
	return out
}
