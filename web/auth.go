package web

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/uncleeugene/moread/config"
)

const sessionCookie = "moread_session"

// AuthFile is the login file's name, in the data folder.
const AuthFile = "moread-auth.json"

// minPassword is the shortest password accepted.
const minPassword = 8

// auth checks the password and signs session cookies.
//
// The password hash comes from the configuration (password_hash), or else
// from the login file, where the first-start setup, MOREAD_PASSWORD and
// "Change password" put it. The session secret likewise, so that logins
// survive a restart. With no password anywhere, moread waits to be set up:
// whoever has the setup code from its log chooses the password.
type auth struct {
	ttl    time.Duration
	secure bool
	file   string // the login file

	mu         sync.Mutex
	hash       []byte // nil: not set up yet
	fromConfig bool   // the hash is in moread.yaml, not the login file
	secret     []byte
	setupCode  string                 // while not set up
	fails      map[string][]time.Time // recent failures per client IP
}

// authState is the login file.
type authState struct {
	PasswordHash  string `json:"password_hash,omitempty"`
	SessionSecret string `json:"session_secret,omitempty"`
}

func newAuth(cfg *config.Config) (*auth, error) {
	a := &auth{
		ttl: time.Duration(cfg.SessionDays) * 24 * time.Hour, secure: cfg.SecureCookie,
		fails: map[string][]time.Time{},
	}
	if cfg.DataDir != "" {
		a.file = filepath.Join(cfg.DataDir, AuthFile)
	}
	st, err := a.load()
	if err != nil {
		return nil, err
	}
	dirty := false

	switch {
	case cfg.PasswordHash != "":
		a.hash, a.fromConfig = []byte(cfg.PasswordHash), true
	case st.PasswordHash != "":
		a.hash = []byte(st.PasswordHash)
	case cfg.InitialPassword != "":
		if len(cfg.InitialPassword) < minPassword {
			return nil, fmt.Errorf("MOREAD_PASSWORD: use at least %d characters", minPassword)
		}
		h, err := HashPassword(cfg.InitialPassword)
		if err != nil {
			return nil, err
		}
		a.hash, st.PasswordHash, dirty = []byte(h), h, true
	default:
		a.setupCode = newSetupCode()
	}

	switch {
	case cfg.SessionSecret != "":
		a.secret = []byte(cfg.SessionSecret)
	case st.SessionSecret != "":
		a.secret = []byte(st.SessionSecret)
	default:
		b := make([]byte, 32)
		rand.Read(b)
		st.SessionSecret = hex.EncodeToString(b)
		a.secret, dirty = []byte(st.SessionSecret), true
	}

	if dirty {
		if err := a.save(st); err != nil {
			if st.PasswordHash != "" && !a.fromConfig && cfg.InitialPassword != "" {
				return nil, fmt.Errorf("saving the password from MOREAD_PASSWORD: %w", err)
			}
			// Only the session secret: logins just do not survive restarts.
			log.Printf("cannot keep the session secret (%v): logins end when moread restarts", err)
		} else if cfg.InitialPassword != "" && !a.fromConfig {
			log.Printf("password set from MOREAD_PASSWORD and kept in %s", a.file)
		}
	}
	return a, nil
}

func (a *auth) load() (authState, error) {
	var st authState
	if a.file == "" {
		return st, nil
	}
	b, err := os.ReadFile(a.file)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return st, fmt.Errorf("%s: %w", a.file, err)
	}
	return st, nil
}

// save writes the login file in one step, readable by its owner only.
func (a *auth) save(st authState) error {
	if a.file == "" {
		return errors.New("no data folder to keep the login file in")
	}
	b, _ := json.MarshalIndent(st, "", "  ")
	tmp := a.file + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, a.file); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// setPassword hashes a new password and keeps it in the login file.
func (a *auth) setPassword(pw string) error {
	h, err := HashPassword(pw)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	st, err := a.load()
	if err != nil {
		return err
	}
	st.PasswordHash = h
	if err := a.save(st); err != nil {
		return err
	}
	a.hash, a.setupCode = []byte(h), ""
	return nil
}

// newSetupCode makes a one-time code, without letters that look alike:
// XXXX-XXXX-XXXX, about 60 bits.
func newSetupCode() string {
	const alphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
	b := make([]byte, 12)
	rand.Read(b)
	var out strings.Builder
	for i, c := range b {
		if i > 0 && i%4 == 0 {
			out.WriteByte('-')
		}
		out.WriteByte(alphabet[int(c)%len(alphabet)])
	}
	return out.String()
}

// SetupCode is the code to give on first start, "" once set up.
func (a *auth) SetupCode() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.setupCode
}

func (a *auth) currentHash() []byte {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.hash
}

func (a *auth) secretKey() []byte {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.secret
}

func (a *auth) sign(payload string) string {
	m := hmac.New(sha256.New, a.secretKey())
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
	hash := a.currentHash()
	if hash == nil {
		httpError(w, http.StatusConflict, "moread is not set up yet")
		return
	}
	if bcrypt.CompareHashAndPassword(hash, []byte(req.Password)) != nil {
		a.failed(ip, now)
		time.Sleep(time.Second)
		httpError(w, http.StatusUnauthorized, "wrong password")
		return
	}
	a.logIn(w, now)
	writeJSON(w, map[string]bool{"ok": true})
}

func (a *auth) logIn(w http.ResponseWriter, now time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: a.token(now), Path: "/",
		MaxAge: int(a.ttl.Seconds()), HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteStrictMode,
	})
}

// handleSetupNeeded tells the page whether to show the first-start setup.
func (a *auth) handleSetupNeeded(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]bool{"needed": a.SetupCode() != ""})
}

// handleSetup sets the password on first start, for whoever has the setup
// code from moread's log, and logs them in.
func (a *auth) handleSetup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code     string `json:"code"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	code := a.SetupCode()
	if code == "" {
		httpError(w, http.StatusConflict, "moread is set up already")
		return
	}
	ip, now := clientIP(r), time.Now()
	if a.blocked(ip, now) {
		httpError(w, http.StatusTooManyRequests, "too many failed attempts; try again later")
		return
	}
	norm := func(s string) string {
		return strings.Map(func(r rune) rune {
			if r == '-' || r == ' ' {
				return -1
			}
			return r
		}, strings.ToUpper(strings.TrimSpace(s)))
	}
	if subtle.ConstantTimeCompare([]byte(norm(req.Code)), []byte(norm(code))) != 1 {
		a.failed(ip, now)
		time.Sleep(time.Second)
		httpError(w, http.StatusUnauthorized, "wrong setup code")
		return
	}
	if len(req.Password) < minPassword {
		httpError(w, http.StatusBadRequest, fmt.Sprintf("use at least %d characters", minPassword))
		return
	}
	if err := a.setPassword(req.Password); err != nil {
		log.Printf("setup: %v", err)
		httpError(w, http.StatusInternalServerError, fmt.Sprintf(
			"cannot keep the password (%v). Make %s writable, or set password_hash in moread.yaml or MOREAD_PASSWORD", err, a.file))
		return
	}
	log.Printf("set up: password kept in %s", a.file)
	a.logIn(w, now)
	writeJSON(w, map[string]bool{"ok": true})
}

// handlePassword changes the password, given the current one.
func (a *auth) handlePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	a.mu.Lock()
	fromConfig := a.fromConfig
	a.mu.Unlock()
	if fromConfig {
		httpError(w, http.StatusConflict, "the password is set in moread.yaml (password_hash): change it there")
		return
	}
	ip, now := clientIP(r), time.Now()
	if a.blocked(ip, now) {
		httpError(w, http.StatusTooManyRequests, "too many failed attempts; try again later")
		return
	}
	if bcrypt.CompareHashAndPassword(a.currentHash(), []byte(req.Current)) != nil {
		a.failed(ip, now)
		time.Sleep(time.Second)
		httpError(w, http.StatusUnauthorized, "the current password is wrong")
		return
	}
	if len(req.New) < minPassword {
		httpError(w, http.StatusBadRequest, fmt.Sprintf("use at least %d characters", minPassword))
		return
	}
	if err := a.setPassword(req.New); err != nil {
		log.Printf("change password: %v", err)
		httpError(w, http.StatusInternalServerError, "cannot keep the new password: "+err.Error())
		return
	}
	log.Printf("password changed")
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
