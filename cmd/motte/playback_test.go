package main

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestWatchedIdle(t *testing.T) {
	// A partial play after a completed one changes idle but not watched_idle.
	// With no completed play the file's age cannot stand in for a view.
	const partial = `{"id":"partial","serverId":"s","ratingKey":"1","userId":"other","stoppedAtMs":95000,"isWatched":false}`
	const first = `{"id":"first","serverId":"s","ratingKey":"1","userId":"v","stoppedAtMs":10000,"isWatched":true}`
	const latest = `{"id":"latest","serverId":"s","ratingKey":"1","userId":"v","stoppedAtMs":20000,"isWatched":true}`
	for _, tc := range []struct {
		name, items string
		count       int
		condition   string
	}{
		{"rewatch", first + "," + partial + "," + latest, 3, `watched_idle == duration("80s") && idle == duration("5s") && plays == 3 && watched_by == ["v"]`},
		{"partial only", partial, 1, `watched_idle == duration("0s") && idle == duration("5s") && size(watched_by) == 0`},
		{"never played", "", 0, `watched_idle == duration("0s") && idle == age && size(watched_by) == 0`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /api/v1/history", func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"items":[%s],"totalCount":%d}`, tc.items, tc.count)
			})
			s := movieScan(t, `[[rules]]
name="movie"
scope="movie"
action="delete"
when='`+tc.condition+`'
`, mux)
			scope := scanScope{service: s, outcomes: make(map[string]int)}
			matches, err := scope.evaluate(t.Context(), &item{kind: "movie", providerID: 603, added: time.Unix(1, 0)}, time.Unix(100, 0))
			if err != nil || len(matches) != 1 {
				t.Fatalf("matches %v error %v", matches, err)
			}
		})
	}
}
