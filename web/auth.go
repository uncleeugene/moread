package web

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const sessionCookie = "moread_session"

// auth checks the password and signs session cookies.
type auth struct {
	hash   []byte
	secret []byte
	ttl    time.Duration
	secure bool
	mu     sync.Mutex
	fails  map[string][]time.Time // recent failed logins per client IP
}

func newAuth(hash, secret string, days int, secure bool) *auth {
	a := &auth{hash: []byte(hash), ttl: time.Duration(days) * 24 * time.Hour, secure: secure, fails: map[string][]time.Time{}}
	if secret != "" {
		a.secret = []byte(secret)
	} else {
		a.secret = make([]byte, 32)
		rand.Read(a.secret)
	}
	return a
}

func (a *auth) sign(payload string) string {
	m := hmac.New(sha256.New, a.secret)
	m.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// token is "<expiry unix>.<signature>".
func (a *auth) token(now time.Time) string {
	exp := strconv.FormatInt(now.Add(a.ttl).Unix(), 10)
	return exp + "." + a.sign(exp)
}

func (a *auth) valid(tok string, now time.Time) bool {
	exp, sig, ok := strings.Cut(tok, ".")
	if !ok {
		return false
	}
	if subtle.ConstantTimeCompare([]byte(sig), []byte(a.sign(exp))) != 1 {
		return false
	}
	n, err := strconv.ParseInt(exp, 10, 64)
	return err == nil && now.Unix() < n
}

func (a *auth) loggedIn(r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	return err == nil && a.valid(c.Value, time.Now())
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// blocked reports whether ip failed too often lately: 10 failures in 15
// minutes lock it out until the oldest of them is 15 minutes old.
func (a *auth) blocked(ip string, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	var recent []time.Time
	for _, t := range a.fails[ip] {
		if now.Sub(t) < 15*time.Minute {
			recent = append(recent, t)
		}
	}
	a.fails[ip] = recent
	return len(recent) >= 10
}

func (a *auth) failed(ip string, now time.Time) {
	a.mu.Lock()
	a.fails[ip] = append(a.fails[ip], now)
	a.mu.Unlock()
}

func (a *auth) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	ip, now := clientIP(r), time.Now()
	if a.blocked(ip, now) {
		httpError(w, http.StatusTooManyRequests, "too many failed logins; try again later")
		return
	}
	if bcrypt.CompareHashAndPassword(a.hash, []byte(req.Password)) != nil {
		a.failed(ip, now)
		time.Sleep(time.Second)
		httpError(w, http.StatusUnauthorized, "wrong password")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: a.token(now), Path: "/",
		MaxAge: int(a.ttl.Seconds()), HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteStrictMode,
	})
	writeJSON(w, map[string]bool{"ok": true})
}

func (a *auth) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteStrictMode,
	})
	writeJSON(w, map[string]bool{"ok": true})
}

// require lets through only logged-in requests. Requests that change
// something must also carry the X-Moread header, which a page on another
// site cannot send without the browser asking first (CSRF protection on
// top of the SameSite cookie).
func (a *auth) require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("X-Moread") != "1" {
			httpError(w, http.StatusForbidden, "missing X-Moread header")
			return
		}
		if !a.loggedIn(r) {
			httpError(w, http.StatusUnauthorized, "login required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// HashPassword makes a password_hash for the configuration.
func HashPassword(pw string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	return string(h), err
}
