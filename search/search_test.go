package search

import (
	"reflect"
	"testing"
)

func TestParse(t *testing.T) {
	for q, want := range map[string]string{
		"binkp":                `"binkp"*`,
		"Привет  мир":          `"привет"* AND "мир"*`,
		`"cram md5" qico`:      `"cram md5" AND "qico"*`,
		"from:Ivan subj:hello": `from_name : "ivan"* AND subject : "hello"*`,
		`to:"Eugene Erokhin"`:  `to_name : "eugene erokhin"`,
		"CRAM-MD5":             `"cram md5"*`,
		// Operators and quotes typed by the user stay inside quoted phrases.
		`a"b OR NEAR(x)`:   `"a b"* AND "or"* AND "near x"*`,
		"http://x.org/a?b": `"http x org a b"*`,
		"unknown:word":     `"unknown word"*`,
		"***":              ``,
	} {
		got, _ := Parse(q)
		if got != want {
			t.Errorf("Parse(%q) = %q, want %q", q, got, want)
		}
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"Пpивет HОВОСТИ": "Привет НОВОСТИ",
		"Hello php":      "Hello php",
		"pH мир":         "pH мир",
	} {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
	_, words := Parse("from:Пpивет")
	if !reflect.DeepEqual(words, []string{"привет"}) {
		t.Errorf("words: %q", words)
	}
}
