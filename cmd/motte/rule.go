package main

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"time"

	"github.com/google/cel-go/cel"
)

type rule struct {
	name, action string
	hash         [32]byte
	program      cel.Program
	requests     bool
}

var filename = regexp.MustCompile(`^(movie|show|episode)\.(delete|delete-file|webhook)\.([a-zA-Z0-9_-]+)\.cel$`)

func compile(files map[string]string) (map[string][]rule, error) {
	if len(files) == 0 {
		return nil, fmt.Errorf("no CEL rules configured")
	}
	stringsType := cel.ListType(cel.StringType)
	env, err := cel.NewEnv(
		cel.Variable("title", cel.StringType), cel.Variable("guid", cel.StringType),
		cel.Variable("age", cel.DurationType), cel.Variable("size_bytes", cel.IntType), cel.Variable("monitored", cel.BoolType),
		cel.Variable("plays", cel.IntType), cel.Variable("idle", cel.DurationType),
		cel.Variable("viewers", stringsType), cel.Variable("watched_by", stringsType),
		cel.Variable("requesters", stringsType), cel.Variable("request_age", cel.DurationType))
	if err != nil {
		return nil, err
	}

	groups := map[string][]rule{}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		parts := filename.FindStringSubmatch(name)
		if parts == nil {
			return nil, fmt.Errorf("%s: expected <movie|show|episode>.<delete|delete-file|webhook>.<name>.cel", name)
		}
		kind, action := parts[1], parts[2]
		if kind == "episode" && action == "delete" || kind == "show" && action == "delete-file" {
			return nil, fmt.Errorf("%s: invalid action for %s", name, kind)
		}
		ast, issues := env.Compile(files[name])
		if issues.Err() != nil {
			return nil, fmt.Errorf("%s: %w", name, issues.Err())
		}
		if !ast.OutputType().IsExactType(cel.BoolType) {
			return nil, fmt.Errorf("%s: rule must return bool", name)
		}
		prg, err := env.Program(ast, cel.CostLimit(100000))
		if err != nil {
			return nil, err
		}
		r := rule{name: name, action: action, hash: sha256.Sum256([]byte(files[name])), program: prg}
		for _, ref := range ast.NativeRep().ReferenceMap() {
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
	last := time.Time{}
	for _, p := range plays {
		viewers[p.viewer] = true
		if p.watched {
			watched[p.viewer] = true
		}
		if p.stopped.After(last) {
			last = p.stopped
		}
	}
	if last.IsZero() {
		last = i.added
	}
	return map[string]any{"title": i.title, "guid": i.guid(), "age": now.Sub(i.added), "size_bytes": i.size, "monitored": i.monitored,
		"plays": int64(len(plays)), "idle": now.Sub(last), "viewers": slices.Sorted(maps.Keys(viewers)), "watched_by": slices.Sorted(maps.Keys(watched))}
}
