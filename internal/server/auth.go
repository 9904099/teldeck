package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	plainSessionCookieName  = "tmd_session"
	secureSessionCookieName = "__Host-tmd_session"
	maxAuthSessions         = 256
	maxLoginClients         = 1024
)

type AuthOptions struct {
	Username      string
	PasswordHash  []byte
	AllowedOrigin string
	SecureCookie  bool
	SessionTTL    time.Duration
}

type Authenticator struct {
	username          string
	passwordHash      []byte
	allowedOrigin     string
	secureCookie      bool
	sessionTTL        time.Duration
	comparePassword   func([]byte, []byte) error
	verificationSlots chan struct{}

	mu       sync.Mutex
	sessions map[string]authSession
	attempts map[string]loginAttempts
}

type authSession struct {
	CSRFToken string
	ExpiresAt time.Time
}

type loginAttempts struct {
	Count       int
	WindowStart time.Time
}

type authSessionKey struct{}

func NewAuthenticator(options AuthOptions) (*Authenticator, error) {
	options.Username = strings.TrimSpace(options.Username)
	if options.Username == "" || len(options.Username) > 64 {
		return nil, fmt.Errorf("authentication username must be between 1 and 64 characters")
	}
	cost, err := bcrypt.Cost(options.PasswordHash)
	if err != nil {
		return nil, fmt.Errorf("invalid bcrypt password hash")
	}
	if cost < bcrypt.DefaultCost {
		return nil, fmt.Errorf("bcrypt password hash cost must be at least %d", bcrypt.DefaultCost)
	}
	if !validAllowedOrigin(options.AllowedOrigin) {
		return nil, fmt.Errorf("allowed origin must be an exact http or https origin without path, query, or fragment")
	}
	if options.SessionTTL <= 0 {
		options.SessionTTL = 12 * time.Hour
	}
	return &Authenticator{
		username:          options.Username,
		passwordHash:      append([]byte(nil), options.PasswordHash...),
		allowedOrigin:     options.AllowedOrigin,
		secureCookie:      options.SecureCookie,
		sessionTTL:        options.SessionTTL,
		comparePassword:   bcrypt.CompareHashAndPassword,
		verificationSlots: make(chan struct{}, 2),
		sessions:          make(map[string]authSession),
		attempts:          make(map[string]loginAttempts),
	}, nil
}

func (a *Authenticator) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/auth/login", a.login)
	mux.HandleFunc("GET /api/auth/session", a.session)
	mux.HandleFunc("POST /api/auth/logout", a.logout)
}

func (a *Authenticator) Protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if authPublicPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		token, session, ok := a.requestSession(r)
		if !ok {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeError(w, http.StatusUnauthorized, fmt.Errorf("authentication required"))
			} else {
				http.Redirect(w, r, "/login.html", http.StatusSeeOther)
			}
			return
		}
		if isMutation(r.Method) && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(session.CSRFToken)) != 1 {
			writeError(w, http.StatusForbidden, fmt.Errorf("CSRF token is invalid"))
			return
		}
		ctx := context.WithValue(r.Context(), authSessionKey{}, token)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (a *Authenticator) login(w http.ResponseWriter, r *http.Request) {
	if origins := r.Header.Values("Origin"); len(origins) != 1 || origins[0] != a.allowedOrigin {
		writeError(w, http.StatusForbidden, fmt.Errorf("login origin is not allowed"))
		return
	}
	client := clientIP(r)
	if !a.reserveLoginAttempt(client, time.Now()) {
		w.Header().Set("Retry-After", "300")
		writeError(w, http.StatusTooManyRequests, fmt.Errorf("too many login attempts; retry later"))
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decodeJSONLimit(w, r, &body, 1024) {
		return
	}
	select {
	case a.verificationSlots <- struct{}{}:
		defer func() { <-a.verificationSlots }()
	default:
		w.Header().Set("Retry-After", "1")
		writeError(w, http.StatusTooManyRequests, fmt.Errorf("login verification is busy; retry later"))
		return
	}
	passwordOK := a.comparePassword(a.passwordHash, []byte(body.Password)) == nil
	usernameOK := subtle.ConstantTimeCompare([]byte(body.Username), []byte(a.username)) == 1
	body.Password = ""
	if !passwordOK || !usernameOK {
		writeError(w, http.StatusUnauthorized, fmt.Errorf("invalid username or password"))
		return
	}
	a.clearLoginFailures(client)
	token, err := randomToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	csrfToken, err := randomToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	expires := time.Now().Add(a.sessionTTL)
	a.mu.Lock()
	a.removeExpiredSessionsLocked(time.Now())
	if len(a.sessions) >= maxAuthSessions {
		a.mu.Unlock()
		writeError(w, http.StatusServiceUnavailable, fmt.Errorf("authentication session capacity reached"))
		return
	}
	a.sessions[token] = authSession{CSRFToken: csrfToken, ExpiresAt: expires}
	a.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: a.cookieName(), Value: token, Path: "/", Expires: expires, MaxAge: int(a.sessionTTL.Seconds()), HttpOnly: true, Secure: a.secureCookie, SameSite: http.SameSiteStrictMode})
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

func (a *Authenticator) session(w http.ResponseWriter, r *http.Request) {
	_, session, ok := a.requestSession(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, fmt.Errorf("authentication required"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"auth_enabled": true, "authenticated": true, "username": a.username, "csrf_token": session.CSRFToken, "expires_at": session.ExpiresAt})
}

func (a *Authenticator) logout(w http.ResponseWriter, r *http.Request) {
	token, _ := r.Context().Value(authSessionKey{}).(string)
	if token != "" {
		a.mu.Lock()
		delete(a.sessions, token)
		a.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: a.cookieName(), Value: "", Path: "/", MaxAge: -1, Expires: time.Unix(1, 0), HttpOnly: true, Secure: a.secureCookie, SameSite: http.SameSiteStrictMode})
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

func (a *Authenticator) requestSession(r *http.Request) (string, authSession, bool) {
	cookie, err := r.Cookie(a.cookieName())
	if err != nil || cookie.Value == "" {
		return "", authSession{}, false
	}
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	session, ok := a.sessions[cookie.Value]
	if !ok || !session.ExpiresAt.After(now) {
		delete(a.sessions, cookie.Value)
		return "", authSession{}, false
	}
	return cookie.Value, session, true
}

func (a *Authenticator) reserveLoginAttempt(client string, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.removeExpiredAttemptsLocked(now)
	if _, exists := a.attempts[client]; !exists && len(a.attempts) >= maxLoginClients {
		return false
	}
	attempt := a.attempts[client]
	if attempt.WindowStart.IsZero() || now.Sub(attempt.WindowStart) >= 5*time.Minute {
		attempt = loginAttempts{WindowStart: now}
	}
	if attempt.Count >= 5 {
		return false
	}
	attempt.Count++
	a.attempts[client] = attempt
	return true
}

func (a *Authenticator) removeExpiredAttemptsLocked(now time.Time) {
	for client, attempt := range a.attempts {
		if now.Sub(attempt.WindowStart) >= 5*time.Minute {
			delete(a.attempts, client)
		}
	}
}

func (a *Authenticator) cookieName() string {
	if a.secureCookie {
		return secureSessionCookieName
	}
	return plainSessionCookieName
}

func validAllowedOrigin(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != "" && parsed.User == nil && parsed.Path == "" && parsed.RawQuery == "" && parsed.Fragment == "" && parsed.String() == raw
}

func (a *Authenticator) clearLoginFailures(client string) {
	a.mu.Lock()
	delete(a.attempts, client)
	a.mu.Unlock()
}

func (a *Authenticator) removeExpiredSessionsLocked(now time.Time) {
	for token, session := range a.sessions {
		if !session.ExpiresAt.After(now) {
			delete(a.sessions, token)
		}
	}
}

func authPublicPath(path string) bool {
	if path == "/api/device-pairings/claim" || strings.HasPrefix(path, "/api/remote/") {
		return true
	}
	switch path {
	case "/api/health", "/api/auth/login", "/login.html", "/login.css", "/login.js":
		return true
	default:
		return false
	}
}

func isMutation(method string) bool {
	return method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions
}

func randomToken() (string, error) {
	value := make([]byte, 32)
	if _, err := rand.Read(value); err != nil {
		return "", fmt.Errorf("generate authentication token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(value), nil
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		peer := net.ParseIP(host)
		if peer != nil && peer.IsLoopback() {
			forwarded := net.ParseIP(strings.TrimSpace(r.Header.Get("X-Real-IP")))
			if forwarded != nil {
				return forwarded.String()
			}
		}
		return host
	}
	return r.RemoteAddr
}
