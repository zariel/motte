package main

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"time"
)

func (s *service) manager(kind string) api {
	if kind == "movie" {
		return s.radarr
	}
	return s.sonarr
}

func (s *service) evaluate(ctx context.Context, i item, viewers map[string]string, now time.Time, parents streamParents) ([]rule, error) {
	targets, err := s.miru.resolve(ctx, i)
	if err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		decisions.WithLabelValues(i.kind, "unresolved").Inc()
		return nil, nil
	}

	var plays []play
	for _, t := range targets {
		history, err := s.miru.history(ctx, t, viewers)
		if err != nil {
			return nil, err
		}
		plays = append(plays, history...)
	}
	facts := i.facts(now, plays)
	var matches []rule
	var deletion rule
	for _, r := range s.rules[i.kind] {
		if r.requests {
			if _, ok := facts["requesters"]; !ok {
				ids, latest, err := s.miru.requests(ctx, targets, viewers)
				if err != nil {
					return nil, err
				}
				facts["requesters"] = ids
				facts["request_age"] = now.Sub(latest)
			}
			if len(facts["requesters"].([]string)) == 0 {
				decisions.WithLabelValues(i.kind, "no_request_identity").Inc()
				continue
			}
		}
		result, _, err := r.program.ContextEval(ctx, facts)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", r.name, err)
		}
		if result.Value() != true {
			continue
		}
		if r.action != "webhook" {
			if deletion.action != "" && deletion.action != r.action {
				decisions.WithLabelValues(i.kind, "conflict").Inc()
				slog.Warn("conflicting delete actions", "scope", i.kind, "title", i.title, "guid", i.guid(), "id", i.id, "file_id", i.fileID, "rule", deletion.name, "other_rule", r.name)
				return nil, nil
			}
			deletion = r
		}
		matches = append(matches, r)
	}
	if len(matches) > 0 {
		active, err := s.miru.active(ctx, targets, parents)
		if err != nil {
			return nil, err
		}
		if active {
			decisions.WithLabelValues(i.kind, "active").Inc()
			return nil, nil
		}
	}
	return matches, nil
}

func (s *service) apply(ctx context.Context, i item, matches []rule, previous, next state, now time.Time) error {
	var deletion string
	for _, r := range matches {
		log := slog.With("rule", r.name, "scope", i.kind, "action", r.action, "title", i.title, "guid", i.guid(), "id", i.id, "file_id", i.fileID)
		if s.dryRun {
			decisions.WithLabelValues(i.kind, "dry_run").Inc()
			log.Info("would match in live mode")
			continue
		}
		key := s.matchKey(i, r)
		entry, ok := previous.Matches[key]
		if !ok {
			entry.Since = now
		}
		next.Matches[key] = entry
		if now.Sub(entry.Since) < r.grace {
			log.Info("waiting for grace period", "eligible_at", entry.Since.Add(r.grace))
			decisions.WithLabelValues(i.kind, "pending").Inc()
			continue
		}
		if r.action != "webhook" {
			deletion = r.action
			log.Info("approved deletion")
			continue
		}
		if entry.Delivered {
			continue
		}
		// Receivers deduplicate by event ID if a response or a local checkpoint is lost.
		event := map[string]any{"version": 1, "id": key, "rule": r.name, "kind": i.kind, "guid": i.guid(), "title": i.title, "size_bytes": i.size, "added": i.added}
		if err := s.webhook.write(ctx, http.MethodPost, "", event); err != nil {
			return err
		}
		entry.Delivered = true
		next.Matches[key] = entry
		decisions.WithLabelValues(i.kind, "webhook").Inc()
		log.Info("delivered webhook")
	}
	// All matching rules are evaluated before performing at most one deletion.
	if deletion != "" {
		if err := s.manager(i.kind).remove(ctx, i, deletion); err != nil {
			return err
		}
		decisions.WithLabelValues(i.kind, deletion).Inc()
		slog.Info("deleted", "action", deletion, "kind", i.kind, "id", i.id, "file_id", i.fileID, "guid", i.guid())
	}
	return nil
}

func (s *service) scan(ctx context.Context, clock func() time.Time) error {
	inventory := map[string]func(context.Context) ([]item, error){"movie": s.radarr.movies, "episode": s.sonarr.episodes, "show": s.sonarr.shows}
	kinds := slices.Sorted(maps.Keys(s.rules))
	inventories := make(map[string][]item)
	for _, kind := range kinds {
		items, err := inventory[kind](ctx)
		if err != nil {
			return fmt.Errorf("%s inventory: %w", kind, err)
		}
		inventories[kind] = items
	}

	previous := state{}
	next := state{1, map[string]eligibility{}}
	if !s.dryRun {
		var err error
		previous, err = readState(s.stateFile)
		if err != nil {
			return err
		}
		// Verify the state volume is writable before any external mutation.
		if err := previous.save(s.stateFile); err != nil {
			return err
		}
	}
	viewers, err := s.miru.viewers(ctx)
	if err != nil {
		return err
	}

	parents := make(streamParents)
	failures := 0
	for _, kind := range kinds {
		items := inventories[kind]
		for _, i := range items {
			if err := ctx.Err(); err != nil {
				return err
			}
			now := clock().UTC()
			matches, err := s.evaluate(ctx, i, viewers, now, parents)
			if err == nil {
				err = s.apply(ctx, i, matches, previous, next, now)
			}
			if err != nil {
				// Keep unvisited timers without overwriting receipts saved by a partial apply.
				for _, r := range s.rules[kind] {
					key := s.matchKey(i, r)
					if entry, ok := previous.Matches[key]; ok {
						if _, updated := next.Matches[key]; !updated {
							next.Matches[key] = entry
						}
					}
				}
				failures++
				decisions.WithLabelValues(i.kind, "error").Inc()
				slog.Error("item failed", "kind", i.kind, "id", i.id, "error", err)
			}
		}
		slog.Info("inventory scanned", "kind", kind, "items", len(items))
	}
	if !s.dryRun {
		if err := next.save(s.stateFile); err != nil {
			return err
		}
	}
	if failures > 0 {
		return fmt.Errorf("%d items failed", failures)
	}
	return nil
}
