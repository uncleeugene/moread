// Package config reads moread.yaml.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"github.com/uncleeugene/ftnkit/charset"
	"github.com/uncleeugene/motoss/ftn"
)

// Config is the configuration of moread.
type Config struct {
	// Listen is the address of the web server (default 127.0.0.1:8090).
	Listen string `yaml:"listen"`

	// MessageBase is the motoss message base (msgbase.sqlite).
	MessageBase string `yaml:"message_base"`
	// NodelistIndex is motoss's nodelist index (nodelist.sqlite), used to
	// look up addresses and sysops. Optional.
	NodelistIndex string `yaml:"nodelist_index"`

	// Name is who you are: the From of your messages.
	Name string `yaml:"name"`
	// Reader is whose read marks and last-read positions are kept
	// (default: Name; gossiped uses its username, so the same name shares
	// the positions with it).
	Reader string `yaml:"reader"`
	// Address is your main address. Default: the system address recorded
	// in the message base. Areas with an AKA use theirs.
	Address string `yaml:"address"`

	// Origin is the text of the origin line of echomail.
	Origin string `yaml:"origin"`
	// Tearline is the text after "--- " (default: "moread <version>").
	Tearline string `yaml:"tearline"`
	// Charset is used for reading messages that do not say theirs and are
	// in areas without a default, and for writing in such areas
	// (default CP866).
	Charset string `yaml:"charset"`
	// Template is a GoldED/gossiped-style template file. Optional.
	Template string `yaml:"template"`
	// QuoteMargin wraps quoted lines to this width; 0 disables (default 72).
	QuoteMargin *int `yaml:"quote_margin"`

	// DataDir is where moread keeps its own files: the login file and, by
	// default, the search index. Default: the message base's folder.
	DataDir string `yaml:"data_dir"`

	// PasswordHash is the bcrypt hash of the login password (make one with:
	// moread passwd). Optional: without it, the password is set on first
	// start and kept in the login file in DataDir.
	PasswordHash string `yaml:"password_hash"`
	// SessionSecret signs login cookies. Optional: without it, one is made
	// and kept in the login file, so logins survive a restart.
	SessionSecret string `yaml:"session_secret"`
	// SessionDays is how long a login lasts (default 30).
	SessionDays int `yaml:"session_days"`
	// SecureCookie marks the cookie Secure: set it when moread is served
	// over HTTPS (behind a reverse proxy).
	SecureCookie bool `yaml:"secure_cookie"`

	// SearchIndex is moread's own full-text index (default:
	// moread-search.sqlite next to the message base); "off" turns search
	// off.
	SearchIndex string `yaml:"search_index"`

	// Flags are semaphore files shared with whatever runs the tosser.
	Flags Flags `yaml:"flags"`

	// Mailer is the node's momail, if moread should work with it: ask it
	// to toss and to call, and show what it does. Optional.
	Mailer Mailer `yaml:"mailer"`

	// TossButton is what the ⇅ Toss button does (see TossButton). The
	// page can change it; what is set there is kept in DataDir and wins
	// over this until it is reset.
	TossButton TossButton `yaml:"toss_button"`

	// ScanCommand is run after a message is saved, for instance
	// ["motoss", "-c", "/etc/ftn/motoss.yaml", "scan"], so that it goes out
	// at once. Optional.
	ScanCommand []string `yaml:"scan_command"`

	// InitialPassword sets the password on first start, if none is set
	// yet (from the MOREAD_PASSWORD environment variable).
	InitialPassword string `yaml:"-"`

	// MainAddr is Address parsed (or the base's system address).
	MainAddr ftn.Addr `yaml:"-"`
	Path     string   `yaml:"-"`
}

// Mailer is momail's API.
type Mailer struct {
	// URL is where momail's API is (api_port in its config), e.g.
	// http://momail:8080 in Docker.
	URL string `yaml:"url"`
	// Token is momail's api_token.
	Token string `yaml:"token"`
}

// Flags are the semaphore files moread creates and watches.
type Flags struct {
	// Poke is created (or touched) to ask for the tosser to run: on
	// logout, from the Toss button, and after each save with PokeOnSave.
	// The scheduler that runs the tosser removes it.
	Poke       string `yaml:"poke"`
	PokeOnSave bool   `yaml:"poke_on_save"`
	// NewMail is watched: when it appears, moread refreshes the open pages
	// and removes it (or, with KeepNewMail, only notes its time).
	NewMail     string `yaml:"new_mail"`
	KeepNewMail bool   `yaml:"keep_new_mail"`
}

// Load reads and checks the configuration file.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if IsNode(data) {
		if data, err = FromNode(data, path); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	c := &Config{}
	if err := yaml.Unmarshal(data, c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	c.Path = path
	dir := filepath.Dir(path)
	abs := func(p string) string {
		if p == "" || filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(dir, p)
	}
	c.MessageBase = abs(c.MessageBase)
	c.NodelistIndex = abs(c.NodelistIndex)
	c.Template = abs(c.Template)
	c.Flags.Poke = abs(c.Flags.Poke)
	c.Flags.NewMail = abs(c.Flags.NewMail)
	if c.DataDir == "" && c.MessageBase != "" {
		c.DataDir = filepath.Dir(c.MessageBase)
	}
	c.DataDir = abs(c.DataDir)
	switch c.SearchIndex {
	case "off":
	case "":
		c.SearchIndex = filepath.Join(c.DataDir, "moread-search.sqlite")
	default:
		c.SearchIndex = abs(c.SearchIndex)
	}

	if c.Listen == "" {
		c.Listen = "127.0.0.1:8090"
	}
	if c.Reader == "" {
		c.Reader = c.Name
	}
	if c.Charset == "" {
		c.Charset = "CP866"
	}
	if c.QuoteMargin == nil {
		m := 72
		c.QuoteMargin = &m
	}
	if c.SessionDays <= 0 {
		c.SessionDays = 30
	}

	var errs []error
	if c.MessageBase == "" {
		errs = append(errs, errors.New("message_base is required"))
	}
	if c.Name == "" {
		errs = append(errs, errors.New("name is required"))
	}
	if !charset.Known(c.Charset) {
		errs = append(errs, fmt.Errorf("charset %q is not known", c.Charset))
	}
	if c.Address != "" {
		if c.MainAddr, err = ftn.ParseAddr(c.Address); err != nil {
			errs = append(errs, err)
		}
	}
	c.TossButton = c.TossButton.WithDefaults()
	if err := c.TossButton.Check(c.Mailer.URL != ""); err != nil {
		errs = append(errs, fmt.Errorf("toss_button: %w", err))
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("%s: %w", path, errors.Join(errs...))
	}
	return c, nil
}
