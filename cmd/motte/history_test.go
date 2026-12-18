package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHistoryPagesAndViewers(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/users":
			if r.URL.Query().Get("merged") != "true" || r.URL.Query().Get("includeStats") != "false" {
				t.Error("missing identity query")
			}
			fmt.Fprint(w, `{"users":[{"id":"account","accountId":"account","linkedProfiles":[{"userId":"raw"}]}]}`)
		case "/api/v1/history":
			q := r.URL.Query()
			if q.Get("serverId") != "server" || q.Get("ratingKey") != "item" || q.Get("includeTotal") != "true" || q.Get("pageSize") != "100" {
				t.Error("incorrect scope")
			}
			if q.Get("cursor") == "" {
				fmt.Fprint(w, `{"items":[{"id":"1","serverId":"server","ratingKey":"item","userId":"raw","stoppedAtMs":1000,"isWatched":true}],"totalCount":2,"nextCursor":"next"}`)
			} else {
				fmt.Fprint(w, `{"items":[{"id":"2","serverId":"server","ratingKey":"item","userId":"unlinked","stoppedAtMs":2000,"isWatched":false}],"totalCount":2,"nextCursor":null}`)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	a := api{url: server.URL, key: "key"}
	viewers, err := a.viewers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	plays, err := a.history(context.Background(), []target{{ServerID: "server", RatingKey: "item"}}, viewers)
	if err != nil {
		t.Fatal(err)
	}
	if len(plays) != 2 || plays[0].viewer != "account" || !plays[0].watched || !plays[0].stopped.Equal(time.Unix(1, 0)) || plays[1].viewer != "unlinked" || plays[1].watched {
		t.Fatalf("unexpected plays: %#v", plays)
	}
}

func TestHistoryRejectsIncompleteOrWrongScope(t *testing.T) {
	for _, body := range []string{
		`{"items":[],"totalCount":1}`,
		`{"items":[{"id":"1","serverId":"other","ratingKey":"item","userId":"u","stoppedAtMs":1000,"isWatched":true}],"totalCount":1}`,
		`{"items":[]}`,
	} {
		t.Run(body, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }))
			defer server.Close()
			_, err := (api{url: server.URL, key: "key"}).history(context.Background(), []target{{ServerID: "server", RatingKey: "item"}}, nil)
			if err == nil {
				t.Fatal("accepted incomplete or out-of-scope history")
			}
		})
	}
}

func TestShowHistoryExpandsAndBatches(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/media/show/children" {
			if r.URL.Query().Get("allLeaves") != "true" || r.URL.Query().Get("serverId") != "server" {
				t.Error("incorrect children scope")
			}
			fmt.Fprint(w, `{"serverId":"server","parentRatingKey":"show","allLeaves":true,"children":[`)
			for i := 0; i < 51; i++ {
				if i > 0 {
					fmt.Fprint(w, ",")
				}
				fmt.Fprintf(w, `{"ratingKey":"e%d","mediaType":"episode"}`, i)
			}
			fmt.Fprint(w, `]}`)
			return
		}
		q := r.URL.Query()
		if q.Get("serverId") != "server" || q.Get("grandparentRatingKey") != "" || len(q["ratingKey"]) > 50 || len(q["ratingKey"]) == 0 {
			t.Error("incorrect history scope")
		}
		fmt.Fprintf(w, `{"totalCount":%d,"items":[`, len(q["ratingKey"]))
		for n, key := range q["ratingKey"] {
			if n > 0 {
				fmt.Fprint(w, ",")
			}
			fmt.Fprintf(w, `{"id":%q,"ratingKey":%q,"serverId":"server","userId":%q,"stoppedAtMs":1000,"isWatched":true}`, key, key, key)
		}
		fmt.Fprint(w, `]}`)
	}))
	defer server.Close()
	plays, err := (api{url: server.URL, key: "key"}).history(t.Context(), []target{{ServerID: "server", RatingKey: "show", Kind: "show", Available: true}}, nil)
	if err != nil || len(plays) != 51 {
		t.Fatalf("got %d plays, error %v", len(plays), err)
	}
	seen := map[string]bool{}
	for _, p := range plays {
		seen[p.viewer] = true
	}
	for n := range 51 {
		if !seen[fmt.Sprintf("e%d", n)] {
			t.Errorf("missing play for episode %d", n)
		}
	}
}

func TestShowHistoryRejectsCappedChildren(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"serverId":"server","parentRatingKey":"show","allLeaves":true,"children":[`)
		for i := 0; i < 5000; i++ {
			if i > 0 {
				fmt.Fprint(w, ",")
			}
			fmt.Fprintf(w, `{"ratingKey":"e%d","mediaType":"episode"}`, i)
		}
		fmt.Fprint(w, `]}`)
	}))
	defer server.Close()
	_, err := (api{url: server.URL, key: "key"}).history(context.Background(), []target{{ServerID: "server", RatingKey: "show", Kind: "show", Available: true}}, nil)
	if err == nil {
		t.Fatal("accepted capped children response")
	}
}
