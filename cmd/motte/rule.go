package main

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/cel-go/cel"
)

type rule struct {
	name, action string
	grace        time.Duration
	hash         [32]byte
	program      cel.Program
	requests     bool
	ended        bool
	availability bool
	completed    bool
}

func compile(configs []ruleConfig, defaultGrace time.Duration) (map[string][]rule, error) {
	if len(configs) == 0 {
		return nil, fmt.Errorf("no rules configured")
	}
	stringsType := cel.ListType(cel.StringType)
	env, err := cel.NewEnv(
		cel.Variable("title", cel.StringType), cel.Variable("guid", cel.StringType),
		cel.Variable("age", cel.DurationType), cel.Variable("size_bytes", cel.IntType), cel.Variable("monitored", cel.BoolType),
		cel.Variable("plays", cel.IntType), cel.Variable("idle", cel.DurationType), cel.Variable("watched_idle", cel.DurationType),
		cel.Variable("viewers", stringsType), cel.Variable("watched_by", stringsType),
		cel.Variable("requesters", stringsType), cel.Variable("request_age", cel.DurationType),
		cel.Variable("available_age", cel.DurationType), cel.Variable("has_availability", cel.BoolType))
	if err != nil {
		return nil, err
	}

	showEnv, err := env.Extend(cel.Variable("ended", cel.BoolType), cel.Variable("completed_by", stringsType))
	if err != nil {
		return nil, err
	}

	// Keep execution order stable when a rule moves between files.
	slices.SortFunc(configs, func(a, b ruleConfig) int { return cmp.Compare(a.Name, b.Name) })
	groups := map[string][]rule{}
	for n, cfg := range configs {
		name, kind, action := cfg.Name, cfg.Scope, cfg.Action
		if strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("%s: rule name is required", cfg.source)
		}
		if n > 0 && name == configs[n-1].Name {
			return nil, fmt.Errorf("duplicate rule name %q in %s and %s", name, configs[n-1].source, cfg.source)
		}
		if kind != "movie" && kind != "show" && kind != "episode" {
			return nil, fmt.Errorf("%s: %q: invalid scope %q", cfg.source, name, kind)
		}
		valid := action == "webhook" ||
			action == "delete" && (kind == "movie" || kind == "show") ||
			action == "delete-file" && (kind == "movie" || kind == "episode")
		if !valid {
			return nil, fmt.Errorf("%s: %q: invalid action %q for %s", cfg.source, name, action, kind)
		}

		grace := defaultGrace
		if cfg.Grace != nil {
			grace, err = parseGrace(*cfg.Grace)
			if err != nil {
				return nil, fmt.Errorf("%s: %q: %w", cfg.source, name, err)
			}
		}

		ruleEnv := env
		if kind == "show" {
			ruleEnv = showEnv
		}
		ast, issues := ruleEnv.Compile(cfg.When)
		if issues.Err() != nil {
			return nil, fmt.Errorf("%s: %q: when: %w", cfg.source, name, issues.Err())
		}
		if !ast.OutputType().IsExactType(cel.BoolType) {
			return nil, fmt.Errorf("%s: %q: when must return bool", cfg.source, name)
		}
		if cfg.Enabled != nil && !*cfg.Enabled {
			continue
		}
		prg, err := ruleEnv.Program(ast, cel.CostLimit(100000))
		if err != nil {
			return nil, err
		}

		// An action change must not inherit another action's grace timer or receipt.
		r := rule{name: name, action: action, grace: grace, hash: sha256.Sum256([]byte(action + "\x00" + cfg.When)), program: prg}
		for _, ref := range ast.NativeRep().ReferenceMap() {
			if ref.Name == "available_age" || ref.Name == "has_availability" {
				r.availability = true
			}
			if ref.Name == "completed_by" {
				r.completed = true
			}
			if ref.Name == "ended" {
				r.ended = true
			}
			if ref.Name == "requesters" || ref.Name == "request_age" {
				r.requests = true
			}
		}
		groups[kind] = append(groups[kind], r)
	}
	return groups, nil
}

func (i item) facts(now time.Time, plays []play) map[string]any {
	viewers, watched := map[string]bool{}, map[string]bool{}
	var last, lastWatched time.Time
	for _, p := range plays {
		viewers[p.viewer] = true
		if p.watched {
			watched[p.viewer] = true
			if p.stopped.After(lastWatched) {
				lastWatched = p.stopped
			}
		}
		if p.stopped.After(last) {
			last = p.stopped
		}
	}
	if last.IsZero() {
		last = i.added
	}
	var watchedIdle time.Duration
	if !lastWatched.IsZero() {
		watchedIdle = now.Sub(lastWatched)
	}
	facts := map[string]any{"title": i.title, "guid": i.guid(), "age": now.Sub(i.added), "size_bytes": i.size, "monitored": i.monitored,
		"plays": int64(len(plays)), "idle": now.Sub(last), "watched_idle": watchedIdle, "viewers": slices.Sorted(maps.Keys(viewers)), "watched_by": slices.Sorted(maps.Keys(watched))}
	if i.ended != nil {
		facts["ended"] = *i.ended
	}
	return facts
}
