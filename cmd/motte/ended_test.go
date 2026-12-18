package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestShowEndedRules(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/media/resolve":
			fmt.Fprint(w, `{"guid":"tvdb://1","matches":[{"mediaType":"show","available":true,"targets":[{"serverId":"s","ratingKey":"show","available":true}]}]}`)
		case "/api/v1/media/show/children":
			fmt.Fprint(w, `{"serverId":"s","parentRatingKey":"show","allLeaves":true,"children":[{"ratingKey":"ep","mediaType":"episode"}]}`)
		case "/api/v1/history":
			fmt.Fprint(w, `{"items":[],"totalCount":0}`)
		case "/api/v1/streams":
			fmt.Fprint(w, `{"streams":[],"totalCount":0}`)
		case "/api/v3/episodefile":
			fmt.Fprint(w, `[{"id":1,"size":1,"dateAdded":"2024-01-01T00:00:00Z"}]`)
		default:
			t.Errorf("unexpected %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	rules, err := compile([]ruleConfig{
		{Name: "ended", Scope: "show", Action: "delete", When: "ended"},
		{Name: "not-ended", Scope: "show", Action: "delete", When: "!ended"},
		{Name: "ordinary", Scope: "show", Action: "delete", When: "true"},
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		status *bool
		want   string
	}{{new(true), "ended,ordinary"}, {new(false), "not-ended,ordinary"}, {nil, "ordinary"}} {
		t.Run(tc.want, func(t *testing.T) {
			a := api{server.URL, "key"}
			i, err := a.showCandidate(t.Context(), arrSeries{ID: 1, TVDBID: 1, Ended: tc.status})
			if err != nil {
				t.Fatal(err)
			}
			s := scanScope{service: &service{miru: a, rules: rules}, parents: make(streamParents), outcomes: map[string]int{}}
			matches, err := s.evaluate(t.Context(), &i, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			names := ""
			for _, r := range matches {
				if names != "" {
					names += ","
				}
				names += r.name
			}
			if names != tc.want {
				t.Fatalf("got %q want %q", names, tc.want)
			}
		})
	}
}

func TestEndedRejectedOutsideShow(t *testing.T) {
	for _, scope := range []string{"movie", "episode"} {
		_, err := compile([]ruleConfig{{Name: "x", Scope: scope, Action: "webhook", When: "!ended"}}, 0)
		if err == nil {
			t.Errorf("accepted ended for %s", scope)
		}
	}
}

func TestShowStatusChangedBeforeDeletion(t *testing.T) {
	writes := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v3/episodefile":
			fmt.Fprint(w, `[{"id":1,"path":"file","size":1,"dateAdded":"2024-01-01T00:00:00Z"}]`)
		case "GET /api/v3/series/1":
			fmt.Fprint(w, `{"id":1,"tvdbId":1,"ended":false}`)
		default:
			writes++
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer server.Close()
	a := api{server.URL, "key"}
	i, err := a.showCandidate(t.Context(), arrSeries{ID: 1, TVDBID: 1, Ended: new(true)})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.remove(t.Context(), i, "delete"); err == nil || writes != 0 {
		t.Fatalf("error %v, writes %d", err, writes)
	}
}
