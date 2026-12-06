package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/uncleeugene/moread/config"
	"github.com/uncleeugene/ftnkit/mailer"
)

// SettingsFile keeps what is set on the page and outlives a restart: for
// now the Toss button. It lives in the data folder, beside AuthFile.
const SettingsFile = "moread-settings.json"

type settings struct {
	TossButton *config.TossButton `json:"toss_button,omitempty"`
}

// tossButtons is the Toss button: the configuration's, and the page's,
// which wins while it is set.
type tossButtons struct {
	mu   sync.Mutex
	file string // "": nowhere to keep the page's
	cfg  config.TossButton
	page *config.TossButton
}

func newTossButtons(cfg *config.Config) *tossButtons {
	b := &tossButtons{cfg: cfg.TossButton.WithDefaults()}
	if cfg.DataDir == "" {
		return b
	}
	b.file = filepath.Join(cfg.DataDir, SettingsFile)
	data, err := os.ReadFile(b.file)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("settings: %v", err)
		}
		return b
	}
	var st settings
	if err := json.Unmarshal(data, &st); err != nil {
		log.Printf("settings: %s: %v", b.file, err)
		return b
	}
	if st.TossButton != nil {
		tb := st.TossButton.WithDefaults()
		if err := tb.Check(cfg.Mailer.URL != ""); err != nil {
			log.Printf("settings: the Toss button set on the page is not used: %v", err)
		} else {
			b.page = &tb
		}
	}
	return b
}

// current is the button in use, and where it comes from: "page",
// "config" or "default".
func (b *tossButtons) current() (config.TossButton, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.page != nil {
		return *b.page, "page"
	}
	from := "config"
	if b.cfg.Label == config.DefaultTossButton.Label && strings.Join(b.cfg.Do, "\n") == strings.Join(config.DefaultTossButton.Do, "\n") {
		from = "default"
	}
	return b.cfg, from
}

// set keeps the page's button (nil: forget it, back to the configuration's).
func (b *tossButtons) set(tb *config.TossButton) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.file == "" {
		return errors.New("moread has no data folder (data_dir) to keep it in")
	}
	data, err := json.MarshalIndent(settings{TossButton: tb}, "", "  ")
	if err != nil {
		return err
	}
	tmp := b.file + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, b.file); err != nil {
		os.Remove(tmp)
		return err
	}
	b.page = tb
	return nil
}

type tossButtonJSON struct {
	Label   string            `json:"label"`
	Do      []string          `json:"do"`
	From    string            `json:"from"`
	Config  config.TossButton `json:"config"` // what a reset goes back to
	Mailer  bool              `json:"mailer"` // steps other than toss can be used
	CanSave bool              `json:"can_save"`
}

func (s *Server) tossButtonJSON() tossButtonJSON {
	tb, from := s.toss.current()
	return tossButtonJSON{Label: tb.Label, Do: tb.Do, From: from, Config: s.toss.cfg,
		Mailer: s.mailer != nil, CanSave: s.toss.file != ""}
}

func (s *Server) handleTossButton(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.tossButtonJSON())
}

// handleTossButtonSet sets the button from the page: {"label", "do"}.
func (s *Server) handleTossButtonSet(w http.ResponseWriter, r *http.Request) {
	var req config.TossButton
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	req.Label = strings.TrimSpace(req.Label)
	var do []string
	for _, d := range req.Do {
		if d = strings.TrimSpace(d); d != "" {
			do = append(do, d)
		}
	}
	req.Do = do
	if len([]rune(req.Label)) > 40 || len(req.Do) > 20 {
		httpError(w, http.StatusBadRequest, "at most 40 characters of label and 20 steps")
		return
	}
	req = req.WithDefaults()
	if err := req.Check(s.mailer != nil); err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.toss.set(&req); err != nil {
		s.fail(w, err)
		return
	}
	log.Printf("the Toss button is now %q: %s", req.Label, strings.Join(req.Do, "; "))
	writeJSON(w, s.tossButtonJSON())
}

// handleTossButtonReset goes back to the configuration's button.
func (s *Server) handleTossButtonReset(w http.ResponseWriter, r *http.Request) {
	if err := s.toss.set(nil); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, s.tossButtonJSON())
}

// pressToss does what the Toss button says, step by step, stopping at the
// first that fails. It returns what was done, for the page.
func (s *Server) pressToss() (done []string, via string, err error) {
	tb, _ := s.toss.current()
	steps, err := tb.Steps()
	if err != nil {
		return nil, "", err
	}
	for _, st := range steps {
		if st.Verb == "toss" {
			v, err := s.requestToss("request")
			if err != nil {
				return done, via, err
			}
			via = v
			done = append(done, "toss")
			continue
		}
		if s.mailer == nil {
			return done, via, fmt.Errorf("%q needs the mailer's API (mailer.url)", st.String())
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		switch st.Verb {
		case "run":
			err = s.mailer.Run(ctx, st.Job)
		case "call":
			err = s.mailer.Call(ctx, st.Address)
		case "poll":
			err = s.mailer.Poll(ctx, st.Address, st.Flavor)
		case "scan":
			err = s.mailer.Scan(ctx)
		}
		cancel()
		if err != nil {
			log.Printf("Toss button: %s: %v", st, err)
			return done, via, err
		}
		log.Printf("Toss button: %s", st)
		via = "mailer"
		done = append(done, st.String())
	}
	return done, via, nil
}

func (s *Server) handlePoke(w http.ResponseWriter, r *http.Request) {
	done, via, err := s.pressToss()
	if err != nil {
		msg := err.Error()
		var me *mailer.Error
		code := http.StatusBadGateway
		switch {
		case errors.Is(err, errNoPoke):
			code = http.StatusNotFound
		case errors.As(err, &me) && me.Code != 0:
			msg = "the mailer: " + me.Message
		case errors.As(err, &me):
			msg = me.Message
		}
		if len(done) > 0 {
			msg = fmt.Sprintf("%s (done: %s)", msg, strings.Join(done, ", "))
		}
		httpError(w, code, msg)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "via": via, "done": done})
}
