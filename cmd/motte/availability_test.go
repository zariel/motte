package main

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAvailabilityAgeInRuleEvaluation(t *testing.T) {
	// Using request time, file age, the earliest availability, or only the first
	// target would authorize an old-availability rule for a newly available copy.
	// Treating a missing timestamp as the epoch would authorize the same rule.
	const (
		older = `{"requesterMatched":true,"miruUserId":"first","requestedAtMs":86400000,"mediaStatus":"available","availableAtMs":172800000}`
		newer = `{"requesterMatched":true,"miruUserId":"second","requestedAtMs":259200000,"mediaStatus":"partially_available","availableAtMs":691200000}`
	)
	for _, tc := range []struct {
		name, second string
		known        bool
	}{
		{name: "latest availability and partial status", second: newer, known: true},
		{name: "same requester with later availability", second: strings.Replace(newer, `"second"`, `"first"`, 1), known: true},
		{name: "null timestamp", second: strings.Replace(newer, "691200000", "null", 1)},
		{name: "zero timestamp", second: strings.Replace(newer, "691200000", "0", 1)},
		{name: "future timestamp", second: strings.Replace(newer, "691200000", "864000001", 1)},
		{name: "negative timestamp", second: strings.Replace(newer, "691200000", "-1", 1)},
		{name: "unavailable status", second: strings.Replace(newer, "partially_available", "processing", 1)},
		{name: "missing timestamp", second: strings.Replace(newer, `,"availableAtMs":691200000`, "", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /api/v1/media/resolve", func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, `{"guid":"tmdb://603","matches":[{"mediaType":"movie","available":true,"targets":[{"serverId":"s","ratingKey":"1","available":true},{"serverId":"s","ratingKey":"2","available":true}]}]}`)
			})
			var details atomic.Int32
			for key, request := range map[string]string{"1": older, "2": tc.second} {
				mux.HandleFunc("GET /api/v1/media/"+key, func(w http.ResponseWriter, r *http.Request) {
					details.Add(1)
					fmt.Fprintf(w, `{"serverId":"s","ratingKey":%q,"mediaType":"movie","seerr":{"requests":[%s]}}`, key, request)
				})
			}

			s := movieScan(t, `[[rules]]
name = "known"
scope = "movie"
action = "delete"
when = 'has_availability && available_age == duration("48h")'
[[rules]]
name = "older"
scope = "movie"
action = "delete"
when = 'available_age > duration("48h")'
[[rules]]
name = "positive"
scope = "movie"
action = "delete"
when = 'available_age > duration("0s")'
[[rules]]
name = "unknown"
scope = "movie"
action = "delete"
when = '!has_availability && available_age == duration("0s")'
[[rules]]
name = "request"
scope = "movie"
action = "delete"
when = '"first" in requesters && request_age == duration("168h")'
[[rules]]
name = "independent"
scope = "movie"
action = "delete"
when = 'has_availability || plays == 0'
`, mux)
			scope := scanScope{service: s, outcomes: make(map[string]int)}
			matches, err := scope.evaluate(t.Context(), &item{kind: "movie", providerID: 603}, time.Unix(864000, 0))
			if err != nil {
				t.Fatal(err)
			}
			names := make([]string, 0, len(matches))
			for _, r := range matches {
				names = append(names, r.name)
			}
			want := []string{"independent", "request", "unknown"}
			if tc.known {
				want = []string{"independent", "known", "positive", "request"}
			}
			slices.Sort(names)
			if !slices.Equal(names, want) {
				t.Fatalf("matched %v, want %v", names, want)
			}
			if got := details.Load(); got != 2 {
				t.Errorf("got %d details requests, want 2", got)
			}
		})
	}
}

func TestMissingAvailabilityAllowsIndependentBranch(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/media/1", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"serverId":"s","ratingKey":"1","mediaType":"movie"}`)
	})
	s := movieScan(t, `[[rules]]
name = "independent"
scope = "movie"
action = "delete"
when = 'available_age > duration("24h") || plays == 0'
[[rules]]
name = "availability"
scope = "movie"
action = "delete"
when = 'has_availability || available_age > duration("0s")'
[[rules]]
name = "requesters"
scope = "movie"
action = "delete"
when = 'requesters.size() == 0'
`, mux)
	scope := scanScope{service: s, outcomes: make(map[string]int)}
	matches, err := scope.evaluate(t.Context(), &item{kind: "movie", providerID: 603}, time.Unix(864000, 0))
	if err != nil || len(matches) != 1 || matches[0].name != "independent" {
		t.Fatalf("matches %v error %v", matches, err)
	}
}

func TestMissingRequestTargetBlocksAllActions(t *testing.T) {
	// A stale target could otherwise leave an earlier match eligible or
	// turn unavailable data into a match for a negative availability test.
	for _, code := range []int{http.StatusNotFound, http.StatusForbidden} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /api/v1/media/1", func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(code)
			})
			s := movieScan(t, `[[rules]]
name = "first"
scope = "movie"
action = "delete"
when = "true"
[[rules]]
name = "second"
scope = "movie"
action = "delete"
when = "!has_availability"
`, mux)
			scope := scanScope{service: s, outcomes: make(map[string]int)}
			matches, err := scope.evaluate(t.Context(), &item{kind: "movie", providerID: 603}, time.Now())
			if len(matches) != 0 {
				t.Fatal("matched despite failed lookup")
			}
			if code == http.StatusNotFound {
				if err != nil || scope.outcomes["missing_target"] != 1 {
					t.Fatalf("expected missing_target, got %v, %v", scope.outcomes, err)
				}
			} else if err == nil {
				t.Fatal("concealed authorization failure")
			}
		})
	}
}
