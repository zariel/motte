package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCompletedByFileBackedEpisodes(t *testing.T) {
	response := `[{"seriesId":1,"episodeFileId":10,"seasonNumber":0,"episodeNumber":1},{"seriesId":1,"episodeFileId":10,"seasonNumber":1,"episodeNumber":1},{"seriesId":1,"episodeFileId":11,"seasonNumber":1,"episodeNumber":2},{"seriesId":1,"episodeFileId":0,"seasonNumber":1,"episodeNumber":3}]`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/episode" || r.URL.Query().Get("seriesId") != "1" {
			t.Errorf("unexpected request %s", r.URL)
		}
		fmt.Fprint(w, response)
	}))
	defer server.Close()
	a := api{server.URL, "key"}
	i := item{id: 1, files: []arrFile{{ID: 10}, {ID: 11}}}
	zero, one, two := 0, 1, 2
	plays := []play{
		{viewer: "alice", watched: true, season: &zero, episode: &one},
		{viewer: "alice", watched: true, season: &one, episode: &one},
		{viewer: "alice", watched: true, season: &one, episode: &one},
		{viewer: "alice", watched: true, season: &one, episode: &two},
		{viewer: "bob", watched: true, season: &one, episode: &one},
		{viewer: "bob", watched: true, season: &one, episode: &one},
		{viewer: "bob", watched: true, season: &zero, episode: &one},
		{viewer: "bob", watched: false, season: &one, episode: &two},
	}
	required, err := a.episodeFiles(t.Context(), i)
	if err != nil {
		t.Fatal(err)
	}
	got, err := completedBy(required, plays)
	if err != nil || strings.Join(got, ",") != "alice" {
		t.Fatalf("completed %v, error %v", got, err)
	}
	plays[0].viewer = "charlie"
	if got, err := completedBy(required, plays); err != nil || len(got) != 0 {
		t.Fatalf("pooled different viewers or counted replays: %v, %v", got, err)
	}
	plays[0].season = nil
	if _, err := completedBy(required, plays); err == nil {
		t.Fatal("accepted missing play identity")
	}
	response = `[{"seriesId":1,"episodeFileId":10,"seasonNumber":1,"episodeNumber":1}]`
	if _, err := a.episodeFiles(t.Context(), i); err == nil {
		t.Fatal("accepted uncovered file")
	}
}

func TestCompletedByOnlyForShows(t *testing.T) {
	for _, scope := range []string{"movie", "episode"} {
		if _, err := compile([]ruleConfig{{Name: "x", Scope: scope, Action: "webhook", When: "size(completed_by) > 0"}}, 0); err == nil {
			t.Errorf("accepted %s rule", scope)
		}
	}
}

func TestCompletedByUsesCanonicalHistoryAcrossServers(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/episode":
			fmt.Fprint(w, `[{"seriesId":1,"episodeFileId":10,"seasonNumber":1,"episodeNumber":1},{"seriesId":1,"episodeFileId":11,"seasonNumber":1,"episodeNumber":2},{"seriesId":1,"episodeFileId":12,"seasonNumber":1,"episodeNumber":3}]`)
		case "/api/v1/history":
			n := r.URL.Query().Get("serverId")
			fmt.Fprintf(w, `{"totalCount":1,"items":[{"id":%q,"serverId":%q,"ratingKey":%q,"userId":%q,"stoppedAtMs":1000,"isWatched":true,"mediaType":"episode","parentIndex":1,"mediaIndex":%s}]}`, n, n, "key"+n, "raw"+n, n)
		default:
			t.Errorf("unexpected %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	a := api{server.URL, "key"}
	viewers := map[string]string{"raw1": "alice", "raw2": "alice", "raw3": "alice"}
	var plays []play
	for _, id := range []string{"1", "2", "3"} {
		batch, err := a.historyBatch(t.Context(), id, []string{"key" + id}, viewers)
		if err != nil {
			t.Fatal(err)
		}
		plays = append(plays, batch...)
	}
	required, err := a.episodeFiles(t.Context(), item{id: 1, files: []arrFile{{ID: 10}, {ID: 11}, {ID: 12}}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := completedBy(required, plays)
	if err != nil || strings.Join(got, ",") != "alice" {
		t.Fatalf("completed %v error %v", got, err)
	}
}
