package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestShowGraceIgnoresUnrelatedEpisodeStream(t *testing.T) {
	// Blocking every show on the server clears A's grace even when only B is playing.
	// Reusing a stream list or looking up the same episode for each show also violates the scan contract.
	var scanNumber, streamCalls, detailsCalls atomic.Int32
	events := make(chan string, 4)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v3/series":
			fmt.Fprint(w, `[{"id":1,"tvdbId":101},{"id":2,"tvdbId":102}]`)
		case "GET /api/v3/episodefile":
			fmt.Fprint(w, `[{"id":1,"dateAdded":"2024-01-01T00:00:00Z","size":100}]`)
		case "GET /api/v1/servers":
			fmt.Fprint(w, `{"servers":[{"id":"p"}]}`)
		case "GET /api/v1/users":
			fmt.Fprint(w, `{"users":[]}`)
		case "GET /api/v1/media/resolve":
			guid := r.URL.Query().Get("guid")
			key := map[string]string{"tvdb://101": "A", "tvdb://102": "B"}[guid]
			fmt.Fprintf(w, `{"guid":%q,"matches":[{"mediaType":"show","available":true,"targets":[{"serverId":"p","ratingKey":%q,"available":true}]}]}`, guid, key)
		case "GET /api/v1/media/A/children", "GET /api/v1/media/B/children":
			key := strings.Split(r.URL.Path, "/")[4]
			fmt.Fprintf(w, `{"serverId":"p","parentRatingKey":%q,"allLeaves":true,"children":[{"ratingKey":%q,"mediaType":"episode"}]}`, key, key+"1")
		case "GET /api/v1/history":
			fmt.Fprint(w, `{"items":[],"totalCount":0}`)
		case "GET /api/v1/streams":
			streamCalls.Add(1)
			if scanNumber.Load() == 0 {
				fmt.Fprint(w, `{"totalCount":0,"streams":[]}`)
			} else {
				fmt.Fprint(w, `{"totalCount":1,"streams":[{"serverId":"p","media":{"ratingKey":"B1","mediaType":"episode"}}]}`)
			}
		case "GET /api/v1/media/B1":
			detailsCalls.Add(1)
			if r.URL.Query().Get("serverId") != "p" {
				t.Error("episode detail lookup missing server")
			}
			fmt.Fprint(w, `{"serverId":"p","ratingKey":"B1","mediaType":"episode","grandparentRatingKey":"B"}`)
		case "POST /":
			var event struct{ GUID string }
			if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
				t.Error(err)
			}
			events <- event.GUID
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	})

	s := scanService(t, `[[rules]]
name = "shows"
scope = "show"
action = "webhook"
grace = "1h"
when = "true"
`, handler)
	for scan := range 3 {
		scanNumber.Store(int32(scan))
		if err := s.scan(t.Context(), func() time.Time {
			return time.Date(2025, 1, 1, scan, 0, 0, 0, time.UTC)
		}); err != nil {
			t.Fatal(err)
		}
		if scan == 1 {
			if len(events) != 1 {
				t.Fatalf("expected only show A to retain grace and deliver a webhook, got %d events", len(events))
			}
			if got := <-events; got != "tvdb://101" {
				t.Fatalf("unexpected webhook for %s", got)
			}
		} else if len(events) != 0 {
			t.Fatalf("unexpected delivery on scan %d", scan)
		}
		if got := detailsCalls.Load(); got != int32(scan) {
			t.Fatalf("after scan %d, got %d details requests, want %d", scan, got, scan)
		}
		if got := streamCalls.Load(); got != int32(2*(scan+1)) {
			t.Fatalf("after scan %d, got %d streams requests, want %d", scan, got, 2*(scan+1))
		}
	}
}

func TestActiveShowStreamParent(t *testing.T) {
	const episode = `{"totalCount":1,"streams":[{"serverId":"p","media":{"ratingKey":"episode","mediaType":"episode"}}]}`
	const detail = `{"serverId":"p","ratingKey":"episode","mediaType":"episode","grandparentRatingKey":"show"}`
	const otherEpisode = `{"serverId":"q","media":{"ratingKey":"episode","mediaType":"episode"}}`
	tests := []struct {
		name, streams, details string
		detailsStatus, lookups int
		active                 bool
	}{
		{name: "matching parent", streams: episode, details: detail, lookups: 1, active: true},
		{name: "other parent", streams: episode, details: strings.Replace(detail, `"show"`, `"other"`, 1), lookups: 1},
		{name: "missing parent", streams: episode, details: strings.Replace(detail, `"show"`, "null", 1), lookups: 1, active: true},
		{name: "unavailable details", streams: episode, detailsStatus: http.StatusNotFound, lookups: 1, active: true},
		{name: "details for wrong server", streams: episode, details: strings.Replace(detail, `"p"`, `"q"`, 1), lookups: 1, active: true},
		{name: "other server with unknown parent", streams: `{"totalCount":1,"streams":[` + otherEpisode + `]}`},
		{name: "other server with same show key", streams: `{"totalCount":1,"streams":[{"serverId":"q","media":{"ratingKey":"show","mediaType":"show"}}]}`},
		{name: "known parent skips lookup", streams: `{"totalCount":1,"streams":[{"serverId":"p","media":{"ratingKey":"episode","mediaType":"episode","grandparentRatingKey":"show"}}]}`, active: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var lookups atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/streams":
					fmt.Fprint(w, tt.streams)
				case "/api/v1/media/episode":
					lookups.Add(1)
					if tt.detailsStatus != 0 {
						w.WriteHeader(tt.detailsStatus)
					}
					fmt.Fprint(w, tt.details)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			a := api{url: server.URL}
			parents := make(streamParents)
			for range 2 {
				active, err := a.active(t.Context(), []target{{ServerID: "p", RatingKey: "show", Kind: "show"}}, parents)
				if err != nil || active != tt.active {
					t.Fatalf("active = %v, %v, want %v and no error", active, err, tt.active)
				}
			}
			if got := int(lookups.Load()); got != tt.lookups {
				t.Errorf("got %d detail requests, want %d", got, tt.lookups)
			}
		})
	}
}

func TestActiveRejectsIncompleteStreams(t *testing.T) {
	// An early match cannot hide a malformed stream later in the same response.
	const match = `{"serverId":"p","media":{"ratingKey":"show","mediaType":"show"}}`
	for name, body := range map[string]string{
		"total mismatch": `{"totalCount":2,"streams":[` + match + `]}`,
		"missing server": `{"totalCount":2,"streams":[` + match + `,{"media":{"ratingKey":"other","mediaType":"episode"}}]}`,
		"missing key":    `{"totalCount":1,"streams":[{"serverId":"p","media":{"mediaType":"episode"}}]}`,
		"missing type":   `{"totalCount":1,"streams":[{"serverId":"p","media":{"ratingKey":"other"}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, body)
			}))
			defer server.Close()
			a := api{url: server.URL}
			if _, err := a.active(t.Context(), []target{{ServerID: "p", RatingKey: "show", Kind: "show"}}, make(streamParents)); err == nil {
				t.Fatal("accepted incomplete streams")
			}
		})
	}
}
