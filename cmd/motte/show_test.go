package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func showScan(t *testing.T, when string, mux *http.ServeMux) *service {
	t.Helper()
	mux.HandleFunc("GET /api/v3/series", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"id":12,"title":"Example","tvdbId":101,"tmdbId":202,"imdbId":"tt1234567"}]`)
	})
	mux.HandleFunc("GET /api/v3/episodefile", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"id":1,"size":100,"dateAdded":"2024-01-01T00:00:00Z"}]`)
	})
	mux.HandleFunc("GET /api/v1/users", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"users":[]}`) })
	mux.HandleFunc("GET /api/v1/streams", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"streams":[],"totalCount":0}`) })
	return scanService(t, `
[[rules]]
name="shows"
scope="show"
action="webhook"
when='`+when+`'
grace="0s"
`, mux)
}

func TestShowProviderAgreement(t *testing.T) {
	// Looking up TVDB alone misses shows. Taking the first match trusts conflicting IDs.
	const a = `{"serverId":"s","ratingKey":"A","available":true}`
	const b = `{"serverId":"s","ratingKey":"B","available":true}`
	for _, tc := range []struct {
		name, tvdb, tmdb, imdb string
		histories              int32
	}{
		{"TMDB only", "", a, "", 1},
		{"IMDb only", "", "", b, 1},
		{"providers agree in different orders", a + "," + b, b + "," + a, a + "," + b, 2},
		{"TMDB disagrees", a, b, "", 0},
		{"IMDb disagrees", a, a, b, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts, histories atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("GET /api/v1/media/resolve", func(w http.ResponseWriter, r *http.Request) {
				guid := r.URL.Query().Get("guid")
				targets, ok := map[string]string{"tvdb://101": tc.tvdb, "tmdb://202": tc.tmdb, "imdb://tt1234567": tc.imdb}[guid]
				if !ok || r.URL.Query().Get("mediaType") != "show" {
					t.Errorf("wrong lookup %v", r.URL)
				}
				if targets == "" {
					fmt.Fprintf(w, `{"guid":%q,"matches":[]}`, guid)
					return
				}
				fmt.Fprintf(w, `{"guid":%q,"matches":[{"mediaType":"show","available":true,"targets":[%s]}]}`, guid, targets)
			})
			mux.HandleFunc("GET /api/v1/media/{key}/children", func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"serverId":"s","parentRatingKey":%q,"allLeaves":true,"children":[{"ratingKey":%q,"mediaType":"episode"}]}`, r.PathValue("key"), r.PathValue("key")+"1")
			})
			mux.HandleFunc("GET /api/v1/history", func(w http.ResponseWriter, r *http.Request) {
				histories.Add(1)
				fmt.Fprint(w, `{"items":[],"totalCount":0}`)
			})
			mux.HandleFunc("POST /", func(w http.ResponseWriter, r *http.Request) {
				posts.Add(1)
				var event struct{ GUID string }
				if err := json.NewDecoder(r.Body).Decode(&event); err != nil || event.GUID != "tvdb://101" {
					t.Errorf("event %+v error %v", event, err)
				}
			})
			s := showScan(t, `guid == "tvdb://101"`, mux)
			if err := s.scan(t.Context(), time.Now); err != nil {
				t.Fatal(err)
			}
			if posts.Load() != min(1, tc.histories) || histories.Load() != tc.histories {
				t.Fatalf("posts %d histories %d", posts.Load(), histories.Load())
			}
		})
	}
}
