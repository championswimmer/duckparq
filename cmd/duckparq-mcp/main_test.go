package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestLoadConfig(t *testing.T) {
	cfg, ver, err := loadConfig(nil, env(map[string]string{"DUCKPARQ_URL": "https://dp.example.com/x", "DUCKPARQ_AGENT_KEY": " dpqa_k \n"}), io.Discard)
	if err != nil || ver || cfg.baseURL != "https://dp.example.com/x" || cfg.token != "dpqa_k" {
		t.Fatalf("cfg=%+v ver=%v err=%v", cfg, ver, err)
	}
	if _, ver, err := loadConfig([]string{"--version"}, env(nil), io.Discard); err != nil || !ver {
		t.Fatalf("--version: ver=%v err=%v", ver, err)
	}
	// --url overrides the environment; --token-file reads the key from disk.
	f := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(f, []byte("dpqa_file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _, err = loadConfig([]string{"--url", "http://localhost:8080", "--token-file", f}, env(map[string]string{"DUCKPARQ_URL": "https://other", "DUCKPARQ_AGENT_KEY": "env"}), io.Discard)
	if err != nil || cfg.baseURL != "http://localhost:8080" || cfg.token != "dpqa_file" {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}
	for name, c := range map[string]struct {
		args []string
		env  map[string]string
		want string
	}{
		"no url":       {nil, map[string]string{"DUCKPARQ_AGENT_KEY": "k"}, "DUCKPARQ_URL"},
		"bad url":      {nil, map[string]string{"DUCKPARQ_URL": "ftp://x", "DUCKPARQ_AGENT_KEY": "k"}, "not a valid"},
		"no key":       {nil, map[string]string{"DUCKPARQ_URL": "http://x"}, "DUCKPARQ_AGENT_KEY"},
		"missing file": {[]string{"--token-file", "/nonexistent/key"}, map[string]string{"DUCKPARQ_URL": "http://x"}, "token-file"},
	} {
		if _, _, err := loadConfig(c.args, env(c.env), io.Discard); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", name, err, c.want)
		}
	}
	// There is deliberately no flag that takes the key itself.
	if _, _, err := loadConfig([]string{"--token", "dpqa_x"}, env(nil), io.Discard); err == nil {
		t.Error("--token must not exist")
	}
}
