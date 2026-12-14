package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAuthCookieAndLockout(t *testing.T) {
	mgr, pass, generated := NewManager("secret123")
	if generated || pass != "secret123" {
		t.Fatalf("unexpected password init: generated=%v pass=%s", generated, pass)
	}

	for i := 0; i < maxFailures; i++ {
		if err := mgr.CheckPassword("10.0.0.5", "wrong"); err == nil {
			t.Fatal("expected invalid password error")
		}
	}
	if err := mgr.CheckPassword("10.0.0.5", "secret123"); err == nil {
		t.Fatal("expected client IP to be locked out after maxFailures")
	}

	if err := mgr.CheckPassword("10.0.0.6", "secret123"); err != nil {
		t.Fatalf("expected valid password on unlocked IP: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
	mgr.IssueCookie(rec, req)

	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("expected 1 session cookie, got %d", len(cookies))
	}

	verifyReq := httptest.NewRequest(http.MethodGet, "/api/overview", nil)
	verifyReq.AddCookie(cookies[0])
	if !mgr.VerifyRequest(verifyReq) {
		t.Fatal("expected valid session cookie to verify")
	}
}
