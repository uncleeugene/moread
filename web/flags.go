package web

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/uncleeugene/moread/mailer"
	"github.com/uncleeugene/moread/store"
)

// moread learns of new mail by watching the message base it shares with
// the tosser (watchBase); a new-mail flag is an optional extra.
//
// Flag files connect moread with whatever runs the tosser, in the old
// semaphore way. moread creates the poke flag to ask for a toss and scan
// (on logout, on request, and after a save if configured); the scheduler
// removes it when it starts the tosser. Something that has tossed new mail
// creates the new-mail flag; moread notices it, removes it, and tells the
// open pages.

var errNoPoke = errors.New("no poke flag is configured (flags.poke)")

// poke creates or touches the poke flag. Its one line says why and when,
// which is all a scheduler needs and helps when reading logs.
func (s *Server) poke(reason string) error {
	path := s.cfg.Flags.Poke
	if path == "" {
		return errNoPoke
	}
	line := fmt.Sprintf("moread %s %s\n", reason, time.Now().Format(time.RFC3339))
	if err := os.WriteFile(path, []byte(line), 0o644); err != nil {
		return err
	}
	// Touch it even if it existed with this content, so a scheduler that
	// looks at the time sees a new request.
	now := time.Now()
	os.Chtimes(path, now, now)
	log.Printf("poked the tosser (%s): %s", reason, path)
	return nil
}

// requestToss asks for the tosser to run: through the mailer's API when
// moread works with one, else (or if the mailer cannot be reached) with the
// poke flag. via says which way it went.
func (s *Server) requestToss(reason string) (via string, err error) {
	if s.mailer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err = s.mailer.Toss(ctx)
		cancel()
		if err == nil {
			log.Printf("asked the mailer to toss (%s)", reason)
			return "mailer", nil
		}
		if cause := errors.Unwrap(err); cause != nil {
			log.Printf("asking the mailer to toss (%s): %v (%v)", reason, err, cause)
		} else {
			log.Printf("asking the mailer to toss (%s): %v", reason, err)
		}
		if s.cfg.Flags.Poke == "" {
			return "", err
		}
	}
	if perr := s.poke(reason); perr != nil {
		if err != nil { // the mailer's error says more
			return "", err
		}
		return "", perr
	}
	return "flag", nil
}

func (s *Server) handlePoke(w http.ResponseWriter, r *http.Request) {
	via, err := s.requestToss("request")
	if err != nil {
		var me *mailer.Error
		switch {
		case errors.Is(err, errNoPoke):
			httpError(w, http.StatusNotFound, err.Error())
		case errors.As(err, &me) && me.Code == 0:
			httpError(w, http.StatusBadGateway, me.Message)
		case errors.As(err, &me):
			httpError(w, http.StatusBadGateway, "the mailer: "+me.Message)
		default:
			httpError(w, http.StatusBadGateway, err.Error())
		}
		return
	}
	writeJSON(w, map[string]any{"ok": true, "via": via})
}

// handleLogout asks for a toss, so what you wrote goes out, and logs out.
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if s.mailer != nil || s.cfg.Flags.Poke != "" {
		if _, err := s.requestToss("logout"); err != nil {
			log.Printf("toss on logout: %v", err)
		}
	}
	s.auth.handleLogout(w, r)
}

// ---- Telling open pages ------------------------------------------------------

// hub passes events to the pages that listen (Server-Sent Events).
type hub struct {
	mu   sync.Mutex
	subs map[chan pageEvent]struct{}
}

// pageEvent is an event for the pages: its name, and its data as JSON
// (nil: none).
type pageEvent struct {
	name string
	data []byte
}

func (h *hub) subscribe() chan pageEvent {
	ch := make(chan pageEvent, 16)
	h.mu.Lock()
	if h.subs == nil {
		h.subs = map[chan pageEvent]struct{}{}
	}
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch
}

func (h *hub) unsubscribe(ch chan pageEvent) {
	h.mu.Lock()
	delete(h.subs, ch)
	h.mu.Unlock()
}

// publish sends an event to every listener; a listener that is behind
// misses it rather than holding up the rest.
func (h *hub) publish(event string) { h.publishData(event, nil) }

// publishData sends an event with data (JSON).
func (h *hub) publishData(event string, data []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- pageEvent{event, data}:
		default:
		}
	}
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	// The server's timeouts are for ordinary requests; this one lasts.
	// (The read deadline matters too: the server keeps reading in the
	// background, and a timeout there would end the request.)
	rc.SetWriteDeadline(time.Time{})
	rc.SetReadDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no") // nginx: do not buffer
	ch := s.events.subscribe()
	defer s.events.unsubscribe(ch)
	fmt.Fprint(w, "retry: 10000\n\n")
	if err := rc.Flush(); err != nil {
		return
	}
	beat := time.NewTicker(25 * time.Second)
	defer beat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-ch:
			data := ev.data
			if data == nil {
				data = []byte("{}")
			}
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.name, data)
		case <-beat.C:
			// Keeps proxies from closing a quiet connection.
			fmt.Fprint(w, ": beat\n\n")
		}
		if err := rc.Flush(); err != nil {
			return
		}
	}
}

// ---- Watching for new mail ---------------------------------------------------

// Run does the server's background work until ctx ends: watching the
// message base for new mail, and the new-mail flag if one is set.
func (s *Server) Run(ctx context.Context) {
	if s.cfg.Flags.NewMail != "" {
		go s.watchFlag(ctx)
	}
	if s.mailer != nil {
		go s.followMailer(ctx)
	}
	s.watchBase(ctx)
}

func (s *Server) watchFlag(ctx context.Context) {
	t := time.NewTicker(s.flagEvery)
	defer t.Stop()
	var last time.Time
	for {
		last = s.checkNewMail(last)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// watchBase notices mail the tosser stores, without any flag: the base
// is shared, and SQLite tells when another program has written to it.
func (s *Server) watchBase(ctx context.Context) {
	w, err := s.st.NewWatcher(ctx)
	if err != nil {
		log.Printf("watching the message base: %v", err)
		return
	}
	defer w.Close()
	newest, err := s.st.NewestReceived()
	if err != nil {
		log.Printf("watching the message base: %v", err)
	}
	t := time.NewTicker(s.baseEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		newest = s.checkBase(ctx, w, newest)
	}
}

// checkBase looks for new mail if the base changed since the last look,
// and returns the newest received message's id. Your own writing and
// reading change the base too, but bring no received mail.
func (s *Server) checkBase(ctx context.Context, w *store.Watcher, newest int64) int64 {
	changed, err := w.Changed(ctx)
	if err != nil || !changed {
		return newest
	}
	n, err := s.st.NewestReceived()
	if err != nil || n <= newest {
		return newest
	}
	s.mailArrived("message base")
	return n
}

// mailArrived makes new mail searchable at once and tells the open pages.
func (s *Server) mailArrived(how string) {
	if s.idx != nil {
		if err := s.idx.Sync(); err != nil {
			log.Printf("search index: %v", err)
		}
	}
	log.Printf("new mail (%s)", how)
	s.events.publish("mail")
}

// checkNewMail reacts to the new-mail flag if it is there and newer than
// the last one seen: it removes the flag (unless told to keep it), brings
// the search index up to date and tells the open pages. It returns the
// flag's time, so that a flag that cannot be removed counts only once.
func (s *Server) checkNewMail(last time.Time) time.Time {
	path := s.cfg.Flags.NewMail
	fi, err := os.Stat(path)
	if err != nil || !fi.ModTime().After(last) {
		return last
	}
	if !s.cfg.Flags.KeepNewMail {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("new-mail flag: %v", err)
		}
	}
	s.mailArrived("flag " + path)
	return fi.ModTime()
}
