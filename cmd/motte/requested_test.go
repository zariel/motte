package main

import (
	"testing"
	"time"
)

func TestRequestedExamples(t *testing.T) {
	// A single shared expiry, counting partial plays, or requiring every
	// requester to finish a show would change which items these rules select.
	configEnvironment(t, "")
	configs, err := (config{RulesDir: "../../examples/rules.d"}).ruleConfigs("")
	if err != nil {
		t.Fatal(err)
	}
	groups, err := compile(configs, 0)
	if err != nil {
		t.Fatal(err)
	}
	const day = 24 * time.Hour
	for _, tc := range []struct {
		name, scope        string
		available, watched time.Duration
		ended              bool
		completed          []string
		want               bool
	}{
		{name: "movie on boundary", scope: "movie", available: 60 * day},
		{name: "unwatched movie", scope: "movie", available: 61 * day, want: true},
		{name: "watched movie without availability", scope: "movie", watched: 31 * day, want: true},
		{name: "recent movie completion", scope: "movie", available: 90 * day, watched: 30 * day},
		{name: "unwatched continuing show", scope: "show", available: 31 * day, want: true},
		{name: "missing availability", scope: "show", ended: true},
		{name: "one requester finished", scope: "show", ended: true, watched: 31 * day, completed: []string{"a"}, want: true},
		{name: "another viewer finished", scope: "show", ended: true, watched: 31 * day, available: 90 * day, completed: []string{"c"}},
		{name: "continuing show", scope: "show", watched: 31 * day, completed: []string{"a"}},
		{name: "recent completion", scope: "show", ended: true, watched: 30 * day, completed: []string{"a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := groups[tc.scope][0]
			if !r.requests || !r.availability || (tc.scope == "show" && (!r.ended || !r.completed)) || r.grace != 30*day {
				t.Fatal("missing rule inputs or grace")
			}
			now := time.Now()
			plays := []play{{viewer: "a", stopped: now}}
			if tc.watched > 0 {
				plays = append(plays, play{viewer: "a", watched: true, stopped: now.Add(-tc.watched)})
			}
			facts := (item{kind: tc.scope, ended: &tc.ended}).facts(now, plays)
			facts["requesters"] = []string{"a", "b"}
			facts["has_availability"] = tc.available > 0
			facts["available_age"] = tc.available
			facts["completed_by"] = tc.completed
			got, _, err := r.program.ContextEval(t.Context(), facts)
			if err != nil || got.Value() != tc.want {
				t.Fatalf("got %v (%v), want %v", got, err, tc.want)
			}
		})
	}
}
