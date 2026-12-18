package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

const movieHook = `
[[rules]]
name="notify"
scope="movie"
action="webhook"
when="true"
grace="0s"
`

// Configure a live-mode scan with one movie. Tests supply the endpoints
// whose responses or external effects they need to control.
func movieScan(t *testing.T, rules string, mux *http.ServeMux) *service {
	t.Helper()
	const movie = `{"id":12,"title":"Example","tmdbId":603,"movieFileId":44,"movieFile":{"id":44,"size":75,"dateAdded":"2024-01-01T00:00:00Z"}}`
	for route, body := range map[string]string{
		"GET /api/v3/movie":         "[" + movie + "]",
		"GET /api/v3/movie/12":      movie,
		"GET /api/v1/users":         `{"users":[]}`,
		"GET /api/v1/media/resolve": `{"guid":"tmdb://603","matches":[{"mediaType":"movie","available":true,"targets":[{"serverId":"s","ratingKey":"1","available":true}]}]}`,
		"GET /api/v1/history":       `{"items":[],"totalCount":0}`,
		"GET /api/v1/streams":       `{"streams":[],"totalCount":0}`,
	} {
		if _, pattern := mux.Handler(httptest.NewRequest("GET", route[4:], nil)); pattern != "" {
			continue
		}
		mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) })
	}
	return scanService(t, rules, mux)
}

func scanService(t *testing.T, rules string, handler http.Handler) *service {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	configEnvironment(t, rules)
	for _, name := range []string{"MIRU", "RADARR", "SONARR"} {
		t.Setenv("MOTTE_"+name+"_URL", server.URL)
		t.Setenv("MOTTE_"+name+"_API_KEY", "test")
	}
	t.Setenv("MOTTE_WEBHOOK_URL", server.URL)
	t.Setenv("MOTTE_DRY_RUN", "false")
	t.Setenv("MOTTE_STATE_FILE", filepath.Join(t.TempDir(), "state.json"))
	s, err := load()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestInventoryFailurePreventsEarlierActions(t *testing.T) {
	// Acting as soon as the movie inventory arrives would send a webhook
	// before learning that the show inventory failed.
	var offline atomic.Bool
	var posts atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("POST /", func(w http.ResponseWriter, r *http.Request) { posts.Add(1) })
	mux.HandleFunc("GET /api/v3/series", func(w http.ResponseWriter, r *http.Request) {
		if offline.Load() {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, "[]")
	})
	s := movieScan(t, movieHook+`
[[rules]]
name="series"
scope="show"
action="delete"
when="true"
`, mux)
	before := []byte(`{"version":1,"matches":{"old":{"since":"2024-01-01T00:00:00Z"}}}`)
	if err := os.WriteFile(s.stateFile, before, 0600); err != nil {
		t.Fatal(err)
	}
	offline.Store(true)
	if err := s.scan(t.Context(), time.Now); err == nil {
		t.Fatal("missing inventory error")
	}
	after, err := os.ReadFile(s.stateFile)
	if err != nil || !bytes.Equal(before, after) || posts.Load() != 0 {
		t.Fatalf("state %s, err %v, posts %d", after, err, posts.Load())
	}

	offline.Store(false)
	for range 2 {
		if err := s.scan(t.Context(), time.Now); err != nil {
			t.Fatal(err)
		}
	}
	if posts.Load() != 1 {
		t.Fatalf("got %d posts after recovery", posts.Load())
	}
}

func TestEvaluationFailurePreservesGraceAndReceipt(t *testing.T) {
	var offline atomic.Bool
	var posts atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("POST /", func(w http.ResponseWriter, r *http.Request) { posts.Add(1) })
	mux.HandleFunc("GET /api/v1/history", func(w http.ResponseWriter, r *http.Request) {
		if offline.Load() {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"items":[],"totalCount":0}`)
	})
	s := movieScan(t, movieHook+`
[[rules]]
name="later"
scope="movie"
action="delete"
when="true"
grace="720h"
`, mux)
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, day := range []int{0, 10, 11} {
		offline.Store(day == 10)
		err := s.scan(t.Context(), func() time.Time { return start.AddDate(0, 0, day) })
		if (err != nil) != (day == 10) {
			t.Fatalf("day %d error %v", day, err)
		}
		st, err := readState(s.stateFile)
		if err != nil || len(st.Matches) != 2 || posts.Load() != 1 {
			t.Fatalf("day %d state %+v, error %v, posts %d", day, st, err, posts.Load())
		}
		for _, entry := range st.Matches {
			if !entry.Since.Equal(start) {
				t.Fatalf("day %d grace restarted at %v", day, entry.Since)
			}
		}
	}
}

func TestPartialWebhookFailure(t *testing.T) {
	// A rollback would resend the first event. Saving only visited rules
	// would restart the timer of the rule after the failed POST.
	var posts atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("POST /", func(w http.ResponseWriter, r *http.Request) {
		if posts.Add(1) == 2 {
			w.WriteHeader(http.StatusBadGateway)
		}
	})
	s := movieScan(t, `
[[rules]]
name="a"
scope="movie"
action="webhook"
when="true"
grace="1h"
[[rules]]
name="b"
scope="movie"
action="webhook"
when="true"
grace="1h"
[[rules]]
name="c"
scope="movie"
action="delete"
when="true"
grace="720h"
`, mux)
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	for hour, wantPosts := range []int32{0, 2, 3} {
		err := s.scan(t.Context(), func() time.Time { return start.Add(time.Duration(hour) * time.Hour) })
		if (err != nil) != (hour == 1) || posts.Load() != wantPosts {
			t.Fatalf("hour %d error %v, posts %d", hour, err, posts.Load())
		}
		st, err := readState(s.stateFile)
		if err != nil || len(st.Matches) != 3 {
			t.Fatalf("hour %d state %+v error %v", hour, st, err)
		}
		receipts := 0
		for _, entry := range st.Matches {
			if !entry.Since.Equal(start) {
				t.Fatalf("hour %d lost timer %+v", hour, entry)
			}
			if entry.Delivered {
				receipts++
			}
		}
		if receipts != hour {
			t.Fatalf("hour %d got %d receipts", hour, receipts)
		}
	}
}

func TestConflictClearsGraceWithoutDeleting(t *testing.T) {
	var deletes atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("DELETE /", func(w http.ResponseWriter, r *http.Request) { deletes.Add(1) })
	s := movieScan(t, `
[[rules]]
name="remove"
scope="movie"
action="delete"
when="true"
grace="1h"
[[rules]]
name="keep-entry"
scope="movie"
action="delete-file"
when='age >= duration("24h")'
grace="1h"
`, mux)
	// The second match starts just as the first rule becomes eligible.
	for n, want := range []int{1, 0, 0} {
		now := time.Date(2024, 1, 1, 23+n, 0, 0, 0, time.UTC)
		if err := s.scan(t.Context(), func() time.Time { return now }); err != nil {
			t.Fatal(err)
		}
		st, err := readState(s.stateFile)
		if err != nil || len(st.Matches) != want || deletes.Load() != 0 {
			t.Fatalf("scan %d state %+v, error %v, deletes %d", n, st, err, deletes.Load())
		}
	}
}
