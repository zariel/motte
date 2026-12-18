package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestResolutionGuards(t *testing.T) {
	for _, tc := range []struct {
		name, response string
		invalid        bool
	}{
		{"multiple matches", `{"guid":"tmdb://1","matches":[{"mediaType":"movie","available":true,"targets":[{"serverId":"s","ratingKey":"1","available":true}]},{"mediaType":"movie","available":true,"targets":[{"serverId":"s","ratingKey":"2","available":true}]}]}`, false},
		{"unavailable match", `{"guid":"tmdb://1","matches":[{"mediaType":"movie","available":false,"targets":[{"serverId":"s","ratingKey":"1","available":true}]}]}`, false},
		{"unavailable targets", `{"guid":"tmdb://1","matches":[{"mediaType":"movie","available":true,"targets":[{"serverId":"s","ratingKey":"1","available":false}]}]}`, false},
		{"wrong kind", `{"guid":"tmdb://1","matches":[{"mediaType":"show","available":true,"targets":[{"serverId":"s","ratingKey":"1","available":true}]}]}`, false},
		{"wrong guid", `{"guid":"tmdb://2","matches":[]}`, true},
		{"duplicate target", `{"guid":"tmdb://1","matches":[{"mediaType":"movie","available":true,"targets":[{"serverId":"s","ratingKey":"1","available":true},{"serverId":"s","ratingKey":"1","available":true}]}]}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/media/resolve" {
					t.Errorf("unexpected request %s", r.URL)
					http.NotFound(w, r)
					return
				}
				fmt.Fprint(w, tc.response)
			}))
			defer server.Close()
			targets, err := (api{server.URL, "key"}).resolve(t.Context(), item{kind: "movie", providerID: 1})
			if (err != nil) != tc.invalid || len(targets) != 0 {
				t.Fatalf("targets %v error %v", targets, err)
			}
		})
	}
}

func TestRequestsMergeAvailableTargets(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/media/one":
			fmt.Fprint(w, `{"serverId":"a","ratingKey":"one","mediaType":"movie","seerr":{"requests":[{"requesterMatched":true,"miruUserId":"raw","requestedAtMs":1000}]}}`)
		case "/api/v1/media/two":
			fmt.Fprint(w, `{"serverId":"b","ratingKey":"two","mediaType":"movie","seerr":{"requests":[{"requesterMatched":true,"miruAccountId":"second","requestedAtMs":3000}]}}`)
		default:
			t.Errorf("unexpected request for unavailable target: %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	targets := []target{{ServerID: "b", RatingKey: "two", Available: true, Kind: "movie"}, {ServerID: "a", RatingKey: "one", Available: true, Kind: "movie"}, {ServerID: "c", RatingKey: "archived", Kind: "movie"}}
	for range 2 {
		info, err := (api{server.URL, "key"}).requests(t.Context(), targets, map[string]string{"raw": "canonical"})
		if err != nil || strings.Join(info.ids, ",") != "canonical,second" || !info.requested.Equal(time.Unix(3, 0)) {
			t.Fatalf("ids %v latest %v error %v", info.ids, info.requested, err)
		}
		targets[0], targets[1] = targets[1], targets[0]
	}
}

func TestRequesterGuardKeepsIndependentRule(t *testing.T) {
	for _, request := range []string{
		`{"requesterMatched":false,"miruUserId":"raw","requestedAtMs":1000}`,
		`{"requesterMatched":true,"requestedAtMs":1000}`,
		`{"requesterMatched":true,"miruUserId":"raw","requestedAtMs":0}`,
	} {
		t.Run(request, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /api/v1/media/1", func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"serverId":"s","ratingKey":"1","mediaType":"movie","seerr":{"requests":[%s]}}`, request)
			})
			s := movieScan(t, `[[rules]]
name = "request"
scope = "movie"
action = "delete"
when = 'requesters.size() >= 0'
[[rules]]
name = "independent"
scope = "movie"
action = "delete"
when = "true"
`, mux)
			scope := scanScope{service: s, outcomes: make(map[string]int)}
			matches, err := scope.evaluate(t.Context(), &item{kind: "movie", providerID: 603}, time.Now())
			if err != nil || len(matches) != 1 || matches[0].name != "independent" {
				t.Fatalf("matches %v error %v", matches, err)
			}
		})
	}
}

func TestMatchedActions(t *testing.T) {
	for _, tc := range []struct {
		name, rules    string
		deletes, posts int32
	}{
		{"merged deletion", `[[rules]]
name="a"
scope="movie"
action="delete"
when="true"
grace="0s"
[[rules]]
name="b"
scope="movie"
action="delete"
when="true"
grace="0s"
`, 1, 0},
		{"webhook and deletion", `[[rules]]
name="a"
scope="movie"
action="delete"
when="true"
grace="0s"
[[rules]]
name="b"
scope="movie"
action="webhook"
when="true"
grace="0s"
`, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var deletes, posts atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("DELETE /api/v3/movie/12", func(w http.ResponseWriter, r *http.Request) { deletes.Add(1) })
			mux.HandleFunc("POST /", func(w http.ResponseWriter, r *http.Request) { posts.Add(1) })
			s := movieScan(t, tc.rules, mux)
			if err := s.scan(t.Context(), time.Now); err != nil {
				t.Fatal(err)
			}
			if deletes.Load() != tc.deletes || posts.Load() != tc.posts {
				t.Fatalf("deletes %d posts %d", deletes.Load(), posts.Load())
			}
		})
	}
}
