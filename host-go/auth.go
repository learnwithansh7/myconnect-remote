package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	sessionCookieName = "mc_session"
	bcryptCostStrong  = 12
)

var (
	errNeeds2FA      = errors.New("2FA_REQUIRED")
	dummyBcryptHash  []byte
)

func init() {
	h, _ := bcrypt.GenerateFromPassword([]byte("dummy-timing-guard-password"), bcryptCostStrong)
	dummyBcryptHash = h
}

type Account struct {
	Email           string   `json:"email"`
	DisplayName     string   `json:"display_name"`
	PasswordHash    string   `json:"password_hash"`
	CreatedAt       int64    `json:"created_at"`
	TOTPEnabled     bool     `json:"totp_enabled,omitempty"`
	TOTPSecret      string   `json:"totp_secret,omitempty"`
	TOTPPending     string   `json:"totp_pending,omitempty"`
	RecoveryHashes  []string `json:"recovery_hashes,omitempty"`
}

// Session stores ONLY the SHA-256 hash of the bearer token on disk (never plaintext!).
type Session struct {
	TokenHash string `json:"token_hash"`
	Token     string `json:"token,omitempty"` // transient for returning cookie value or migrating legacy files
	Email     string `json:"email"`
	Role      string `json:"role"` // "pc" or "mobile"
	Device    string `json:"device"`
	IP        string `json:"ip"`
	CreatedAt int64  `json:"created_at"`
	LastSeen  int64  `json:"last_seen"`
	ExpiresAt int64  `json:"expires_at"`
}

type lockoutEntry struct {
	Fails       int   `json:"fails"`
	LockedUntil int64 `json:"locked_until"`
	LastFailAt  int64 `json:"last_fail_at"`
}

type AuthStore struct {
	mu           sync.Mutex
	accountsFile string
	sessionsFile string
	lockoutsFile string
	accounts     map[string]*Account      // email -> Account
	sessions     map[string]*Session      // sha256(token) -> Session
	lockouts     map[string]*lockoutEntry // key ("ip:..." or "em:...") -> lockoutEntry
	hostEmail    string
	hostOnline   bool
}

func NewAuthStore(dataDir string) *AuthStore {
	_ = os.MkdirAll(dataDir, 0o755)
	s := &AuthStore{
		accountsFile: filepath.Join(dataDir, "accounts.json"),
		sessionsFile: filepath.Join(dataDir, "sessions.json"),
		lockoutsFile: filepath.Join(dataDir, "lockouts.json"),
		accounts:     make(map[string]*Account),
		sessions:     make(map[string]*Session),
		lockouts:     make(map[string]*lockoutEntry),
	}
	s.load()
	return s
}

func (s *AuthStore) load() {
	if b, err := os.ReadFile(s.accountsFile); err == nil {
		_ = json.Unmarshal(b, &s.accounts)
	}
	if b, err := os.ReadFile(s.lockoutsFile); err == nil {
		_ = json.Unmarshal(b, &s.lockouts)
	}
	migrated := false
	if b, err := os.ReadFile(s.sessionsFile); err == nil {
		raw := make(map[string]*Session)
		if err := json.Unmarshal(b, &raw); err == nil {
			now := time.Now().Unix()
			for k, sess := range raw {
				if sess == nil || sess.ExpiresAt < now {
					migrated = true
					continue
				}
				// Transparently migrate legacy plaintext token files to SHA-256 hashes!
				h := sess.TokenHash
				if h == "" {
					tok := sess.Token
					if tok == "" {
						tok = k
					}
					h = hashSHA256Hex(tok)
					sess.TokenHash = h
					sess.Token = ""
					migrated = true
				} else if sess.Token != "" {
					sess.Token = ""
					migrated = true
				}
				s.sessions[h] = sess
			}
		}
	}
	if migrated {
		s.saveSessionsLocked()
	}
	if b, err := os.ReadFile(filepath.Join(filepath.Dir(s.accountsFile), "host_owner.txt")); err == nil {
		email := strings.TrimSpace(string(b))
		if email != "" {
			s.hostEmail = normalizeEmail(email)
			s.hostOnline = true
		}
	}
}

func (s *AuthStore) saveAccountsLocked() {
	if b, err := json.MarshalIndent(s.accounts, "", "  "); err == nil {
		_ = os.WriteFile(s.accountsFile, b, 0o600)
	}
}

func (s *AuthStore) saveSessionsLocked() {
	// Guarantee plaintext Token is never serialized to disk.
	clean := make(map[string]*Session, len(s.sessions))
	for h, sess := range s.sessions {
		cp := *sess
		cp.Token = ""
		cp.TokenHash = h
		clean[h] = &cp
	}
	if b, err := json.MarshalIndent(clean, "", "  "); err == nil {
		_ = os.WriteFile(s.sessionsFile, b, 0o600)
	}
}

func (s *AuthStore) saveLockoutsLocked() {
	if b, err := json.MarshalIndent(s.lockouts, "", "  "); err == nil {
		_ = os.WriteFile(s.lockoutsFile, b, 0o600)
	}
}

func (s *AuthStore) saveHostOwnerLocked() {
	_ = os.WriteFile(filepath.Join(filepath.Dir(s.accountsFile), "host_owner.txt"), []byte(s.hostEmail), 0o600)
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func validateStrongPassword(pw string) error {
	if len(pw) < 10 {
		return errors.New("password must be at least 10 characters")
	}
	hasLetter, hasNumOrSym := false, false
	for _, r := range pw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			hasLetter = true
		} else {
			hasNumOrSym = true
		}
	}
	if !hasLetter || !hasNumOrSym {
		return errors.New("password must include letters and at least one number or symbol")
	}
	return nil
}

func (s *AuthStore) checkLockoutLocked(ip, email string) error {
	now := time.Now().Unix()
	for _, key := range []string{"ip:" + ip, "em:" + email} {
		if key == "em:" || key == "ip:" {
			continue
		}
		if e, ok := s.lockouts[key]; ok && e.LockedUntil > now {
			wait := e.LockedUntil - now
			return fmt.Errorf("too many failed attempts — wait %d seconds", wait)
		}
	}
	return nil
}

func (s *AuthStore) recordFailureLocked(ip, email string) {
	now := time.Now().Unix()
	for _, key := range []string{"ip:" + ip, "em:" + email} {
		if key == "em:" || key == "ip:" {
			continue
		}
		e, ok := s.lockouts[key]
		if !ok || now-e.LastFailAt > 1800 {
			e = &lockoutEntry{}
			s.lockouts[key] = e
		}
		e.Fails++
		e.LastFailAt = now
		// Exponential backoff after 5 fails: 30s -> 2m -> 15m
		switch {
		case e.Fails >= 12:
			e.LockedUntil = now + 15*60
		case e.Fails >= 8:
			e.LockedUntil = now + 2*60
		case e.Fails >= 5:
			e.LockedUntil = now + 30
		}
	}
	s.saveLockoutsLocked()
}

func (s *AuthStore) clearFailureLocked(ip, email string) {
	delete(s.lockouts, "ip:"+ip)
	delete(s.lockouts, "em:"+email)
	s.saveLockoutsLocked()
}

func randToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (s *AuthStore) Register(email, password, displayName, role, device, ip string) (*Session, *Account, error) {
	email = normalizeEmail(email)
	if !strings.Contains(email, "@") || len(email) < 5 {
		return nil, nil, errors.New("please enter a valid email address")
	}
	if err := validateStrongPassword(password); err != nil {
		return nil, nil, err
	}
	if displayName == "" {
		displayName = strings.Split(email, "@")[0]
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkLockoutLocked(ip, email); err != nil {
		return nil, nil, err
	}
	if _, exists := s.accounts[email]; exists {
		return nil, nil, errors.New("account already exists — please sign in")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCostStrong)
	if err != nil {
		return nil, nil, err
	}
	acc := &Account{
		Email:        email,
		DisplayName:  displayName,
		PasswordHash: string(hash),
		CreatedAt:    time.Now().Unix(),
	}
	s.accounts[email] = acc
	s.saveAccountsLocked()

	sess := s.createSessionLocked(email, role, device, ip)
	if role == "pc" {
		s.hostEmail = email
		s.hostOnline = true
		s.saveHostOwnerLocked()
	}
	return sess, acc, nil
}

func (s *AuthStore) verify2FAOrRecoveryLocked(acc *Account, code string) bool {
	if !acc.TOTPEnabled {
		return true
	}
	if verifyTOTP(acc.TOTPSecret, code) {
		return true
	}
	norm := strings.ToUpper(strings.TrimSpace(code))
	if norm == "" {
		return false
	}
	h := hashSHA256Hex(norm)
	for i, rh := range acc.RecoveryHashes {
		if rh == h {
			// Consume one-time recovery code immediately!
			acc.RecoveryHashes = append(acc.RecoveryHashes[:i], acc.RecoveryHashes[i+1:]...)
			s.saveAccountsLocked()
			return true
		}
	}
	return false
}

func (s *AuthStore) LoginWith2FA(email, password, totpCode, role, device, ip string) (*Session, *Account, error) {
	email = normalizeEmail(email)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkLockoutLocked(ip, email); err != nil {
		return nil, nil, err
	}
	acc, ok := s.accounts[email]
	if !ok {
		// Constant-time dummy bcrypt check prevents email enumeration timing leaks.
		_ = bcrypt.CompareHashAndPassword(dummyBcryptHash, []byte(password))
		s.recordFailureLocked(ip, email)
		return nil, nil, errors.New("invalid email or password")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(acc.PasswordHash), []byte(password)); err != nil {
		s.recordFailureLocked(ip, email)
		return nil, nil, errors.New("invalid email or password")
	}
	if acc.TOTPEnabled {
		if strings.TrimSpace(totpCode) == "" {
			return nil, nil, errNeeds2FA
		}
		if !s.verify2FAOrRecoveryLocked(acc, totpCode) {
			s.recordFailureLocked(ip, email)
			return nil, nil, errors.New("invalid 2FA or recovery code")
		}
	}
	// Transparently upgrade older lower-cost bcrypt hashes on login!
	if cost, err := bcrypt.Cost([]byte(acc.PasswordHash)); err == nil && cost < bcryptCostStrong {
		if up, uErr := bcrypt.GenerateFromPassword([]byte(password), bcryptCostStrong); uErr == nil {
			acc.PasswordHash = string(up)
			s.saveAccountsLocked()
		}
	}
	s.clearFailureLocked(ip, email)
	sess := s.createSessionLocked(email, role, device, ip)
	if role == "pc" {
		s.hostEmail = email
		s.hostOnline = true
		s.saveHostOwnerLocked()
	}
	return sess, acc, nil
}

// LoginOrCreateGoogle signs in (or auto-provisions) a verified Google account under the same email.
func (s *AuthStore) LoginOrCreateGoogle(email, displayName, role, device, ip string) (*Session, *Account, error) {
	email = normalizeEmail(email)
	if email == "" {
		return nil, nil, errors.New("missing email from Google")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	acc, ok := s.accounts[email]
	if !ok {
		if displayName == "" {
			displayName = strings.Split(email, "@")[0]
		}
		randPass := randToken(24)
		hash, err := bcrypt.GenerateFromPassword([]byte(randPass), bcryptCostStrong)
		if err != nil {
			return nil, nil, err
		}
		acc = &Account{
			Email:        email,
			DisplayName:  displayName,
			PasswordHash: string(hash),
			CreatedAt:    time.Now().Unix(),
		}
		s.accounts[email] = acc
		s.saveAccountsLocked()
	}
	sess := s.createSessionLocked(email, role, device, ip)
	if role == "pc" {
		s.hostEmail = email
		s.hostOnline = true
		s.saveHostOwnerLocked()
	}
	return sess, acc, nil
}

func (s *AuthStore) createSessionLocked(email, role, device, ip string) *Session {
	if role != "pc" {
		role = "mobile"
	}
	now := time.Now().Unix()
	rawToken := randToken(32)
	h := hashSHA256Hex(rawToken)
	sess := &Session{
		TokenHash: h,
		Token:     rawToken, // ONLY returned in memory to set HttpOnly cookie; stripped on disk!
		Email:     email,
		Role:      role,
		Device:    device,
		IP:        ip,
		CreatedAt: now,
		LastSeen:  now,
		ExpiresAt: now + 7*24*3600,
	}
	s.sessions[h] = sess
	s.saveSessionsLocked()
	return sess
}

func (s *AuthStore) StartTOTPSetup(email string) (secret, uri string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	acc, ok := s.accounts[normalizeEmail(email)]
	if !ok {
		return "", "", errors.New("account not found")
	}
	secret = generateTOTPSecret()
	acc.TOTPPending = secret
	s.saveAccountsLocked()
	return secret, otpauthURL("MyConnect", acc.Email, secret), nil
}

func (s *AuthStore) EnableTOTP(email, code string) (recoveryCodes []string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	acc, ok := s.accounts[normalizeEmail(email)]
	if !ok || acc.TOTPPending == "" {
		return nil, errors.New("start 2FA setup first")
	}
	if !verifyTOTP(acc.TOTPPending, code) {
		return nil, errors.New("invalid 6-digit authenticator code")
	}
	plain, hashed := generateRecoveryCodes(8)
	acc.TOTPSecret = acc.TOTPPending
	acc.TOTPPending = ""
	acc.TOTPEnabled = true
	acc.RecoveryHashes = hashed
	s.saveAccountsLocked()
	return plain, nil
}

func (s *AuthStore) DisableTOTP(email, password, code string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	acc, ok := s.accounts[normalizeEmail(email)]
	if !ok {
		return errors.New("account not found")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(acc.PasswordHash), []byte(password)); err != nil {
		return errors.New("incorrect password")
	}
	if acc.TOTPEnabled && !s.verify2FAOrRecoveryLocked(acc, code) {
		return errors.New("invalid 2FA or recovery code")
	}
	acc.TOTPEnabled = false
	acc.TOTPSecret = ""
	acc.TOTPPending = ""
	acc.RecoveryHashes = nil
	s.saveAccountsLocked()
	return nil
}

func (s *AuthStore) ChangePassword(email, currentPW, newPW, keepTokenHash string) (int, error) {
	if err := validateStrongPassword(newPW); err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := normalizeEmail(email)
	acc, ok := s.accounts[e]
	if !ok {
		return 0, errors.New("account not found")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(acc.PasswordHash), []byte(currentPW)); err != nil {
		return 0, errors.New("current password is incorrect")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPW), bcryptCostStrong)
	if err != nil {
		return 0, err
	}
	acc.PasswordHash = string(hash)
	s.saveAccountsLocked()
	// Revoke all other sessions for safety!
	revoked := 0
	for h, sess := range s.sessions {
		if sess.Email == e && h != keepTokenHash {
			delete(s.sessions, h)
			revoked++
		}
	}
	s.saveSessionsLocked()
	return revoked, nil
}

func (s *AuthStore) LogoutAllOther(email, keepTokenHash string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := normalizeEmail(email)
	revoked := 0
	for h, sess := range s.sessions {
		if sess.Email == e && h != keepTokenHash {
			delete(s.sessions, h)
			revoked++
		}
	}
	s.saveSessionsLocked()
	return revoked
}

func (s *AuthStore) SetHostOnline(email string, online bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if normalizeEmail(email) != s.hostEmail {
		return false
	}
	s.hostOnline = online
	return true
}

func (s *AuthStore) HostStatusFor(email string) (owned bool, online bool, ownerEmail string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := normalizeEmail(email)
	return s.hostEmail != "" && e == s.hostEmail, s.hostOnline, s.hostEmail
}

func (s *AuthStore) GetAccount(email string) *Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.accounts[normalizeEmail(email)]
}

func (s *AuthStore) DevicesForAccount(email string) []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := normalizeEmail(email)
	now := time.Now().Unix()
	out := make([]map[string]any, 0)
	for h, sess := range s.sessions {
		if sess.Email != e || sess.ExpiresAt < now {
			continue
		}
		out = append(out, map[string]any{
			"id":        h[:minInt(12, len(h))],
			"role":      sess.Role,
			"device":    sess.Device,
			"ip":        sess.IP,
			"last_seen": sess.LastSeen,
			"online":    (now - sess.LastSeen) < 120,
		})
	}
	return out
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func (s *AuthStore) RevokeDeviceByPrefix(email, idPrefix string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := normalizeEmail(email)
	if len(idPrefix) < 6 {
		return false
	}
	for h, sess := range s.sessions {
		if sess.Email == e && strings.HasPrefix(h, idPrefix) {
			delete(s.sessions, h)
			s.saveSessionsLocked()
			return true
		}
	}
	return false
}

func (s *AuthStore) SessionFromRequest(r *http.Request) *Session {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return nil
	}
	h := hashSHA256Hex(c.Value)
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[h]
	if !ok {
		return nil
	}
	now := time.Now().Unix()
	if sess.ExpiresAt < now {
		delete(s.sessions, h)
		s.saveSessionsLocked()
		return nil
	}
	sess.LastSeen = now
	return sess
}

func (s *AuthStore) Logout(r *http.Request) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return
	}
	h := hashSHA256Hex(c.Value)
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, h)
	s.saveSessionsLocked()
}

func (s *AuthStore) AccountCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.accounts)
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	secure := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
		MaxAge:   7 * 24 * 3600,
	})
}

func clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}
