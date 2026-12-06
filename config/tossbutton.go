package config

import (
	"errors"
	"fmt"
	"strings"

	"github.com/uncleeugene/motoss/ftn"
)

// TossButton is what the ⇅ Toss button on the page does: its label and the
// steps it takes, in order. The default is one step, "toss": the mailer's
// tosser job (or the poke flag without a mailer). Logging out and saving
// with poke_on_save always toss, whatever the button does.
type TossButton struct {
	// Label is the button's text. Default: "⇅ Toss".
	Label string `yaml:"label" json:"label"`
	// Do are the steps (see Step). Default: ["toss"].
	Do []string `yaml:"do" json:"do"`
}

// DefaultTossButton is the button when nothing sets it.
var DefaultTossButton = TossButton{Label: "⇅ Toss", Do: []string{"toss"}}

// Step is one step of the Toss button:
//
//	toss                         the tosser: the mailer's "toss" job, or the poke flag
//	run JOB                      one of the mailer's jobs
//	call ADDRESS                 call a system now
//	poll ADDRESS [FLAVOR]        put a poll for it in the outbound (crash, normal,
//	                             direct, hold; default crash)
//	scan                         make the mailer look at its outbound now
//
// All but "toss" need the mailer's API (mailer.url).
type Step struct {
	Verb    string
	Job     string
	Address string
	Flavor  string
}

func (s Step) String() string {
	switch s.Verb {
	case "run":
		return "run " + s.Job
	case "call":
		return "call " + s.Address
	case "poll":
		return "poll " + s.Address + " " + s.Flavor
	}
	return s.Verb
}

// NeedsMailer reports whether the step needs the mailer's API.
func (s Step) NeedsMailer() bool { return s.Verb != "toss" }

// ParseStep reads one step.
func ParseStep(text string) (Step, error) {
	f := strings.Fields(text)
	if len(f) == 0 {
		return Step{}, errors.New("an empty step")
	}
	s := Step{Verb: strings.ToLower(f[0])}
	args := f[1:]
	want := func(min, max int) error {
		if len(args) < min || len(args) > max {
			return fmt.Errorf("%q: %s takes %s", text, s.Verb, map[string]string{
				"toss": "nothing", "scan": "nothing", "run": "a job's name",
				"call": "an address", "poll": "an address and maybe a flavor",
			}[s.Verb])
		}
		return nil
	}
	addr := func() error {
		a, err := ftn.ParseAddr(args[0])
		if err != nil {
			return fmt.Errorf("%q: %v", text, err)
		}
		s.Address = a.String()
		return nil
	}
	switch s.Verb {
	case "toss", "scan":
		return s, want(0, 0)
	case "run":
		if err := want(1, 1); err != nil {
			return s, err
		}
		s.Job = args[0]
	case "call":
		if err := want(1, 1); err != nil {
			return s, err
		}
		return s, addr()
	case "poll":
		if err := want(1, 2); err != nil {
			return s, err
		}
		s.Flavor = "crash"
		if len(args) == 2 {
			s.Flavor = strings.ToLower(args[1])
			switch s.Flavor {
			case "crash", "normal", "direct", "hold":
			default:
				return s, fmt.Errorf("%q: the flavor is crash, normal, direct or hold", text)
			}
		}
		return s, addr()
	default:
		return s, fmt.Errorf("%q: a step is toss, run JOB, call ADDRESS, poll ADDRESS [FLAVOR] or scan", text)
	}
	return s, nil
}

// Steps reads the button's steps, with the defaults filled in.
func (b TossButton) Steps() ([]Step, error) {
	var steps []Step
	var errs []error
	for _, t := range b.Do {
		s, err := ParseStep(t)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		steps = append(steps, s)
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	if len(steps) == 0 {
		return nil, errors.New("the button has no steps")
	}
	return steps, nil
}

// Check reads the steps and makes sure the ones that need the mailer
// have one.
func (b TossButton) Check(haveMailer bool) error {
	steps, err := b.Steps()
	if err != nil {
		return err
	}
	if !haveMailer {
		for _, s := range steps {
			if s.NeedsMailer() {
				return fmt.Errorf("%q needs the mailer's API (mailer.url)", s.String())
			}
		}
	}
	return nil
}

// WithDefaults fills in a missing label and steps.
func (b TossButton) WithDefaults() TossButton {
	if strings.TrimSpace(b.Label) == "" {
		b.Label = DefaultTossButton.Label
	}
	if len(b.Do) == 0 {
		b.Do = append([]string(nil), DefaultTossButton.Do...)
	}
	return b
}
