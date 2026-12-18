package main

import (
	"context"
	"errors"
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

type scanScope struct {
	*service
	viewers  map[string]string
	parents  streamParents
	sources  map[string]*episodeHistory
	outcomes map[string]int
}

func (i item) logger() *slog.Logger {
	return slog.With("scope", i.kind, "title", i.title, "guid", i.guid(), "id", i.id, "file_id", i.fileID)
}

func (s *scanScope) record(i item, outcome string) {
	s.outcomes[outcome]++
	decisions.WithLabelValues(i.kind, outcome).Inc()
}

func (s *scanScope) skip(i item, reason string, attrs ...any) {
	s.record(i, reason)
	i.logger().With("reason", reason).Debug("skipped", attrs...)
}

func (s *scanScope) evaluate(ctx context.Context, i *item, now time.Time) ([]rule, error) {
	targets, err := s.miru.resolve(ctx, *i)
	if err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		s.skip(*i, "unresolved")
		return nil, nil
	}

	plays, err := s.itemHistory(ctx, targets)
	if err != nil {
		return nil, err
	}
	facts := i.facts(now, plays)
	var matches []rule
	var deletion rule
	for _, r := range s.rules[i.kind] {
		if r.ended && i.ended == nil {
			s.skip(*i, "unknown_status", "rule", r.name)
			continue
		}
		if r.requests || r.availability {
			if _, ok := facts["requesters"]; !ok {
				info, err := s.miru.requests(ctx, targets, s.viewers)
				// A live key that disappeared between resolution and lookup
				// invalidates the item, including any earlier rule matches.
				if errors.Is(err, statusError(http.StatusNotFound)) {
					s.record(*i, "missing_target")
					i.logger().Warn("Miru could not find a resolved target", "reason", "missing_target")
					return nil, nil
				}
				if err != nil {
					return nil, err
				}
				facts["requesters"] = info.ids
				facts["request_age"] = now.Sub(info.requested)
				known := !info.available.IsZero() && !info.available.After(now)
				var age time.Duration
				if known {
					age = now.Sub(info.available)
				}
				facts["has_availability"] = known
				facts["available_age"] = age
			}
			if r.requests && len(facts["requesters"].([]string)) == 0 {
				s.skip(*i, "no_request_identity", "rule", r.name)
				continue
			}
		}
		if _, known := facts["completed_by"]; r.completed && !known {
			i.episodes, err = s.sonarr.episodeFiles(ctx, *i)
			if err != nil {
				return nil, err
			}
			facts["completed_by"], err = completedBy(i.episodes, plays)
			if err != nil {
				return nil, err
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
				s.record(*i, "conflict")
				i.logger().Warn("conflicting delete actions", "reason", "conflict", "rule", deletion.name, "other_rule", r.name)
				return nil, nil
			}
			deletion = r
		}
		matches = append(matches, r)
	}
	if len(matches) > 0 {
		active, err := s.miru.active(ctx, targets, s.parents)
		if err != nil {
			return nil, err
		}
		if active {
			s.skip(*i, "active")
			return nil, nil
		}
	}
	return matches, nil
}

func (s *scanScope) apply(ctx context.Context, i item, matches []rule, previous, next state, now time.Time) error {
	var deletion string
	for _, r := range matches {
		log := i.logger().With("rule", r.name, "action", r.action)
		if s.dryRun {
			s.record(i, "dry_run")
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
			s.record(i, "pending")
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
		s.record(i, "webhook")
		log.Info("delivered webhook")
	}
	// All matching rules are evaluated before performing at most one deletion.
	if deletion != "" {
		if err := s.manager(i.kind).remove(ctx, i, deletion); err != nil {
			return err
		}
		s.record(i, deletion)
		i.logger().Info("deleted", "action", deletion)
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

	var sources map[string]*episodeHistory
	if len(inventories["show"]) > 0 {
		sources, err = s.miru.historySources(ctx)
		if err != nil {
			return fmt.Errorf("Miru servers: %w", err)
		}
	}

	failures := 0
	for _, kind := range kinds {
		items := inventories[kind]
		scope := scanScope{service: s, viewers: viewers, parents: make(streamParents), outcomes: map[string]int{
			"unknown_status": 0, "unresolved": 0, "missing_target": 0, "no_request_identity": 0, "active": 0, "conflict": 0, "error": 0,
			"dry_run": 0, "pending": 0, "webhook": 0, "delete": 0, "delete-file": 0,
		}}
		if kind == "show" {
			scope.sources = sources
		}
		for _, i := range items {
			if err := ctx.Err(); err != nil {
				return err
			}
			now := clock().UTC()
			matches, err := scope.evaluate(ctx, &i, now)
			if err == nil {
				err = scope.apply(ctx, i, matches, previous, next, now)
			}
			if err != nil {
				// Keep unvisited timers without overwriting receipts saved by a partial apply.
				for _, r := range s.rules[kind] {
					key := s.matchKey(i, r)
					if _, updated := next.Matches[key]; updated {
						continue
					}
					if entry, ok := previous.Matches[key]; ok {
						next.Matches[key] = entry
					}
				}
				failures++
				scope.record(i, "error")
				i.logger().Error("item failed", "error", err)
			}
		}
		slog.Info("inventory scanned", "scope", kind, "items", len(items), "outcomes", scope.outcomes)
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
