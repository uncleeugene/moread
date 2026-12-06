package config

import (
	"strings"
	"testing"
)

func TestParseStep(t *testing.T) {
	good := map[string]string{
		"toss":                    "toss",
		"  SCAN ":                 "scan",
		"run backup":              "run backup",
		"call 2:5083/444":         "call 2:5083/444",
		"poll 2:5083/444":         "poll 2:5083/444 crash",
		"poll 2:5083/444.1 Hold":  "poll 2:5083/444.1 hold",
		"poll 2:5083/444 normal ": "poll 2:5083/444 normal",
	}
	for in, want := range good {
		s, err := ParseStep(in)
		if err != nil || s.String() != want {
			t.Errorf("%q: %q, %v", in, s.String(), err)
		}
	}
	for _, in := range []string{"", "toss now", "run", "call", "call nowhere", "poll 2:5083/444 fast", "dance"} {
		if _, err := ParseStep(in); err == nil {
			t.Errorf("%q: no error", in)
		}
	}
}

func TestTossButtonCheck(t *testing.T) {
	b := TossButton{}.WithDefaults()
	if b.Label != DefaultTossButton.Label || b.Check(false) != nil {
		t.Errorf("default: %+v %v", b, b.Check(false))
	}
	b.Do = []string{"toss", "call 2:5083/444"}
	if err := b.Check(false); err == nil || !strings.Contains(err.Error(), "mailer") {
		t.Errorf("a mailer step without a mailer: %v", err)
	}
	if err := b.Check(true); err != nil {
		t.Errorf("with a mailer: %v", err)
	}
}
