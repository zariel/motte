package main

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestSyncedShowHistory(t *testing.T) {
	for _, synced := range []bool{true, false} {
		t.Run(fmt.Sprintf("synced=%t", synced), func(t *testing.T) {
			var posts atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("GET /api/v1/servers", func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, `{"servers":[{"id":"s","capabilities":{"supportsMediaChildren":false,"supportsLibraries":true}}]}`)
			})
			mux.HandleFunc("GET /api/v1/media/resolve", func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"guid":%q,"matches":[{"mediaType":"show","available":true,"targets":[{"serverId":"s","ratingKey":"old","available":false},{"serverId":"s","ratingKey":"show","available":true}]}]}`, r.URL.Query().Get("guid"))
			})
			mux.HandleFunc("GET /api/v1/media/show/children", func(w http.ResponseWriter, r *http.Request) {
				if !synced || r.URL.Query().Get("allLeaves") != "true" {
					w.WriteHeader(http.StatusConflict)
					return
				}
				fmt.Fprint(w, `{"serverId":"s","parentRatingKey":"show","allLeaves":true,"children":[{"ratingKey":"old","mediaType":"episode"},{"ratingKey":"current","mediaType":"episode"}]}`)
			})
			mux.HandleFunc("GET /api/v1/history", func(w http.ResponseWriter, r *http.Request) {
				keys := r.URL.Query()["ratingKey"]
				if len(keys) == 0 {
					t.Error("unscoped history")
				}
				fmt.Fprintf(w, `{"totalCount":%d,"items":[`, len(keys))
				for i, key := range keys {
					if i > 0 {
						fmt.Fprint(w, ",")
					}
					fmt.Fprintf(w, `{"id":%q,"serverId":"s","ratingKey":%q,"mediaType":"episode","userId":%q,"stoppedAtMs":1000,"isWatched":true}`, key, key, key)
				}
				fmt.Fprint(w, "]}")
			})
			mux.HandleFunc("POST /", func(w http.ResponseWriter, r *http.Request) { posts.Add(1) })

			when := `plays == 2 && watched_by == ["current", "old"]`
			if !synced {
				when = "true"
			}
			s := showScan(t, when, mux)
			err := s.scan(t.Context(), time.Now)
			if synced {
				if err != nil || posts.Load() != 1 {
					t.Fatalf("posts %d error %v", posts.Load(), err)
				}
			} else if err == nil || posts.Load() != 0 {
				t.Fatalf("incomplete snapshot: posts %d error %v", posts.Load(), err)
			}
		})
	}
}
