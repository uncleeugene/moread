package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"gopkg.in/yaml.v3"
)

// The node configuration (docs/node-config-spec.md in motoss): one file
// that momail, motoss, moread and avocado read. moread reads node, paths, the
// mailer's API settings and the reader section, turned into its own
// layout, which is then loaded as its own file is.

var nodeSections = map[string]bool{"node": true, "paths": true, "links": true, "mailer": true, "tosser": true, "reader": true, "bbs": true}

// IsNode reports whether data is a node configuration: a top-level "node".
func IsNode(data []byte) bool {
	var doc yaml.Node
	if yaml.Unmarshal(data, &doc) != nil || len(doc.Content) == 0 {
		return false
	}
	return valueOf(doc.Content[0], "node") != nil
}

// FromNode turns a node configuration, read from path, into moread's own
// configuration.
func FromNode(data []byte, path string) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("not a node configuration")
	}
	root := doc.Content[0]
	for i := 0; i+1 < len(root.Content); i += 2 {
		if k := root.Content[i].Value; !nodeSections[k] {
			return nil, fmt.Errorf("line %d: unknown section %q (node, paths, links, mailer, tosser, reader, bbs)", root.Content[i].Line, k)
		}
	}
	node := valueOf(root, "node")
	if node == nil || node.Kind != yaml.MappingNode {
		return nil, errors.New("node: not a mapping")
	}
	paths, mailer, reader := valueOf(root, "paths"), valueOf(root, "mailer"), valueOf(root, "reader")
	if reader != nil && reader.Kind != yaml.MappingNode {
		return nil, errors.New("reader: not a mapping")
	}
	dir := filepath.Dir(path)
	pathOf := func(key string) string {
		if v := valueOf(paths, key); v != nil && v.Value != "" {
			if filepath.IsAbs(v.Value) {
				return v.Value
			}
			return filepath.Join(dir, v.Value)
		}
		return ""
	}

	out := &yaml.Node{Kind: yaml.MappingNode}
	if p := pathOf("message_base"); p != "" {
		setKey(out, "message_base", scalar(p))
	}
	if p := pathOf("nodelist_dir"); p != "" {
		setKey(out, "nodelist_index", scalar(filepath.Join(p, "nodelist.sqlite")))
	}
	if v := valueOf(node, "sysop"); v != nil {
		setKey(out, "name", v)
	}
	if as := valueOf(node, "addresses"); as != nil && as.Kind == yaml.SequenceNode && len(as.Content) > 0 {
		setKey(out, "address", as.Content[0])
	}
	flags := &yaml.Node{Kind: yaml.MappingNode}
	if p := pathOf("flags"); p != "" {
		setKey(flags, "poke", scalar(filepath.Join(p, "moread.poke")))
	}
	// The mailer's API, as momail serves it, when it serves one.
	ml := &yaml.Node{Kind: yaml.MappingNode}
	if port := valueOf(mailer, "api_port"); port != nil && port.Value != "" && port.Value != "0" {
		setKey(ml, "url", scalar("http://127.0.0.1:"+port.Value))
		if tok := valueOf(mailer, "api_token"); tok != nil {
			setKey(ml, "token", tok)
		}
	}

	// The reader section wins, key by key; in flags and mailer too, so that
	// reader.mailer.url alone (Docker: the mailer's service name) keeps the
	// token.
	if reader != nil {
		for i := 0; i+1 < len(reader.Content); i += 2 {
			k, v := reader.Content[i].Value, reader.Content[i+1]
			switch k {
			case "flags":
				mergeInto(flags, v)
			case "mailer":
				mergeInto(ml, v)
			default:
				setKey(out, k, v)
			}
		}
	}
	if len(flags.Content) > 0 {
		setKey(out, "flags", flags)
	}
	if len(ml.Content) > 0 {
		setKey(out, "mailer", ml)
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func valueOf(m *yaml.Node, key string) *yaml.Node {
	if m == nil {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func scalar(v string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Value: v} }

func setKey(m *yaml.Node, key string, v *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = v
			return
		}
	}
	m.Content = append(m.Content, scalar(key), v)
}

func mergeInto(dst, src *yaml.Node) {
	if src == nil || src.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(src.Content); i += 2 {
		setKey(dst, src.Content[i].Value, src.Content[i+1])
	}
}

// Find says which configuration file to use when none is given with -c:
// MOREAD_CONFIG, FTN_CONFIG, moread.yaml in the current directory, then
// the node configuration in the user's and the system's configuration
// folder.
func Find() (string, error) {
	for _, env := range []string{"MOREAD_CONFIG", "FTN_CONFIG"} {
		if p := os.Getenv(env); p != "" {
			return p, nil
		}
	}
	for _, p := range append([]string{"moread.yaml"}, NodePlaces()...) {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("no configuration: give one with -c, or create moread.yaml here or %s", NodePlaces()[0])
}

// NodePlaces are where the node configuration is looked for.
func NodePlaces() []string {
	var out []string
	if runtime.GOOS == "windows" {
		if d := os.Getenv("APPDATA"); d != "" {
			out = append(out, filepath.Join(d, "ftn", "node.yaml"))
		}
		return out
	}
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		out = append(out, filepath.Join(d, "ftn", "node.yaml"))
	} else if home, err := os.UserHomeDir(); err == nil {
		out = append(out, filepath.Join(home, ".config", "ftn", "node.yaml"))
	}
	return append(out, "/etc/ftn/node.yaml")
}
