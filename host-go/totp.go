package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"time"
)

var b32NoPad = base32.StdEncoding.WithPadding(base32.NoPadding)

func generateTOTPSecret() string {
	b := make([]byte, 20)
	_, _ = rand.Read(b)
	return b32NoPad.EncodeToString(b)
}

func totpCodeAt(secret string, unixTime int64) (string, error) {
	clean := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(secret), " ", ""))
	key, err := b32NoPad.DecodeString(clean)
	if err != nil {
		return "", err
	}
	counter := uint64(unixTime / 30)
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], counter)
	mac := hmac.New(sha1.New, key)
	mac.Write(buf[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0F
	binCode := (uint32(sum[offset]&0x7F) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])
	return fmt.Sprintf("%06d", binCode%1000000), nil
}

// verifyTOTP checks the 6-digit code within +/- 1 time step (30s) for minor phone clock drift.
func verifyTOTP(secret, code string) bool {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(code) != 6 {
		return false
	}
	now := time.Now().Unix()
	for _, delta := range []int64{-30, 0, 30} {
		expected, err := totpCodeAt(secret, now+delta)
		if err == nil && hmac.Equal([]byte(expected), []byte(code)) {
			return true
		}
	}
	return false
}

func otpauthURL(issuer, email, secret string) string {
	label := url.PathEscape(issuer + ":" + email)
	return fmt.Sprintf("otpauth://totp/%s?secret=%s&issuer=%s&algorithm=SHA1&digits=6&period=30",
		label, url.QueryEscape(secret), url.QueryEscape(issuer))
}

func hashSHA256Hex(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func generateRecoveryCodes(n int) (plain []string, hashed []string) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	plain = make([]string, 0, n)
	hashed = make([]string, 0, n)
	for i := 0; i < n; i++ {
		raw := make([]byte, 8)
		_, _ = rand.Read(raw)
		for j := range raw {
			raw[j] = alphabet[int(raw[j])%len(alphabet)]
		}
		code := string(raw[:4]) + "-" + string(raw[4:])
		plain = append(plain, code)
		hashed = append(hashed, hashSHA256Hex(strings.ToUpper(code)))
	}
	return plain, hashed
}
