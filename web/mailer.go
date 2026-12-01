package web

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/uncleeugene/moread/mailer"
	"github.com/uncleeugene/motoss/ftn"
)

// followMailer passes what the mailer does on to the open pages, as
// "mailer" events: the mailer's own (session_started, session_ended,
// toss_started, toss_finished) and "connection" when its stream comes up
// or goes down.
func (s *Server) followMailer(ctx context.Context) {
	tell := func(typ string, data any) {
		b, err := json.Marshal(map[string]any{"type": typ, "data": data})
		if err == nil {
			s.events.publishData("mailer", b)
		}
	}
	s.mailer.Follow(ctx,
		func(ev mailer.Event) { tell(ev.Type, ev.Data) },
		func(up bool) {
			if s.mailerUp.Swap(up) == up {
				return
			}
			if up {
				log.Printf("following the mailer at %s", s.cfg.Mailer.URL)
			} else {
				log.Printf("lost the mailer at %s; trying again", s.cfg.Mailer.URL)
			}
			tell("connection", map[string]bool{"up": up})
		})
}

// mailerError answers with the mailer's own words.
func mailerError(w http.ResponseWriter, err error) {
	var me *mailer.Error
	if errors.As(err, &me) && me.Code == 0 {
		httpError(w, http.StatusBadGateway, me.Message)
		return
	}
	if errors.As(err, &me) {
		code := http.StatusBadGateway
		if me.Code == http.StatusConflict || me.Code == http.StatusBadRequest || me.Code == http.StatusNotFound {
			code = me.Code // "a session with this node is already running"
		}
		httpError(w, code, "the mailer: "+me.Message)
		return
	}
	httpError(w, http.StatusBadGateway, err.Error())
}

// handleMailer is what the page shows of the mailer: its state (sessions,
// queue, the tosser's last run) and its links.
func (s *Server) handleMailer(w http.ResponseWriter, r *http.Request) {
	if s.mailer == nil {
		writeJSON(w, map[string]any{"configured": false})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	st, err := s.mailer.Status(ctx)
	if err != nil {
		writeJSON(w, map[string]any{"configured": true, "connected": false, "error": err.Error()})
		return
	}
	links, err := s.mailer.Links(ctx)
	if err != nil {
		links = nil
	}
	sessions := make([]mailer.Session, 0, len(st.Sessions))
	for _, x := range st.Sessions {
		sessions = append(sessions, x)
	}
	if links == nil {
		links = []mailer.Link{}
	}
	if st.Queue == nil {
		st.Queue = []mailer.QueueEntry{}
	}
	type job struct {
		Name string `json:"name"`
		mailer.JobStatus
	}
	jobs := []job{}
	for name, j := range st.Jobs {
		jobs = append(jobs, job{Name: name, JobStatus: j})
	}
	sort.Slice(jobs, func(a, b int) bool { return jobs[a].Name < jobs[b].Name })
	writeJSON(w, map[string]any{
		"configured": true,
		"connected":  true,
		"jobs":       jobs,
		"following":  s.mailerUp.Load(),
		"address":    st.Address,
		"version":    st.Version,
		"muted":      st.Muted,
		"sessions":   sessions,
		"queue":      st.Queue,
		"tosser":     st.Tosser,
		"links":      links,
	})
}

// handleMailerRun asks the mailer to run one of its jobs.
func (s *Server) handleMailerRun(w http.ResponseWriter, r *http.Request) {
	if s.mailer == nil {
		httpError(w, http.StatusNotFound, "no mailer is configured (mailer in moread.yaml)")
		return
	}
	var req struct {
		Job string `json:"job"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil || strings.TrimSpace(req.Job) == "" {
		httpError(w, http.StatusBadRequest, "which job?")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if err := s.mailer.Run(ctx, req.Job); err != nil {
		mailerError(w, err)
		return
	}
	log.Printf("asked the mailer to run job %s", req.Job)
	writeJSON(w, map[string]bool{"ok": true})
}

// handleMailerCall asks the mailer to call a system now.
func (s *Server) handleMailerCall(w http.ResponseWriter, r *http.Request) {
	if s.mailer == nil {
		httpError(w, http.StatusNotFound, "no mailer is configured (mailer in moread.yaml)")
		return
	}
	var req struct {
		Address string `json:"address"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	if _, err := ftn.ParseAddr(strings.TrimSpace(req.Address)); err != nil {
		httpError(w, http.StatusBadRequest, "address: "+err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if err := s.mailer.Call(ctx, strings.TrimSpace(req.Address)); err != nil {
		mailerError(w, err)
		return
	}
	log.Printf("asked the mailer to call %s", req.Address)
	writeJSON(w, map[string]bool{"ok": true})
}
