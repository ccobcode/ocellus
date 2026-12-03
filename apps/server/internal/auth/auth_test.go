package auth

import (
	"encoding/base64"
	"testing"
	"time"
)

func TestSignerRoundTrip(t *testing.T) {
	s := NewSigner("ocellus-secret", time.Hour)
	tok, err := s.Sign("admin")
	if err != nil {
		t.Fatal(err)
	}
	claims, err := s.Verify(tok)
	if err != nil {
		t.Fatal(err)
	}
	if claims.Username != "admin" {
		t.Fatalf("got username %q, want admin", claims.Username)
	}
	if _, err := s.Verify(tok + "bad"); err == nil {
		t.Fatal("expected tampered token to fail")
	}
}

func TestCaptchaIssueAndSingleUseVerify(t *testing.T) {
	store := NewCaptchaStore()
	id, png, err := store.Issue()
	if err != nil {
		t.Fatal(err)
	}
	if id == "" || len(png) < 32 {
		t.Fatalf("unexpected captcha output: id=%q png=%d", id, len(png))
	}
	raw, err := base64.RawURLEncoding.DecodeString(id)
	if err != nil {
		t.Fatal(err)
	}
	want, err := store.aead.Open(nil, raw[captchaExpLen:captchaExpLen+captchaNonceLen], raw[captchaExpLen+captchaNonceLen:], raw[:captchaExpLen])
	if err != nil {
		t.Fatal(err)
	}
	answer := string(want)
	if !store.Verify(id, answer) {
		t.Fatal("expected valid captcha answer to succeed")
	}
	if store.Verify(id, answer) {
		t.Fatal("expected captcha to be single-use")
	}
}

func TestLimiterLockoutAndReset(t *testing.T) {
	l := NewLimiter(2, time.Minute)
	if l.Take("1.2.3.4") != 0 || l.Take("1.2.3.4") != 0 {
		t.Fatal("first two attempts should pass")
	}
	if wait := l.Take("1.2.3.4"); wait <= 0 {
		t.Fatal("third attempt should trigger lockout")
	}
	l.Reset("1.2.3.4")
	if l.Blocked("1.2.3.4") != 0 {
		t.Fatal("reset should clear lockout")
	}
}
