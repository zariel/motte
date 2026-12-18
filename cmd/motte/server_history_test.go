package main

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestShowHistoryWithoutChildren(t *testing.T) {
	// Matching by episode key alone, ignoring the second page or counting a
	// former episode twice changes which shows qualify.
	for _, tc := range []struct {
		name, second string
		fail         bool
	}{
		{"scoped history", `{"id":"2","ratingKey":"old","grandparentRatingKey":"B","mediaType":"episode","serverId":"s","userId":"raw","isWatched":true,"stoppedAtMs":2000}`, false},
		{"missing parent", `{"id":"2","ratingKey":"old","mediaType":"episode","serverId":"s","userId":"raw","isWatched":true,"stoppedAtMs":2000}`, true},
		{"different server", `{"id":"2","ratingKey":"old","grandparentRatingKey":"B","mediaType":"episode","serverId":"other","userId":"raw","isWatched":true,"stoppedAtMs":2000}`, true},
		{"missing page", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var pages, posts atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("GET /api/v3/series", func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, `[{"id":1,"tvdbId":1},{"id":2,"tvdbId":2}]`)
			})
			mux.HandleFunc("GET /api/v3/episodefile", func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, `[{"id":1,"dateAdded":"2024-01-01T00:00:00Z"}]`)
			})
			mux.HandleFunc("GET /api/v1/servers", func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, `{"servers":[{"id":"s","capabilities":{"supportsMediaChildren":false}}]}`)
			})
			mux.HandleFunc("GET /api/v1/users", func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, `{"users":[{"id":"user","accountId":"user","linkedProfiles":[{"userId":"raw"}]}]}`)
			})
			mux.HandleFunc("GET /api/v1/media/resolve", func(w http.ResponseWriter, r *http.Request) {
				guid := r.URL.Query().Get("guid")
				targets := `{"serverId":"s","ratingKey":"A","available":true}`
				if guid == "tvdb://2" {
					targets = `{"serverId":"s","ratingKey":"B","available":true},{"serverId":"s","ratingKey":"old","available":false}`
				}
				fmt.Fprintf(w, `{"guid":%q,"matches":[{"mediaType":"show","available":true,"targets":[%s]}]}`, guid, targets)
			})
			mux.HandleFunc("GET /api/v1/history", func(w http.ResponseWriter, r *http.Request) {
				pages.Add(1)
				q := r.URL.Query()
				if q.Get("serverId") != "s" || q.Get("mediaType") != "episode" || q.Has("ratingKey") || q.Has("grandparentRatingKey") || q.Get("includeTotal") != "true" {
					t.Errorf("wrong query %v", q)
				}
				if q.Get("cursor") == "" {
					fmt.Fprint(w, `{"items":[{"id":"1","ratingKey":"other","grandparentRatingKey":"unrelated","mediaType":"episode","serverId":"s","userId":"raw","isWatched":true,"stoppedAtMs":1000}],"nextCursor":"next","totalCount":2}`)
					return
				}
				fmt.Fprintf(w, `{"items":[%s],"totalCount":2}`, tc.second)
			})
			mux.HandleFunc("GET /api/v1/streams", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"streams":[],"totalCount":0}`) })
			mux.HandleFunc("POST /", func(w http.ResponseWriter, r *http.Request) { posts.Add(1) })

			s := scanService(t, `[[rules]]
name="check"
scope="show"
action="webhook"
grace="0s"
when='(guid == "tvdb://1" && plays == 0) || (guid == "tvdb://2" && plays == 1 && watched_by == ["user"])'
`, mux)
			for scan := 1; scan <= 2; scan++ {
				err := s.scan(t.Context(), time.Now)
				if (err != nil) != tc.fail || pages.Load() != int32(scan*2) {
					t.Fatalf("scan %d error %v pages %d", scan, err, pages.Load())
				}
				if (tc.fail && posts.Load() != 0) || (!tc.fail && posts.Load() != 2) {
					t.Fatalf("posts %d", posts.Load())
				}
			}
		})
	}
}
