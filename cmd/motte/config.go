package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

type config struct {
	MiruURL      string       `toml:"miru_url"`
	MiruAPIKey   string       `toml:"miru_api_key"`
	RadarrURL    string       `toml:"radarr_url"`
	RadarrAPIKey string       `toml:"radarr_api_key"`
	SonarrURL    string       `toml:"sonarr_url"`
	SonarrAPIKey string       `toml:"sonarr_api_key"`
	WebhookURL   string       `toml:"webhook_url"`
	WebhookToken string       `toml:"webhook_token"`
	LogLevel     string       `toml:"log_level"`
	Listen       string       `toml:"listen"`
	Interval     string       `toml:"interval"`
	Grace        string       `toml:"grace"`
	StateFile    string       `toml:"state_file"`
	DryRun       bool         `toml:"dry_run"`
	RulesDir     string       `toml:"rules_dir"`
	Rules        []ruleConfig `toml:"rules"`
}

type ruleConfig struct {
	Name    string  `toml:"name" json:"name"`
	Scope   string  `toml:"scope" json:"scope"`
	Action  string  `toml:"action" json:"action"`
	When    string  `toml:"when" json:"when"`
	Enabled *bool   `toml:"enabled" json:"enabled"`
	Grace   *string `toml:"grace" json:"grace"`
	source  string
}

type service struct {
	miru, radarr, sonarr, webhook api
	listen, stateFile             string
	logLevel                      slog.Level
	interval, grace               time.Duration
	dryRun                        bool
	rules                         map[string][]rule
}

func readTOML(path string, dst any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := toml.NewDecoder(f).DisallowUnknownFields().Decode(dst); err != nil {
		var unknown *toml.StrictMissingError
		if errors.As(err, &unknown) && len(unknown.Errors) > 0 {
			field := unknown.Errors[0]
			line, _ := field.Position()
			return fmt.Errorf("%s:%d: unknown field %q", path, line, strings.Join(field.Key(), "."))
		}
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func (c config) ruleConfigs(source string) ([]ruleConfig, error) {
	if v, ok := os.LookupEnv("MOTTE_RULES"); ok {
		source = "MOTTE_RULES"
		dec := json.NewDecoder(strings.NewReader(v))
		dec.DisallowUnknownFields()
		c.Rules = nil
		if err := dec.Decode(&c.Rules); err != nil {
			return nil, fmt.Errorf("MOTTE_RULES: %w", err)
		}
		if c.Rules == nil || dec.Decode(new(any)) != io.EOF {
			return nil, errors.New("MOTTE_RULES must be a JSON array of rules")
		}
	}
	if c.Rules != nil {
		for n := range c.Rules {
			c.Rules[n].source = source
		}
		return c.Rules, nil
	}

	entries, err := os.ReadDir(c.RulesDir)
	if err != nil {
		return nil, err
	}
	var rules []ruleConfig
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		if strings.HasSuffix(name, ".cel") {
			return nil, fmt.Errorf("%s: migrate standalone CEL to [[rules]] in a .toml file", name)
		}
		if !strings.HasSuffix(name, ".toml") {
			continue
		}
		path := filepath.Join(c.RulesDir, name)
		var file struct {
			Rules []ruleConfig `toml:"rules"`
		}
		if err := readTOML(path, &file); err != nil {
			return nil, err
		}
		if len(file.Rules) == 0 {
			return nil, fmt.Errorf("%s: expected at least one [[rules]] table", path)
		}
		for _, r := range file.Rules {
			r.source = path
			rules = append(rules, r)
		}
	}
	return rules, nil
}

func parseGrace(value string) (time.Duration, error) {
	d, err := time.ParseDuration(value)
	if err != nil || d < 0 {
		return 0, errors.New("grace must be a nonnegative duration")
	}
	return d, nil
}

func load() (*service, error) {
	c := config{LogLevel: "info", Listen: ":8080", Interval: "6h", Grace: "720h", StateFile: "/var/lib/motte/state.json", DryRun: true, RulesDir: "/etc/motte/rules.d"}
	path, explicit := os.LookupEnv("MOTTE_CONFIG")
	if !explicit {
		path = "/etc/motte/motte.toml"
	}
	err := readTOML(path, &c)
	if err != nil && (explicit || !errors.Is(err, os.ErrNotExist)) {
		return nil, err
	}

	for name, dst := range map[string]*string{
		"MIRU_URL": &c.MiruURL, "MIRU_API_KEY": &c.MiruAPIKey, "RADARR_URL": &c.RadarrURL, "RADARR_API_KEY": &c.RadarrAPIKey,
		"SONARR_URL": &c.SonarrURL, "SONARR_API_KEY": &c.SonarrAPIKey, "WEBHOOK_URL": &c.WebhookURL, "WEBHOOK_TOKEN": &c.WebhookToken,
		"LOG_LEVEL": &c.LogLevel, "LISTEN": &c.Listen, "INTERVAL": &c.Interval, "GRACE": &c.Grace, "STATE_FILE": &c.StateFile, "RULES_DIR": &c.RulesDir,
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
	configs, err := c.ruleConfigs(path)
	if err != nil {
		return nil, err
	}
	s := &service{listen: c.Listen, stateFile: c.StateFile, dryRun: c.DryRun,
		miru: api{c.MiruURL, c.MiruAPIKey}, radarr: api{c.RadarrURL, c.RadarrAPIKey}, sonarr: api{c.SonarrURL, c.SonarrAPIKey}, webhook: api{c.WebhookURL, c.WebhookToken}}
	levels := map[string]slog.Level{"debug": slog.LevelDebug, "info": slog.LevelInfo, "warn": slog.LevelWarn, "error": slog.LevelError}
	var ok bool
	if s.logLevel, ok = levels[c.LogLevel]; !ok {
		return nil, fmt.Errorf("invalid log_level %q, expected debug, info, warn or error", c.LogLevel)
	}
	s.interval, err = time.ParseDuration(c.Interval)
	if err != nil || s.interval <= 0 {
		return nil, errors.New("interval must be a positive duration")
	}
	s.grace, err = parseGrace(c.Grace)
	if err != nil {
		return nil, err
	}
	s.rules, err = compile(configs, s.grace)
	if err != nil {
		return nil, err
	}
	if s.listen == "" || s.stateFile == "" {
		return nil, errors.New("listen and state_file cannot be empty")
	}

	required := map[string]*api{"miru": &s.miru}
	for kind, group := range s.rules {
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
