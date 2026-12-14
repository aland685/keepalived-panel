package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	SessionCookieName = "kp_session"
	maxFailures       = 5
	lockDuration      = 5 * time.Minute
	sessionTTL        = 7 * 24 * time.Hour
)

type failRecord struct {
	count       int
	lockedUntil time.Time
}

// Manager handles panel password authentication, signed cookies, and brute-force protection.
type Manager struct {
	password string
	secret   []byte

	mu       sync.Mutex
	failures map[string]*failRecord
}

// NewManager creates an auth Manager. If password is empty, a random 16-char password is generated.
func NewManager(password string) (*Manager, string, bool) {
	generated := false
	password = strings.TrimSpace(password)
	if password == "" {
		b := make([]byte, 8)
		_, _ = rand.Read(b)
		password = hex.EncodeToString(b)
		generated = true
	}

	secret := make([]byte, 32)
	_, _ = rand.Read(secret)

	return &Manager{
		password: password,
		secret:   secret,
		failures: make(map[string]*failRecord),
	}, password, generated
}

// CheckPassword validates the candidate password with rate limiting per client IP.
func (m *Manager) CheckPassword(clientIP, candidate string) error {
	m.mu.Lock()
	rec, exists := m.failures[clientIP]
	if exists && time.Now().Before(rec.lockedUntil) {
		wait := time.Until(rec.lockedUntil).Round(time.Second)
		m.mu.Unlock()
		return fmt.Errorf("too many failed attempts, retry in %s", wait)
	}
	m.mu.Unlock()

	if subtle.ConstantTimeCompare([]byte(candidate), []byte(m.password)) == 1 {
		m.mu.Lock()
		delete(m.failures, clientIP)
		m.mu.Unlock()
		return nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if rec == nil {
		rec = &failRecord{}
		m.failures[clientIP] = rec
	}
	rec.count++
	if rec.count >= maxFailures {
		rec.lockedUntil = time.Now().Add(lockDuration)
		rec.count = 0
	}
	return errors.New("invalid password")
}

// IssueCookie writes a signed session cookie to the response.
func (m *Manager) IssueCookie(w http.ResponseWriter, r *http.Request) {
	exp := time.Now().Add(sessionTTL).Unix()
	payload := strconv.FormatInt(exp, 10)
	sig := m.sign(payload)
	val := base64.RawURLEncoding.EncodeToString([]byte(payload + "." + sig))

	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    val,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   r.TLS != nil,
		MaxAge:   int(sessionTTL.Seconds()),
	})
}

// ClearCookie expires the session cookie.
func (m *Manager) ClearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
}

// VerifyRequest checks either the signed session cookie or X-Panel-Password header (for peer sync).
func (m *Manager) VerifyRequest(r *http.Request) bool {
	if hdr := r.Header.Get("X-Panel-Password"); hdr != "" {
		return subtle.ConstantTimeCompare([]byte(hdr), []byte(m.password)) == 1
	}

	c, err := r.Cookie(SessionCookieName)
	if err != nil || c.Value == "" {
		return false
	}

	raw, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return false
	}
	parts := strings.SplitN(string(raw), ".", 2)
	if len(parts) != 2 {
		return false
	}
	exp, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}
	expected := m.sign(parts[0])
	return hmac.Equal([]byte(parts[1]), []byte(expected))
}

func (m *Manager) sign(payload string) string {
	mac := hmac.New(sha256.New, m.secret)
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// ClientIP extracts the remote IP without port.
func ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
