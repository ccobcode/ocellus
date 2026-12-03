// Package auth 提供 Ocellus 面向用户的无状态会话令牌, 图形验证码与登录限流.
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const SessionCookie = "ocellus_session"

type claimsCtxKey struct{}

// Claims 是 Ocellus 登录用户的无状态令牌载荷.
type Claims struct {
	Username string `json:"username"`
	IssuedAt int64  `json:"iat"`
	ExpireAt int64  `json:"exp"`
}

func WithClaims(ctx context.Context, claims *Claims) context.Context {
	return context.WithValue(ctx, claimsCtxKey{}, claims)
}

func ClaimsFromContext(ctx context.Context) (*Claims, bool) {
	claims, ok := ctx.Value(claimsCtxKey{}).(*Claims)
	return claims, ok
}

type Signer struct {
	secret []byte
	ttl    time.Duration
}

func NewSigner(secret string, ttl time.Duration) *Signer {
	return &Signer{secret: []byte(secret), ttl: ttl}
}

func (s *Signer) Sign(username string) (string, error) {
	now := time.Now().UTC()
	payload, err := json.Marshal(Claims{
		Username: username,
		IssuedAt: now.Unix(),
		ExpireAt: now.Add(s.ttl).Unix(),
	})
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(enc))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return enc + "." + sig, nil
}

func (s *Signer) Verify(token string) (*Claims, error) {
	enc, sigPart, found := strings.Cut(token, ".")
	if !found || enc == "" || sigPart == "" {
		return nil, fmt.Errorf("malformed token")
	}
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(enc))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(sigPart)) {
		return nil, fmt.Errorf("invalid token signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil {
		return nil, fmt.Errorf("malformed token payload")
	}
	var claims Claims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return nil, fmt.Errorf("malformed token claims")
	}
	if time.Now().UTC().Unix() >= claims.ExpireAt {
		return nil, fmt.Errorf("token expired")
	}
	return &claims, nil
}

func BearerFromHeader(h http.Header) string {
	v := strings.TrimSpace(h.Get("Authorization"))
	scheme, rest, found := strings.Cut(v, " ")
	if !found {
		scheme, rest, found = strings.Cut(v, "\t")
	}
	if !found || !strings.EqualFold(scheme, "bearer") {
		return ""
	}
	return strings.TrimSpace(rest)
}

func SessionFromCookie(r *http.Request) string {
	c, err := r.Cookie(SessionCookie)
	if err != nil {
		return ""
	}
	return c.Value
}

func SecureEqual(a, b string) bool {
	ha, hb := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}
