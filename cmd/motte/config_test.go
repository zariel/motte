package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func configEnvironment(t *testing.T, text string) string {
	t.Helper()
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(name, "MOTTE_") {
			t.Setenv(name, "")
			if err := os.Unsetenv(name); err != nil {
				t.Fatal(err)
			}
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "motte.toml")
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MOTTE_CONFIG", path)
	t.Setenv("MOTTE_RULES_DIR", dir)
	return dir
}

func TestLoadMountedRulesAndEnvironment(t *testing.T) {
	dir := configEnvironment(t, `miru_url = "https://toml.example"
miru_api_key = "toml-key"
radarr_url = "https://radarr.example"
radarr_api_key = "radarr-key"
interval = "1h"
`)
	if err := os.WriteFile(filepath.Join(dir, "movie.delete.cleanup.cel"), []byte(`title == "example"`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ignored.txt"), []byte(`bad`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MOTTE_MIRU_URL", "https://env.example/")
	t.Setenv("MOTTE_MIRU_API_KEY", "env-key")
	t.Setenv("MOTTE_DRY_RUN", "false")
	s, err := load()
	if err != nil {
		t.Fatal(err)
	}
	if s.miru.url != "https://env.example" || s.miru.key != "env-key" || s.dryRun || s.interval != time.Hour || len(s.rules["movie"]) != 1 {
		t.Fatalf("unexpected loaded configuration: %#v", s)
	}
	result, _, err := s.rules["movie"][0].program.Eval(map[string]any{"title": "example"})
	if err != nil || result.Value() != true {
		t.Fatalf("rule result %v, error %v", result, err)
	}
}

func TestLoadRulePrecedence(t *testing.T) {
	dir := configEnvironment(t, `miru_url = "https://miru.example"
miru_api_key = "key"
radarr_url = "https://radarr.example"
radarr_api_key = "key"
[rules]
"movie.delete.toml.cel" = "false"
`)
	if err := os.WriteFile(filepath.Join(dir, "movie.delete.file.cel"), []byte("invalid CEL"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := load()
	if err != nil || len(s.rules["movie"]) != 1 || s.rules["movie"][0].name != "movie.delete.toml.cel" {
		t.Fatalf("TOML precedence: %v %v", s, err)
	}
	t.Setenv("MOTTE_RULES", `{"movie.delete.env.cel":"true"}`)
	s, err = load()
	if err != nil || len(s.rules["movie"]) != 1 || s.rules["movie"][0].name != "movie.delete.env.cel" {
		t.Fatalf("environment precedence: %v %v", s, err)
	}
}

func TestLoadRejectsInvalidConfiguration(t *testing.T) {
	base := `miru_url = "https://miru.example"
miru_api_key = "key"
radarr_url = "https://radarr.example"
radarr_api_key = "key"
sonarr_url = "https://sonarr.example"
sonarr_api_key = "key"
`
	for _, tc := range []struct{ name, config, rules string }{
		{"unknown setting", "unknown = true\n", `{"movie.delete.x.cel":"true"}`},
		{"invalid interval", "interval = \"0s\"\n", `{"movie.delete.x.cel":"true"}`},
		{"negative grace", "grace = \"-1h\"\n", `{"movie.delete.x.cel":"true"}`},
		{"episode deletion", "", `{"episode.delete.x.cel":"true"}`},
		{"show file deletion", "", `{"show.delete-file.x.cel":"true"}`},
		{"nonboolean expression", "", `{"movie.delete.x.cel":"42"}`},
		{"invalid expression", "", `{"movie.delete.x.cel":"title +"}`},
		{"invalid rule filename", "", `{"other.cel":"true"}`},
		{"no rules", "", `{}`},
		{"invalid rules JSON", "", `[]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configEnvironment(t, base+tc.config)
			t.Setenv("MOTTE_RULES", tc.rules)
			if _, err := load(); err == nil {
				t.Fatal("accepted invalid configuration")
			}
		})
	}
}
