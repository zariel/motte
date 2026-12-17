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
	rulesDir := filepath.Join(dir, "rules.d")
	if err := os.Mkdir(rulesDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MOTTE_CONFIG", path)
	t.Setenv("MOTTE_RULES_DIR", rulesDir)
	return rulesDir
}

func writeRuleFile(t *testing.T, dir, name, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

const configBase = `miru_url = "https://miru.example"
miru_api_key = "key"
radarr_url = "https://radarr.example"
radarr_api_key = "key"
sonarr_url = "https://sonarr.example"
sonarr_api_key = "key"
`

func TestLoadMountedRulesAndEnvironment(t *testing.T) {
	dir := configEnvironment(t, configBase+"interval = \"1h\"\n")
	writeRuleFile(t, dir, "first.toml", `[[rules]]
name = "movie-old"
scope = "movie"
action = "delete"
when = 'title == "example"'
[[rules]]
name = "episode-old"
scope = "episode"
action = "delete-file"
when = "true"
`)
	writeRuleFile(t, dir, "second.toml", `[[rules]]
name = "show-old"
scope = "show"
action = "delete"
when = "true"
grace = "48h"
`)
	writeRuleFile(t, dir, ".hidden.toml", "invalid")
	writeRuleFile(t, dir, "ignored.txt", "invalid")
	t.Setenv("MOTTE_MIRU_URL", "https://env.example/")
	t.Setenv("MOTTE_MIRU_API_KEY", "env-key")
	t.Setenv("MOTTE_DRY_RUN", "false")
	s, err := load()
	if err != nil {
		t.Fatal(err)
	}
	if s.miru.url != "https://env.example" || s.miru.key != "env-key" || s.dryRun || s.interval != time.Hour || len(s.rules["movie"]) != 1 || len(s.rules["episode"]) != 1 || len(s.rules["show"]) != 1 {
		t.Fatalf("unexpected loaded configuration: %#v", s)
	}
	result, _, err := s.rules["movie"][0].program.Eval(map[string]any{"title": "example"})
	if err != nil || result.Value() != true {
		t.Fatalf("rule result %v, error %v", result, err)
	}
}

func TestLoadRulePrecedence(t *testing.T) {
	dir := configEnvironment(t, configBase+`[[rules]]
name = "inline"
scope = "movie"
action = "delete"
when = "false"
`)
	writeRuleFile(t, dir, "bad.toml", "invalid TOML")
	s, err := load()
	if err != nil || len(s.rules["movie"]) != 1 || s.rules["movie"][0].name != "inline" {
		t.Fatalf("inline precedence: %v %v", s, err)
	}
	t.Setenv("MOTTE_RULES", `[{"name":"environment","scope":"movie","action":"delete","when":"true"}]`)
	s, err = load()
	if err != nil || len(s.rules["movie"]) != 1 || s.rules["movie"][0].name != "environment" {
		t.Fatalf("environment precedence: %v %v", s, err)
	}
}

func TestDisabledRuleNeedsNoBackend(t *testing.T) {
	dir := configEnvironment(t, `miru_url = "https://miru.example"
miru_api_key = "key"
`)
	writeRuleFile(t, dir, "rules.toml", `[[rules]]
name = "disabled"
scope = "movie"
action = "webhook"
when = "true"
enabled = false
`)
	if _, err := load(); err != nil {
		t.Fatal(err)
	}
}

func TestDuplicateRuleNamesAcrossFiles(t *testing.T) {
	dir := configEnvironment(t, configBase)
	writeRuleFile(t, dir, "one.toml", `[[rules]]
name = "duplicate"
scope = "movie"
action = "delete"
when = "true"
`)
	writeRuleFile(t, dir, "two.toml", `[[rules]]
name = "duplicate"
scope = "show"
action = "delete"
when = "true"
`)
	if _, err := load(); err == nil {
		t.Fatal("accepted duplicate rule names")
	}
}

func TestLoadRejectsInvalidConfiguration(t *testing.T) {
	valid := `[{"name":"valid","scope":"movie","action":"delete","when":"true"}]`
	for _, tc := range []struct{ name, config, rules string }{
		{"unknown setting", "unknown = true\n", valid},
		{"invalid interval", "interval = \"0s\"\n", valid},
		{"negative grace", "grace = \"-1h\"\n", valid},
		{"episode deletion", "", `[{"name":"x","scope":"episode","action":"delete","when":"true"}]`},
		{"show file deletion", "", `[{"name":"x","scope":"show","action":"delete-file","when":"true"}]`},
		{"nonboolean expression", "", `[{"name":"x","scope":"movie","action":"delete","when":"42"}]`},
		{"invalid expression", "", `[{"name":"x","scope":"movie","action":"delete","when":"title +"}]`},
		{"blank name", "", `[{"name":" ","scope":"movie","action":"delete","when":"true"}]`},
		{"missing name", "", `[{"scope":"movie","action":"delete","when":"true"}]`},
		{"unknown scope", "", `[{"name":"x","scope":"other","action":"delete","when":"true"}]`},
		{"unknown action", "", `[{"name":"x","scope":"movie","action":"other","when":"true"}]`},
		{"invalid rule grace", "", `[{"name":"x","scope":"movie","action":"delete","when":"true","grace":"-1h"}]`},
		{"unknown rule field", "", `[{"name":"x","scope":"movie","action":"delete","when":"true","extra":true}]`},
		{"invalid rules JSON", "", `{}`},
		{"empty rules", "", `[]`},
		{"trailing rules", "", valid + valid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configEnvironment(t, configBase+tc.config)
			t.Setenv("MOTTE_RULES", tc.rules)
			if _, err := load(); err == nil {
				t.Fatal("accepted invalid configuration")
			}
		})
	}
}

func TestUnknownRuleFileField(t *testing.T) {
	dir := configEnvironment(t, configBase)
	writeRuleFile(t, dir, "rules.toml", `[[rules]]
name = "x"
scope = "movie"
action = "delete"
when = "true"
extra = true
`)
	if _, err := load(); err == nil || !strings.Contains(err.Error(), "rules.toml") || !strings.Contains(err.Error(), "extra") {
		t.Fatalf("expected the file and unknown field, got %v", err)
	}
}
