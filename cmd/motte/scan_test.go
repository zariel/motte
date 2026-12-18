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
		mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) })
	}
	server := httptest.NewServer(mux)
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
