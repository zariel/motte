package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestGraceAcrossScans(t *testing.T) {
	// An implementation using only the first server, counting dry runs or
	// forgetting the timer on restart would delete on the wrong scan.
	const movie = `{"id":12,"title":"Example","tmdbId":603,"movieFileId":44,"movieFile":{"id":44,"size":75,"dateAdded":"2024-01-01T00:00:00Z"}}`
	var playing, recent, missing atomic.Bool
	var deletes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "key" {
			t.Error("missing credential")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v3/movie":
			fmt.Fprint(w, "["+movie+"]")
		case "GET /api/v3/movie/12":
			fmt.Fprint(w, movie)
		case "GET /api/v1/users":
			fmt.Fprint(w, `{"users":[{"id":"viewer","accountId":"viewer","linkedProfiles":[{"userId":"plex-user"},{"userId":"jf-user"}]}]}`)
		case "GET /api/v1/media/resolve":
			if r.URL.Query().Get("guid") != "tmdb://603" || r.URL.Query().Get("mediaType") != "movie" {
				t.Error("wrong resolution scope")
			}
			fmt.Fprint(w, `{"guid":"tmdb://603","matches":[{"available":true,"mediaType":"movie","targets":[{"serverId":"p","ratingKey":"1","available":true},{"serverId":"j","ratingKey":"2","available":true}]}]}`)
		case "GET /api/v1/media/1", "GET /api/v1/media/2":
			fmt.Fprintf(w, `{"serverId":%q,"ratingKey":%q,"mediaType":"movie"`, r.URL.Query().Get("serverId"), r.URL.Path[len(r.URL.Path)-1:])
			if !missing.Load() {
				fmt.Fprint(w, `,"seerr":{"requests":[{"requesterMatched":true,"miruUserId":"jf-user","requestedAtMs":1700000000000}]}`)
			}
			fmt.Fprint(w, "}")
		case "GET /api/v1/history":
			if r.URL.Query().Get("serverId") == "p" {
				fmt.Fprint(w, `{"totalCount":1,"items":[{"id":"a","serverId":"p","ratingKey":"1","userId":"plex-user","stoppedAtMs":1705000000000,"isWatched":true}]}`)
			} else if recent.Load() {
				fmt.Fprint(w, `{"totalCount":1,"items":[{"id":"b","serverId":"j","ratingKey":"2","userId":"jf-user","stoppedAtMs":1735689600000,"isWatched":false}]}`)
			} else {
				fmt.Fprint(w, `{"items":[],"totalCount":0}`)
			}
		case "GET /api/v1/streams":
			if playing.Load() {
				fmt.Fprint(w, `{"totalCount":1,"streams":[{"serverId":"j","media":{"ratingKey":"2","mediaType":"movie"}}]}`)
			} else {
				fmt.Fprint(w, `{"totalCount":0,"streams":[]}`)
			}
		case "DELETE /api/v3/movie/12":
			if r.URL.Query().Get("addImportExclusion") != "true" || r.URL.Query().Get("deleteFiles") != "true" {
				t.Error("entry removal options missing")
			}
			deletes.Add(1)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	dir := configEnvironment(t, "")
	t.Setenv("MOTTE_STATE_FILE", filepath.Join(dir, "state.json"))
	for _, name := range []string{"MIRU", "RADARR"} {
		t.Setenv("MOTTE_"+name+"_URL", server.URL)
		t.Setenv("MOTTE_"+name+"_API_KEY", "key")
	}
	const requested = `[[rules]]
name = "Requested movies"
scope = "movie"
when = 'idle >= duration("720h") && requesters.all(x, x in watched_by) && request_age > duration("720h")'
`
	writeRuleFile(t, dir, "requested.toml", requested+`action = "delete-file"`)
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	scan := func(day int, want int32) {
		t.Helper()
		s, err := load()
		if err != nil {
			t.Fatal(err)
		}
		if err := s.scan(t.Context(), func() time.Time { return start.AddDate(0, 0, day) }); err != nil {
			t.Fatal(err)
		}
		if got := deletes.Load(); got != want {
			t.Fatalf("day %d: got %d deletes, want %d", day, got, want)
		}
	}
	scan(-45, 0)
	t.Setenv("MOTTE_DRY_RUN", "false")
	scan(0, 0)
	recent.Store(true)
	scan(15, 0)
	scan(30, 0)
	playing.Store(true)
	scan(60, 0)
	playing.Store(false)
	scan(61, 0)
	missing.Store(true)
	scan(91, 0)
	missing.Store(false)
	scan(92, 0)

	// Broadening the action must start a fresh grace period.
	writeRuleFile(t, dir, "requested.toml", requested+`action = "delete"`)
	scan(121, 0)
	scan(122, 0)
	scan(151, 1)
}

func TestRegroupRulesPreservesIndependentTimers(t *testing.T) {
	// Using the file as identity could collapse two timers or replay a webhook
	// when an operator moves its rule to a different file.
	events := make(chan string, 8)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event struct{ Rule string }
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			t.Error(err)
		}
		events <- event.Rule
	}))
	defer receiver.Close()

	dir := configEnvironment(t, configBase)
	t.Setenv("MOTTE_DRY_RUN", "false")
	t.Setenv("MOTTE_WEBHOOK_URL", receiver.URL)
	t.Setenv("MOTTE_GRACE", "24h")
	const early = `[[rules]]
name = "early"
scope = "movie"
action = "webhook"
grace = "1h"
when = "true"
`
	const later = `[[rules]]
name = "later"
scope = "movie"
action = "webhook"
when = "true"
`
	writeRuleFile(t, dir, "both.toml", early+later)

	previous := state{}
	scan := func(hour int, want string) {
		t.Helper()
		s, err := load()
		if err != nil {
			t.Fatal(err)
		}
		next := state{1, map[string]eligibility{}}
		i := item{kind: "movie", providerID: 1}
		now := time.Date(2025, 1, 1, hour, 0, 0, 0, time.UTC)
		scope := scanScope{service: s, outcomes: make(map[string]int)}
		if err := scope.apply(t.Context(), i, s.rules["movie"], previous, next, now); err != nil {
			t.Fatal(err)
		}
		previous = next
		if want != "" && (len(events) == 0 || <-events != want) {
			t.Fatalf("hour %d: expected %s", hour, want)
		}
		if len(events) != 0 {
			t.Fatalf("hour %d: unexpected event %s", hour, <-events)
		}
	}
	scan(0, "")
	scan(1, "early")
	writeRuleFile(t, dir, "both.toml", later)
	writeRuleFile(t, dir, "separate.toml", early)
	scan(23, "")
	scan(24, "later")
}

func TestInvalidStateStopsLiveScan(t *testing.T) {
	// Treating an unfamiliar format as empty could replay delivered events.
	for _, data := range []string{`{"version":2,"matches":{}}`, `{"version":1,"matches":{"key":{}}}`, `{"version":1}`} {
		path := filepath.Join(t.TempDir(), "state.json")
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readState(path); err == nil {
			t.Errorf("accepted %s", data)
		}
	}
}

func TestWebhookReceiptAndUncertainResponse(t *testing.T) {
	// A POST can reach its destination even when the response is a failure.
	var calls atomic.Int32
	ids := make(chan string, 8)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer token" || r.Header.Get("X-Api-Key") != "" {
			t.Errorf("wrong webhook request")
		}
		var event struct {
			ID, Kind, GUID string
			Version        int
		}
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil || event.Version != 1 || event.Kind != "episode" || event.GUID != "tvdb://12" || event.ID == "" {
			t.Errorf("invalid event %+v, %v", event, err)
		}
		ids <- event.ID
		if calls.Add(1) == 1 {
			w.WriteHeader(503)
		}
	}))
	defer receiver.Close()
	s := scanScope{service: &service{webhook: api{receiver.URL, "token"}}, outcomes: make(map[string]int)}
	i := item{kind: "episode", id: 2, providerID: 12}
	matches := []rule{{name: "test-hook", action: "webhook"}}
	path := filepath.Join(t.TempDir(), "state.json")
	for n := range 3 {
		previous, err := readState(path)
		if err != nil {
			t.Fatal(err)
		}
		next := state{1, map[string]eligibility{}}
		err = s.apply(t.Context(), i, matches, previous, next, time.Now())
		if (n == 0) != (err != nil) || int(calls.Load()) != min(n+1, 2) {
			t.Fatalf("scan %d: calls %d error %v", n, calls.Load(), err)
		}
		if err := next.save(path); err != nil {
			t.Fatal(err)
		}
	}
	if <-ids != <-ids {
		t.Error("delivery ID changed across retry")
	}
}
