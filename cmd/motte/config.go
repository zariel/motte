package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

type config struct {
	MiruURL      string            `toml:"miru_url"`
	MiruAPIKey   string            `toml:"miru_api_key"`
	RadarrURL    string            `toml:"radarr_url"`
	RadarrAPIKey string            `toml:"radarr_api_key"`
	SonarrURL    string            `toml:"sonarr_url"`
	SonarrAPIKey string            `toml:"sonarr_api_key"`
	WebhookURL   string            `toml:"webhook_url"`
	WebhookToken string            `toml:"webhook_token"`
	Listen       string            `toml:"listen"`
	Interval     string            `toml:"interval"`
	Grace        string            `toml:"grace"`
	StateFile    string            `toml:"state_file"`
	DryRun       bool              `toml:"dry_run"`
	RulesDir     string            `toml:"rules_dir"`
	Rules        map[string]string `toml:"rules"`
}

type service struct {
	miru, radarr, sonarr, webhook api
	listen, stateFile             string
	interval, grace               time.Duration
	dryRun                        bool
	rules                         map[string][]rule
}

func load() (*service, error) {
	c := config{Listen: ":8080", Interval: "6h", Grace: "720h", StateFile: "/var/lib/motte/state.json", DryRun: true, RulesDir: "/etc/motte/rules.d"}
	path, explicit := os.LookupEnv("MOTTE_CONFIG")
	if !explicit {
		path = "/etc/motte/motte.toml"
	}
	f, err := os.Open(path)
	if err == nil {
		defer f.Close()
		if err := toml.NewDecoder(f).DisallowUnknownFields().Decode(&c); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	} else if explicit || !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	for name, dst := range map[string]*string{
		"MIRU_URL": &c.MiruURL, "MIRU_API_KEY": &c.MiruAPIKey, "RADARR_URL": &c.RadarrURL, "RADARR_API_KEY": &c.RadarrAPIKey,
		"SONARR_URL": &c.SonarrURL, "SONARR_API_KEY": &c.SonarrAPIKey, "WEBHOOK_URL": &c.WebhookURL, "WEBHOOK_TOKEN": &c.WebhookToken,
		"LISTEN": &c.Listen, "INTERVAL": &c.Interval, "GRACE": &c.Grace, "STATE_FILE": &c.StateFile, "RULES_DIR": &c.RulesDir,
	} {
		if value, ok := os.LookupEnv("MOTTE_" + name); ok {
			*dst = value
		}
	}
	if v, ok := os.LookupEnv("MOTTE_DRY_RUN"); ok {
		c.DryRun, err = strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("MOTTE_DRY_RUN: %w", err)
		}
	}
	if v, ok := os.LookupEnv("MOTTE_RULES"); ok {
		c.Rules = nil
		if err := json.Unmarshal([]byte(v), &c.Rules); err != nil || c.Rules == nil {
			return nil, errors.New("MOTTE_RULES must be a JSON object of CEL files")
		}
	}
	if c.Rules == nil {
		c.Rules = map[string]string{}
		entries, err := os.ReadDir(c.RulesDir)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".cel") && !strings.HasPrefix(e.Name(), ".") {
				data, err := os.ReadFile(filepath.Join(c.RulesDir, e.Name()))
				if err != nil {
					return nil, err
				}
				c.Rules[e.Name()] = string(data)
			}
		}
	}
	rules, err := compile(c.Rules)
	if err != nil {
		return nil, err
	}
	s := &service{listen: c.Listen, stateFile: c.StateFile, dryRun: c.DryRun, rules: rules,
		miru: api{c.MiruURL, c.MiruAPIKey}, radarr: api{c.RadarrURL, c.RadarrAPIKey}, sonarr: api{c.SonarrURL, c.SonarrAPIKey}, webhook: api{c.WebhookURL, c.WebhookToken}}
	s.interval, err = time.ParseDuration(c.Interval)
	if err != nil || s.interval <= 0 {
		return nil, errors.New("interval must be a positive duration")
	}
	s.grace, err = time.ParseDuration(c.Grace)
	if err != nil || s.grace < 0 {
		return nil, errors.New("grace must be a nonnegative duration")
	}
	if s.listen == "" || s.stateFile == "" {
		return nil, errors.New("listen and state_file cannot be empty")
	}

	required := map[string]*api{"miru": &s.miru}
	for kind, group := range rules {
		if kind == "movie" {
			required["radarr"] = &s.radarr
		} else {
			required["sonarr"] = &s.sonarr
		}
		for _, r := range group {
			if r.action == "webhook" {
				required["webhook"] = &s.webhook
			}
		}
	}
	for name, a := range required {
		u, err := url.Parse(a.url)
		if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
			return nil, fmt.Errorf("invalid or missing %s_url", name)
		}
		if name != "webhook" {
			if u.RawQuery != "" || u.ForceQuery || a.key == "" {
				return nil, fmt.Errorf("%s requires a base URL and API key", name)
			}
			a.url = strings.TrimRight(a.url, "/")
		}
	}
	return s, nil
}
