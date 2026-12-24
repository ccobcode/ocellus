package router

import (
	"encoding/base64"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/internal/auth"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

const (
	loginMaxAttempts   = 5
	loginWindow        = 15 * time.Minute
	captchaMaxIssues   = 30
	captchaIssueWindow = 5 * time.Minute
)

type authController struct {
	username string
	password string
	signer   *auth.Signer
	captcha  *auth.CaptchaStore
	attempts *auth.Limiter
	captchas *auth.Limiter
}

func newAuthController(username, password, secret string) *authController {
	return &authController{
		username: username,
		password: password,
		signer:   auth.NewSigner(secret, 7*24*time.Hour),
		captcha:  auth.NewCaptchaStore(),
		attempts: auth.NewLimiter(loginMaxAttempts, loginWindow),
		captchas: auth.NewLimiter(captchaMaxIssues, captchaIssueWindow),
	}
}

func clientHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func (a *authController) mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/auth/captcha", func(w http.ResponseWriter, r *http.Request) {
		if wait := a.captchas.Take(clientHost(r)); wait > 0 {
			httpx.Fail(w, http.StatusTooManyRequests, "auth.rateLimited", "too many captcha requests", nil)
			return
		}
		id, png, err := a.captcha.Issue()
		if err != nil {
			httpx.Fail(w, http.StatusInternalServerError, "auth.captchaFailed", "failed to generate captcha", nil)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		httpx.OK(w, map[string]string{
			"id":    id,
			"image": "data:image/png;base64," + base64.StdEncoding.EncodeToString(png),
		})
	})

	mux.HandleFunc("POST /api/v1/auth/login", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Username  string `json:"username"`
			Password  string `json:"password"`
			CaptchaID string `json:"captcha_id"`
			Captcha   string `json:"captcha"`
		}
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		ip := clientHost(r)
		if wait := a.attempts.Blocked(ip); wait > 0 {
			httpx.Fail(w, http.StatusTooManyRequests, "auth.rateLimited", "too many failed sign-ins", nil)
			return
		}
		if !a.captcha.Verify(in.CaptchaID, in.Captcha) {
			httpx.Fail(w, http.StatusBadRequest, "auth.badCaptcha", "captcha is wrong or expired", nil)
			return
		}
		if wait := a.attempts.Take(ip); wait > 0 {
			httpx.Fail(w, http.StatusTooManyRequests, "auth.rateLimited", "too many failed sign-ins", nil)
			return
		}
		if a.password == "" {
			httpx.Fail(w, http.StatusServiceUnavailable, "auth.unconfigured", "ADMIN_PASSWORD is not configured", nil)
			return
		}
		userOK := auth.SecureEqual(strings.TrimSpace(in.Username), a.username)
		passOK := auth.SecureEqual(in.Password, a.password)
		if !userOK || !passOK {
			slog.Warn("console login failed", "ip", ip)
			httpx.Fail(w, http.StatusUnauthorized, "auth.badCredentials", "incorrect username or password", nil)
			return
		}
		a.attempts.Reset(ip)
		tok, err := a.signer.Sign(a.username)
		if err != nil {
			httpx.Fail(w, http.StatusInternalServerError, "auth.signFailed", "failed to issue session", nil)
			return
		}
		http.SetCookie(w, sessionCookie(r, tok, int((7*24*time.Hour).Seconds())))
		httpx.OK(w, map[string]any{
			"user": map[string]string{"username": a.username},
		})
	})

	mux.HandleFunc("POST /api/v1/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, sessionCookie(r, "", -1))
		httpx.OK(w, map[string]string{"status": "logged out"})
	})

	mux.HandleFunc("GET /api/v1/auth/me", func(w http.ResponseWriter, r *http.Request) {
		claims, ok := auth.ClaimsFromContext(r.Context())
		if !ok || claims == nil {
			httpx.Fail(w, http.StatusUnauthorized, "auth.unauthenticated", "not signed in", nil)
			return
		}
		httpx.OK(w, map[string]string{"username": claims.Username})
	})
}

func sessionCookie(r *http.Request, token string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     auth.SessionCookie,
		Value:    token,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
		SameSite: http.SameSiteLaxMode,
	}
}

var crossOrigin = http.NewCrossOriginProtection()

func isCrossSite(r *http.Request) bool {
	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		r = r.Clone(r.Context())
		r.Method = http.MethodPost
	}
	return crossOrigin.Check(r) != nil
}

var authExempt = map[string]bool{
	"/api/v1/health":       true,
	"/api/v1/auth/captcha": true,
	"/api/v1/auth/login":   true,
	"/api/v1/auth/logout":  true,
}

func (a *authController) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if !strings.HasPrefix(path, "/api/v1/") {
			next.ServeHTTP(w, r)
			return
		}
		bearer := auth.BearerFromHeader(r.Header)
		if bearer == "" && isCrossSite(r) {
			httpx.Fail(w, http.StatusForbidden, "auth.crossSite", "cross-site request refused", nil)
			return
		}
		if authExempt[path] || nodeAPI(path) || path == mcpPath {
			next.ServeHTTP(w, r)
			return
		}
		token := bearer
		if token == "" {
			token = auth.SessionFromCookie(r)
		}
		claims, err := a.signer.Verify(token)
		if err != nil {
			httpx.Fail(w, http.StatusUnauthorized, "auth.unauthenticated", "authentication required", nil)
			return
		}
		next.ServeHTTP(w, r.WithContext(auth.WithClaims(r.Context(), claims)))
	})
}
