// moread is a web reader and editor for the FidoNet message base of the
// motoss tosser.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/uncleeugene/ftnkit/charset"
	"github.com/uncleeugene/ftnkit/compose"
	"github.com/uncleeugene/moread/config"
	"github.com/uncleeugene/moread/search"
	"github.com/uncleeugene/moread/store"
	"github.com/uncleeugene/moread/web"
)

// Version is set at build time with -ldflags "-X main.Version=...".
var Version = "0.6.4"

func usage() {
	fmt.Fprintf(os.Stderr, `moread %s: a web reader and editor for the motoss message base

Usage:
  moread [-c moread.yaml]          run the web server
  moread passwd                    make a password_hash for the configuration
  moread version
`, Version)
}

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "passwd":
			if err := passwd(); err != nil {
				fmt.Fprintln(os.Stderr, "moread:", err)
				os.Exit(1)
			}
			return
		case "version", "--version", "-v":
			fmt.Println("moread", Version)
			return
		case "help", "-h", "--help":
			usage()
			return
		}
	}
	fs := flag.NewFlagSet("moread", flag.ExitOnError)
	fs.Usage = usage
	cfgPath := fs.String("c", "", "configuration file (default: $MOREAD_CONFIG, $FTN_CONFIG, ./moread.yaml, ~/.config/ftn/node.yaml, /etc/ftn/node.yaml)")
	fs.Parse(os.Args[1:])
	if *cfgPath == "" {
		p, err := config.Find()
		if err != nil {
			log.Fatalf("moread: %v", err)
		}
		*cfgPath = p
	}
	if err := serve(*cfgPath); err != nil {
		log.Fatalf("moread: %v", err)
	}
}

func serve(cfgPath string) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	tpl, err := compose.LoadTemplate(cfg.Template)
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.MessageBase, cfg.NodelistIndex, cfg.Reader)
	if err != nil {
		return err
	}
	defer st.Close()

	// Search uses the tosser's index when the base has one (motoss with
	// search_index: true), else moread's own, unless that is turned off.
	dec := func(b []byte, msgCS, areaCS string) string {
		name := msgCS
		if name == "" {
			name = areaCS
		}
		return charset.Decode(b, name, cfg.Charset)
	}
	ownIndex := cfg.SearchIndex
	if ownIndex == "off" {
		ownIndex = ""
	}
	idx := search.NewAuto(st, dec, cfg.Charset, ownIndex)
	defer idx.Close()

	cfg.InitialPassword = os.Getenv("MOREAD_PASSWORD")
	app, err := web.New(cfg, st, idx, tpl, Version)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           app.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if idx != nil {
		go idx.Run(ctx.Done())
	}
	go app.Run(ctx)
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	log.Printf("moread %s: %s for %s, listening on http://%s", Version, cfg.MessageBase, cfg.Name, cfg.Listen)
	log.Printf("configuration: %s", cfgPath)
	if code := app.SetupCode(); code != "" {
		host := cfg.Listen
		if strings.HasPrefix(host, "0.0.0.0:") || strings.HasPrefix(host, ":") {
			host = "<this host>" + host[strings.LastIndex(host, ":"):]
		}
		log.Printf("")
		log.Printf("  First start: no password is set yet.")
		log.Printf("  Open http://%s/ and enter this setup code to choose one:", host)
		log.Printf("")
		log.Printf("      %s", code)
		log.Printf("")
		log.Printf("  (Or set MOREAD_PASSWORD, or password_hash in moread.yaml.)")
		log.Printf("")
	}
	if !st.HasNodelist() {
		log.Printf("no nodelist index: address lookup is off")
	}
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// passwd reads a password (twice, without echo on a terminal) and prints
// its hash.
func passwd() error {
	read := func(prompt string) (string, error) {
		if term.IsTerminal(int(os.Stdin.Fd())) {
			fmt.Fprint(os.Stderr, prompt)
			b, err := term.ReadPassword(int(os.Stdin.Fd()))
			fmt.Fprintln(os.Stderr)
			return string(b), err
		}
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return "", err
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	pw, err := read("Password: ")
	if err != nil {
		return err
	}
	if len(pw) < 8 {
		return errors.New("use at least 8 characters")
	}
	if term.IsTerminal(int(os.Stdin.Fd())) {
		again, err := read("Again: ")
		if err != nil {
			return err
		}
		if again != pw {
			return errors.New("the passwords differ")
		}
	}
	h, err := web.HashPassword(pw)
	if err != nil {
		return err
	}
	fmt.Printf("password_hash: '%s'\n", h)
	return nil
}
