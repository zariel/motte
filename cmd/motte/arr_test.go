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

func TestMoviesUseFileMetadata(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v3/movie" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `[
			{"id":11,"title":"Movie","tmdbId":21,"added":"2000-01-01T00:00:00Z","sizeOnDisk":200,"monitored":true,
			 "movieFileId":31,"movieFile":{"id":31,"dateAdded":"2025-08-03T00:00:00Z","size":100}},
			{"id":12,"title":"Missing","tmdbId":22}
		]`)
	}))
	defer server.Close()

	items, err := (api{url: server.URL}).movies(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("got %d candidates, want 1", len(items))
	}
	i := items[0]
	if i.kind != "movie" || i.providerID != 21 || i.id != 11 || i.fileID != 31 || i.size != 100 ||
		!i.added.Equal(time.Date(2025, 8, 3, 0, 0, 0, 0, time.UTC)) || !i.monitored {
		t.Fatalf("unexpected movie candidate %+v", i)
	}
}

func TestEpisodesExcludeSharedFiles(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/series":
			fmt.Fprint(w, `[{"id":2,"title":"Show","tvdbId":212}]`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/episode" &&
			r.URL.Query().Get("seriesId") == "2" && r.URL.Query().Get("includeEpisodeFile") == "true":
			fmt.Fprint(w, `[
				{"id":11,"seriesId":2,"tvdbId":21,"title":"Single","episodeFileId":31,"monitored":true,
				 "episodeFile":{"id":31,"dateAdded":"2025-08-03T00:00:00Z","size":100}},
				{"id":12,"seriesId":2,"tvdbId":22,"title":"First","episodeFileId":32,
				 "episodeFile":{"id":32,"dateAdded":"2025-08-03T00:00:00Z","size":200}},
				{"id":13,"seriesId":2,"tvdbId":23,"title":"Second","episodeFileId":32},
				{"id":14,"seriesId":2,"tvdbId":24,"title":"Missing"}
			]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	items, err := (api{url: server.URL}).episodes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("got %d candidates, want 1", len(items))
	}
	i := items[0]
	if i.kind != "episode" || i.providerID != 21 || i.id != 11 || i.fileID != 31 || i.size != 100 ||
		!i.added.Equal(time.Date(2025, 8, 3, 0, 0, 0, 0, time.UTC)) || !i.monitored {
		t.Fatalf("unexpected episode candidate %+v", i)
	}
}

func TestRemoveRevalidatesFileAndOwnership(t *testing.T) {
	const movie = `{"id":11,"tmdbId":21,"movieFileId":31,"movieFile":{"id":31,"size":100,"path":"/media/movie.mkv","dateAdded":"2025-08-03T00:00:00Z"}}`
	const episode = `{"id":11,"tvdbId":21,"episodeFileId":31,"episodeFile":{"id":31,"size":100,"path":"/media/movie.mkv","dateAdded":"2025-08-03T00:00:00Z"}}`
	for _, tt := range []struct {
		name, kind, action, current, wantDelete string
	}{
		{name: "matching movie file", kind: "movie", current: movie, wantDelete: "/api/v3/moviefile/31"},
		{name: "delete movie and exclude import", kind: "movie", action: "delete", current: movie,
			wantDelete: "/api/v3/movie/11?deleteFiles=true&addImportExclusion=true"},
		{name: "replacement movie", kind: "movie", current: strings.ReplaceAll(movie, "31", "41")},
		{name: "changed metadata", kind: "movie", current: strings.ReplaceAll(movie, "/media/movie.mkv", "/media/other.mkv")},
		{name: "matching episode", kind: "episode", current: "[" + episode + "]", wantDelete: "/api/v3/episodefile/31"},
		{name: "new episode owner", kind: "episode", current: "[" + strings.Replace(episode, `"id":11`, `"id":12`, 1) + "]"},
		{name: "now shared", kind: "episode", current: "[" + episode + `,{"id":12,"tvdbId":22,"episodeFileId":31}]`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			writes := make(chan string, 8)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					writes <- r.Method + " " + r.URL.RequestURI()
					w.WriteHeader(http.StatusOK)
					return
				}
				if tt.kind == "movie" && r.URL.Path == "/api/v3/movie/11" ||
					tt.kind == "episode" && r.URL.Path == "/api/v3/episode" &&
						r.URL.Query().Get("episodeFileId") == "31" && r.URL.Query().Get("includeEpisodeFile") == "true" {
					fmt.Fprint(w, tt.current)
					return
				}
				http.NotFound(w, r)
			}))
			defer server.Close()

			i := item{kind: tt.kind, id: 11, providerID: 21, fileID: 31, size: 100,
				path: "/media/movie.mkv", added: time.Date(2025, 8, 3, 0, 0, 0, 0, time.UTC)}
			action := tt.action
			if action == "" {
				action = "delete-file"
			}
			err := (api{url: server.URL}).remove(t.Context(), i, action)
			if tt.wantDelete == "" {
				if err == nil || len(writes) != 0 {
					t.Fatalf("unsafe candidate returned %v and performed %d writes", err, len(writes))
				}
				return
			}
			if err != nil || len(writes) != 1 {
				t.Fatalf("valid candidate returned %v and performed %d writes", err, len(writes))
			}
			if got := <-writes; got != "DELETE "+tt.wantDelete {
				t.Errorf("unexpected write %q", got)
			}
		})
	}
}

func TestDeleteShowChecksAllFiles(t *testing.T) {
	const show = `{"id":2,"title":"Show","tvdbId":212,"monitored":true}`
	const first = `{"id":22,"dateAdded":"2025-08-03T00:00:00Z","size":200}`
	const latest = `{"id":21,"dateAdded":"2025-08-04T00:00:00Z","size":100}`
	for _, tt := range []struct {
		name, file string
		wantDelete bool
		remapped   bool
	}{
		{name: "unchanged files in different order", file: first, wantDelete: true},
		{name: "renumbered episode with unchanged files", file: first, remapped: true},
		{name: "replaced older file", file: strings.Replace(first, `"id":22`, `"id":23`, 1)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var lists atomic.Int32
			writes := make(chan string, 8)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					writes <- r.Method + " " + r.URL.RequestURI()
					w.WriteHeader(http.StatusOK)
					return
				}
				switch r.URL.Path {
				case "/api/v3/series":
					fmt.Fprint(w, "["+show+"]")
				case "/api/v3/series/2":
					fmt.Fprint(w, show)
				case "/api/v3/episode":
					fmt.Fprint(w, `[{"seriesId":2,"episodeFileId":21,"seasonNumber":1,"episodeNumber":1},{"seriesId":2,"episodeFileId":22,"seasonNumber":1,"episodeNumber":2}]`)
				case "/api/v3/episodefile":
					if r.URL.Query().Get("seriesId") != "2" {
						http.NotFound(w, r)
						return
					}
					if lists.Add(1) == 1 {
						fmt.Fprint(w, "["+first+","+latest+"]")
					} else {
						fmt.Fprint(w, "["+latest+","+tt.file+"]")
					}
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			a := api{url: server.URL}
			items, err := a.shows(t.Context())
			if err != nil || len(items) != 1 {
				t.Fatalf("expected one show, got %v, %v", items, err)
			}
			i := items[0]
			if i.kind != "show" || i.id != 2 || i.providerID != 212 || i.size != 300 ||
				!i.added.Equal(time.Date(2025, 8, 4, 0, 0, 0, 0, time.UTC)) || !i.monitored {
				t.Fatalf("unexpected show candidate %+v", i)
			}

			i.episodes = map[episodeNumber]int{{1, 1}: 21, {1, 2}: 22}
			if tt.remapped {
				i.episodes = map[episodeNumber]int{{1, 1}: 22, {1, 2}: 21}
			}
			err = a.remove(t.Context(), i, "delete")
			if !tt.wantDelete {
				if err == nil || len(writes) != 0 {
					t.Fatalf("changed show returned %v and performed %d writes", err, len(writes))
				}
				return
			}
			if err != nil || len(writes) != 1 {
				t.Fatalf("valid show returned %v and performed %d writes", err, len(writes))
			}
			if got := <-writes; got != "DELETE /api/v3/series/2?deleteFiles=true&addImportListExclusion=true" {
				t.Errorf("unexpected write %q", got)
			}
		})
	}
}
