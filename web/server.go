// Package web serves moread's page and its JSON API.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"log"
	"net/http"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"

	"github.com/uncleeugene/moread/compose"
	"github.com/uncleeugene/moread/config"
	"github.com/uncleeugene/moread/mailer"
	"github.com/uncleeugene/moread/search"
	"github.com/uncleeugene/moread/store"
)

//go:embed static
var staticFiles embed.FS

// Server is the web application.
type Server struct {
	cfg     *config.Config
	st      *store.Store
	idx     search.Searcher // nil: search is off
	tpl     compose.Template
	auth    *auth
	version string
	scans   chan struct{}
	events  hub
	// mailer is the node's momail, nil when moread works without one;
	// mailerUp tells whether its event stream is connected.
	mailer *mailer.Client
	// toss is what the Toss button does.
	toss     *tossButtons
	mailerUp atomic.Bool
	// flagEvery and baseEvery are how often the new-mail flag and the
	// message base are looked at.
	flagEvery, baseEvery time.Duration
}

// New makes the server.
func New(cfg *config.Config, st *store.Store, idx search.Searcher, tpl compose.Template, version string) (*Server, error) {
	a, err := newAuth(cfg)
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg: cfg, st: st, idx: idx, tpl: tpl, version: version,
		auth:      a,
		scans:     make(chan struct{}, 1),
		toss:      newTossButtons(cfg),
		flagEvery: 5 * time.Second,
		baseEvery: 2 * time.Second,
	}
	if cfg.Mailer.URL != "" {
		s.mailer = mailer.New(cfg.Mailer.URL, cfg.Mailer.Token)
	}
	if len(cfg.ScanCommand) > 0 {
		go s.scanLoop()
	}
	return s, nil
}

// SetupCode is the one-time code for the first-start setup, "" once a
// password is set.
func (s *Server) SetupCode() string { return s.auth.SetupCode() }

// Handler returns the HTTP handler.
func (s *Server) Handler() http.Handler {
	api := http.NewServeMux()
	api.HandleFunc("GET /api/me", s.handleMe)
	api.HandleFunc("GET /api/areas", s.handleAreas)
	api.HandleFunc("GET /api/areas/{id}/messages", s.handleAreaMessages)
	api.HandleFunc("POST /api/areas/{id}/read", s.handleAreaRead)
	api.HandleFunc("GET /api/messages/{id}", s.handleMessage)
	api.HandleFunc("POST /api/messages/{id}/read", s.handleMessageRead)
	api.HandleFunc("POST /api/messages/{id}/flags", s.handleMessageFlags)
	api.HandleFunc("DELETE /api/messages/{id}", s.handleMessageDelete)
	api.HandleFunc("POST /api/messages/delete", s.handleDeleteMany)
	api.HandleFunc("POST /api/messages/flags", s.handleFlagsMany)
	api.HandleFunc("GET /api/toss-button", s.handleTossButton)
	api.HandleFunc("PUT /api/toss-button", s.handleTossButtonSet)
	api.HandleFunc("DELETE /api/toss-button", s.handleTossButtonReset)
	api.HandleFunc("GET /api/messages/{id}/edit", s.handleEdit)
	api.HandleFunc("PUT /api/messages/{id}", s.handleUpdate)
	api.HandleFunc("GET /api/draft", s.handleDraft)
	api.HandleFunc("POST /api/messages", s.handleSave)
	api.HandleFunc("GET /api/nodes", s.handleNodes)
	api.HandleFunc("GET /api/search", s.handleSearch)
	api.HandleFunc("POST /api/poke", s.handlePoke)
	api.HandleFunc("GET /api/events", s.handleEvents)
	api.HandleFunc("GET /api/mailer", s.handleMailer)
	api.HandleFunc("POST /api/mailer/call", s.handleMailerCall)
	api.HandleFunc("POST /api/mailer/run", s.handleMailerRun)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Moread") != "1" {
			httpError(w, http.StatusForbidden, "missing X-Moread header")
			return
		}
		s.auth.handleLogin(w, r)
	})
	mux.Handle("POST /api/logout", s.auth.require(http.HandlerFunc(s.handleLogout)))
	mux.HandleFunc("GET /api/setup", s.auth.handleSetupNeeded)
	mux.HandleFunc("POST /api/setup", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Moread") != "1" {
			httpError(w, http.StatusForbidden, "missing X-Moread header")
			return
		}
		s.auth.handleSetup(w, r)
	})
	mux.Handle("POST /api/password", s.auth.require(http.HandlerFunc(s.auth.handlePassword)))
	mux.Handle("/api/", s.auth.require(api))

	static, _ := fs.Sub(staticFiles, "static")
	files := http.FileServerFS(static)
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	}))
	return securityHeaders(mux)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

// requestScan asks for the scan command to run; requests while it runs
// are folded into one more run.
func (s *Server) requestScan() {
	if len(s.cfg.ScanCommand) == 0 {
		return
	}
	select {
	case s.scans <- struct{}{}:
	default:
	}
}

func (s *Server) scanLoop() {
	for range s.scans {
		// Give a quick second message a moment to join the same run.
		time.Sleep(2 * time.Second)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		out, err := exec.CommandContext(ctx, s.cfg.ScanCommand[0], s.cfg.ScanCommand[1:]...).CombinedOutput()
		cancel()
		if err != nil {
			log.Printf("scan command failed: %v: %s", err, strings.TrimSpace(string(out)))
		} else {
			log.Printf("scan command done")
		}
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func httpError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
