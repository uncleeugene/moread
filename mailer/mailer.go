// Package mailer talks to momail, the mailer of the node: its status, its
// links, asking it to toss or to call, and following what it does
// (GET /api/stream). It is moread's server that talks to it, so the API
// token never reaches the browser.
package mailer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Client talks to one momail.
type Client struct {
	base  string
	token string
	hc    *http.Client // ordinary requests
	sc    *http.Client // the stream: no overall timeout
}

// New makes a client for momail's API at url (http://host:8080).
func New(url, token string) *Client {
	return &Client{
		base:  strings.TrimRight(url, "/"),
		token: token,
		hc:    &http.Client{Timeout: 15 * time.Second},
		sc:    &http.Client{},
	}
}

// Error is an error momail answered with (Code), or that it could not be
// reached (Code 0, Cause saying why).
type Error struct {
	Code    int
	Message string
	Cause   error
}

func (e *Error) Error() string { return e.Message }
func (e *Error) Unwrap() error { return e.Cause }

func (c *Client) request(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return &Error{Message: "the mailer cannot be reached; is momail running at " + c.base + "?", Cause: err}
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 300 {
		var e struct {
			Message string `json:"message"`
		}
		json.Unmarshal(data, &e)
		if e.Message == "" {
			e.Message = strings.TrimSpace(string(data))
		}
		if resp.StatusCode == http.StatusUnauthorized {
			e.Message = "the mailer refused the token (mailer.token in moread.yaml)"
		}
		return &Error{Code: resp.StatusCode, Message: e.Message}
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

// Session is a session with another system.
type Session struct {
	Remote        string     `json:"remote"`
	Direction     string     `json:"direction"` // IN or OUT
	State         string     `json:"state"`
	CurrentFile   string     `json:"current_file,omitempty"`
	FilePos       int64      `json:"file_pos,omitempty"`
	FileSize      int64      `json:"file_size,omitempty"`
	StartedAt     time.Time  `json:"started_at"`
	EndTime       *time.Time `json:"end_time,omitempty"`
	Error         string     `json:"error,omitempty"`
	FilesSent     int        `json:"files_sent"`
	FilesReceived int        `json:"files_received"`
}

// QueueEntry is a system with mail waiting to go out.
type QueueEntry struct {
	Address      string `json:"address"`
	Flavor       string `json:"flavor"`
	Files        int    `json:"files"`
	NetmailSize  int64  `json:"netmail_size"`
	EchomailSize int64  `json:"echomail_size"`
	IsSuspended  bool   `json:"is_suspended"`
}

// TossRun is one run of a job: the tosser's, or any other.
type TossRun struct {
	Job      string     `json:"job,omitempty"`
	Reason   string     `json:"reason"`
	Started  time.Time  `json:"started"`
	Finished *time.Time `json:"finished,omitempty"`
	OK       bool       `json:"ok"`
	Error    string     `json:"error,omitempty"`
	ExitCode int        `json:"exit_code"`
	Output   string     `json:"output,omitempty"`
	Summary  *struct {
		Packets  int            `json:"packets"`
		Stored   int            `json:"stored"`
		Exported int            `json:"exported"`
		Bad      int            `json:"bad"`
		Dupes    int            `json:"dupes"`
		Areas    map[string]int `json:"areas,omitempty"`
		Problems []string       `json:"problems,omitempty"`
	} `json:"summary,omitempty"`
}

// Tosser is the tosser's state.
type Tosser struct {
	Configured bool     `json:"configured"`
	Running    *TossRun `json:"running,omitempty"`
	Pending    bool     `json:"pending"`
	Last       *TossRun `json:"last,omitempty"`
}

// JobStatus is a job's state.
type JobStatus struct {
	Command      string   `json:"command"`
	AfterSession bool     `json:"after_session"`
	Running      *TossRun `json:"running,omitempty"`
	Pending      bool     `json:"pending"`
	Last         *TossRun `json:"last,omitempty"`
}

// Status is what moread shows of the mailer.
type Status struct {
	Address  string             `json:"address"`
	Version  string             `json:"version"`
	Muted    bool               `json:"muted"`
	Sessions map[string]Session `json:"sessions"`
	Queue    []QueueEntry       `json:"outbound_queue"`
	Tosser   Tosser             `json:"tosser"`
	// Jobs are the mailer's jobs by name; nil from a mailer without jobs.
	Jobs map[string]JobStatus `json:"jobs"`
}

// Status asks for the mailer's state.
func (c *Client) Status(ctx context.Context) (*Status, error) {
	var s Status
	if err := c.request(ctx, http.MethodGet, "/api/status", nil, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// Link is a configured link, with its recent results.
type Link struct {
	Address string `json:"address"`
	Active  bool   `json:"active"`
	Stats   struct {
		LastSuccess  *time.Time `json:"last_success,omitempty"`
		LastFailure  *time.Time `json:"last_failure,omitempty"`
		LastError    string     `json:"last_error,omitempty"`
		FailedInARow int        `json:"failed_in_a_row"`
	} `json:"stats"`
	Queue *QueueEntry `json:"queue,omitempty"`
}

// Links lists the mailer's links.
func (c *Client) Links(ctx context.Context) ([]Link, error) {
	var l []Link
	err := c.request(ctx, http.MethodGet, "/api/links", nil, &l)
	return l, err
}

// Toss asks the mailer to run the tosser.
func (c *Client) Toss(ctx context.Context) error {
	return c.request(ctx, http.MethodPost, "/api/control", map[string]string{"action": "toss"}, nil)
}

// Run asks the mailer to run one of its jobs.
func (c *Client) Run(ctx context.Context, job string) error {
	return c.request(ctx, http.MethodPost, "/api/control", map[string]string{"action": "run", "job": job}, nil)
}

// Call asks the mailer to call a system now.
func (c *Client) Call(ctx context.Context, address string) error {
	return c.request(ctx, http.MethodPost, "/api/control", map[string]string{"action": "call_now", "address": address}, nil)
}

// Poll puts a poll for a system in the outbound, with a flavor (crash,
// normal, direct, hold; "" is crash), and has the mailer look at it.
func (c *Client) Poll(ctx context.Context, address, flavor string) error {
	return c.request(ctx, http.MethodPost, "/api/control", map[string]string{"action": "queue_poll", "address": address, "flavor": flavor}, nil)
}

// Scan has the mailer look at its outbound now.
func (c *Client) Scan(ctx context.Context) error {
	return c.request(ctx, http.MethodPost, "/api/control", map[string]string{"action": "force_scan"}, nil)
}

// Event is something the mailer did.
type Event struct {
	Type string          `json:"type"`
	Time time.Time       `json:"time"`
	Data json.RawMessage `json:"data"`
}

// Follow reads the mailer's event stream until ctx ends, reconnecting
// after a pause when it breaks. connected is told when the stream comes
// up and goes down.
func (c *Client) Follow(ctx context.Context, event func(Event), connected func(bool)) {
	pause := 2 * time.Second
	for ctx.Err() == nil {
		started := time.Now()
		err := c.follow(ctx, event, connected)
		if ctx.Err() != nil {
			return
		}
		connected(false)
		if time.Since(started) > time.Minute {
			pause = 2 * time.Second // it worked for a while: start over
		}
		_ = err
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
		if pause < time.Minute {
			pause *= 2
		}
	}
}

func (c *Client) follow(ctx context.Context, event func(Event), connected func(bool)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/api/stream", nil)
	if err != nil {
		return err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := c.sc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the mailer's stream: %s", resp.Status)
	}
	connected(true)
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 4<<20) // a toss report can be long
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var ev Event
		if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev) == nil && ev.Type != "" {
			event(ev)
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return errors.New("the mailer's stream ended")
}
