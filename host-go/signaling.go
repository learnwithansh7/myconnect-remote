package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// RegisteredHost represents a PC registered under a user account (Phase 4 multi-PC registry).
type RegisteredHost struct {
	DeviceID   string `json:"device_id"`
	Email      string `json:"email"`
	DeviceName string `json:"device_name"`
	OS         string `json:"os"`
	ScreenW    int    `json:"screen_width"`
	ScreenH    int    `json:"screen_height"`
	Capture    string `json:"capture"`
	Encoder    string `json:"encoder"`
	LastSeen   int64  `json:"last_seen"`
	PublicURL  string `json:"public_url,omitempty"`
}

// PendingSignal stores an SDP offer or answer awaiting pickup by the peer.
type PendingSignal struct {
	ID        string `json:"id"`
	FromID    string `json:"from_id"`
	ToID      string `json:"to_id"`
	Email     string `json:"email"`
	Kind      string `json:"kind"` // "offer" or "answer"
	SDP       string `json:"sdp"`
	SDPType   string `json:"type"`
	Profile   string `json:"profile,omitempty"`
	CreatedAt int64  `json:"created_at"`
}

// SignalingHub powers Phase 4 multi-PC discovery & WebRTC SDP brokering under one account.
type SignalingHub struct {
	mu      sync.Mutex
	file    string
	hosts   map[string]*RegisteredHost  // key: email + "::" + device_id
	signals map[string][]*PendingSignal // key: to_id
}

func NewSignalingHub(dataDir string) *SignalingHub {
	h := &SignalingHub{
		file:    filepath.Join(dataDir, "devices.json"),
		hosts:   make(map[string]*RegisteredHost),
		signals: make(map[string][]*PendingSignal),
	}
	if b, err := os.ReadFile(h.file); err == nil {
		_ = json.Unmarshal(b, &h.hosts)
	}
	return h
}

func (h *SignalingHub) saveLocked() {
	b, err := json.MarshalIndent(h.hosts, "", "  ")
	if err == nil {
		_ = os.WriteFile(h.file, b, 0600)
	}
}

func (h *SignalingHub) Heartbeat(host RegisteredHost) {
	host.Email = strings.ToLower(strings.TrimSpace(host.Email))
	host.LastSeen = time.Now().Unix()
	h.mu.Lock()
	h.hosts[host.Email+"::"+host.DeviceID] = &host
	h.saveLocked()
	h.mu.Unlock()
}

func (h *SignalingHub) DevicesFor(email string) []RegisteredHost {
	email = strings.ToLower(strings.TrimSpace(email))
	cutoff := time.Now().Unix() - 60
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]RegisteredHost, 0)
	for _, d := range h.hosts {
		if d.Email == email && d.LastSeen >= cutoff {
			out = append(out, *d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastSeen > out[j].LastSeen })
	return out
}

func (h *SignalingHub) PushSignal(sig PendingSignal) {
	sig.Email = strings.ToLower(strings.TrimSpace(sig.Email))
	sig.CreatedAt = time.Now().Unix()
	h.mu.Lock()
	defer h.mu.Unlock()
	// Prune signals older than 60s
	cutoff := time.Now().Unix() - 60
	list := h.signals[sig.ToID]
	kept := make([]*PendingSignal, 0, len(list)+1)
	for _, s := range list {
		if s.CreatedAt >= cutoff {
			kept = append(kept, s)
		}
	}
	kept = append(kept, &sig)
	h.signals[sig.ToID] = kept
}

func (h *SignalingHub) PopSignals(toID, email string) []PendingSignal {
	email = strings.ToLower(strings.TrimSpace(email))
	cutoff := time.Now().Unix() - 60
	h.mu.Lock()
	defer h.mu.Unlock()
	list := h.signals[toID]
	out := make([]PendingSignal, 0)
	rem := make([]*PendingSignal, 0)
	for _, s := range list {
		if s.CreatedAt < cutoff {
			continue
		}
		if s.Email == email {
			out = append(out, *s)
		} else {
			rem = append(rem, s)
		}
	}
	if len(rem) == 0 {
		delete(h.signals, toID)
	} else {
		h.signals[toID] = rem
	}
	return out
}

// verifyGoogleIDToken verifies a Google Sign-In ID token strictly against Google's tokeninfo endpoint.
func verifyGoogleIDToken(idToken, expectedClientID string) (email, displayName string, err error) {
	if expectedClientID == "" {
		return "", "", fmt.Errorf("Google OAuth is not configured on this host (add google_client_id to data/config.json)")
	}
	idToken = strings.TrimSpace(idToken)
	if idToken == "" {
		return "", "", fmt.Errorf("Missing Google ID token")
	}
	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Get("https://oauth2.googleapis.com/tokeninfo?id_token=" + url.QueryEscape(idToken))
	if err != nil {
		return "", "", fmt.Errorf("Failed to reach Google token verification")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", "", fmt.Errorf("Invalid Google ID token")
	}
	var info struct {
		Aud           string `json:"aud"`
		Email         string `json:"email"`
		EmailVerified string `json:"email_verified"`
		Name          string `json:"name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return "", "", fmt.Errorf("Malformed Google verification response")
	}
	if info.Aud != expectedClientID {
		return "", "", fmt.Errorf("Google token audience mismatch")
	}
	if info.Email == "" || info.EmailVerified != "true" {
		return "", "", fmt.Errorf("Google email is not verified")
	}
	return strings.ToLower(strings.TrimSpace(info.Email)), strings.TrimSpace(info.Name), nil
}
