package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const nodeYAML = `
node:
  name: Jazz Station
  sysop: Eugene Erokhin
  addresses: [2:5083/85, 2:5083/85.1]
paths:
  secure_inbound: /srv/ftn/inbound
  outbound: /srv/ftn/outbound
  message_base: mail/msgbase.sqlite
  nodelist_dir: /srv/ftn/nodelist
  flags: /srv/ftn/flags
links:
  - address: 2:5083/444
    password: secret
    mailer: {host: fido.example.org}
mailer:
  api_port: 8080
  api_token: momail-token
tosser:
  areas: []
reader:
  listen: 0.0.0.0:8090
  origin: Jazz Station, Almaty
  template: tpl/golded.tpl
`

func writeNode(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "node.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadNode(t *testing.T) {
	p := writeNode(t, nodeYAML)
	dir := filepath.Dir(p)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	checks := map[string][2]string{
		"message_base":   {c.MessageBase, filepath.Join(dir, "mail/msgbase.sqlite")},
		"nodelist_index": {c.NodelistIndex, "/srv/ftn/nodelist/nodelist.sqlite"},
		"name":           {c.Name, "Eugene Erokhin"},
		"address":        {c.MainAddr.String(), "2:5083/85"},
		"flags.poke":     {c.Flags.Poke, "/srv/ftn/flags/moread.poke"},
		"mailer.url":     {c.Mailer.URL, "http://127.0.0.1:8080"},
		"mailer.token":   {c.Mailer.Token, "momail-token"},
		"listen":         {c.Listen, "0.0.0.0:8090"},
		"template":       {c.Template, filepath.Join(dir, "tpl/golded.tpl")},
		"data_dir":       {c.DataDir, filepath.Join(dir, "mail")},
	}
	for k, v := range checks {
		if v[0] != v[1] {
			t.Errorf("%s = %q, want %q", k, v[0], v[1])
		}
	}
}

func TestNodeReaderOverrides(t *testing.T) {
	// In Docker the mailer is another service: its name alone, the token
	// still from the mailer section. reader.flags adds to the poke flag.
	body := nodeYAML + "  name: Евгений\n  mailer: {url: \"http://momail:8080\"}\n  flags: {new_mail: /srv/ftn/flags/newmail}\n"
	c, err := Load(writeNode(t, body))
	if err != nil {
		t.Fatal(err)
	}
	if c.Name != "Евгений" || c.Mailer.URL != "http://momail:8080" || c.Mailer.Token != "momail-token" {
		t.Errorf("overrides: name %q mailer %+v", c.Name, c.Mailer)
	}
	if c.Flags.Poke != "/srv/ftn/flags/moread.poke" || c.Flags.NewMail != "/srv/ftn/flags/newmail" {
		t.Errorf("flags: %+v", c.Flags)
	}
	// A mailer without an API: no mailer for moread.
	c, err = Load(writeNode(t, strings.Replace(nodeYAML, "  api_port: 8080\n", "", 1)))
	if err != nil || c.Mailer.URL != "" {
		t.Errorf("mailer without api_port: %v %+v", err, c.Mailer)
	}
	// avocado's section is accepted and changes nothing for moread.
	np := writeNode(t, nodeYAML)
	plain, _ := Load(np)
	os.WriteFile(np, []byte(nodeYAML+"bbs:\n  telnet_listen: \":2323\"\n  levels: {10: {minutes_per_day: 60}}\n"), 0o600)
	withBBS, err := Load(np)
	if err != nil || !reflect.DeepEqual(plain, withBBS) {
		t.Errorf("bbs: %v\n%+v\n%+v", err, plain, withBBS)
	}
	if _, err := Load(writeNode(t, nodeYAML+"readr: {}\n")); err == nil || !strings.Contains(err.Error(), `unknown section "readr"`) {
		t.Errorf("unknown section: %v", err)
	}
}

func TestFind(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	os.MkdirAll(filepath.Join(home, ".config", "ftn"), 0o755)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("MOREAD_CONFIG", "")
	t.Setenv("FTN_CONFIG", "")
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	os.Chdir(dir)
	if _, err := Find(); err == nil {
		t.Error("found a configuration where there is none")
	}
	node := filepath.Join(home, ".config", "ftn", "node.yaml")
	os.WriteFile(node, []byte("node: {}\n"), 0o600)
	if p, _ := Find(); p != node {
		t.Errorf("node configuration: %q", p)
	}
	os.WriteFile("moread.yaml", []byte("name: x\n"), 0o600)
	if p, _ := Find(); p != "moread.yaml" {
		t.Errorf("own file: %q", p)
	}
	t.Setenv("FTN_CONFIG", "/etc/ftn/a.yaml")
	if p, _ := Find(); p != "/etc/ftn/a.yaml" {
		t.Errorf("FTN_CONFIG: %q", p)
	}
	t.Setenv("MOREAD_CONFIG", "/srv/moread.yaml")
	if p, _ := Find(); p != "/srv/moread.yaml" {
		t.Errorf("MOREAD_CONFIG: %q", p)
	}
}
