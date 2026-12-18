package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"testing"
)

// Exercise the CLI's actual stderr handler and exit status in isolation.
func TestMotteCLI(t *testing.T) {
	if arg := os.Getenv("MOTTE_TEST_FLAG"); arg != "" {
		flag.CommandLine = flag.NewFlagSet("motte", flag.ExitOnError)
		os.Args = []string{"motte", arg}
		main()
		os.Exit(0)
	}
}

func runCLI(t *testing.T, arg string) ([]byte, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestMotteCLI$")
	cmd.Env = append(os.Environ(), "MOTTE_TEST_FLAG="+arg)
	var logs bytes.Buffer
	cmd.Stderr = &logs
	err := cmd.Run()
	return logs.Bytes(), err
}

func TestLogLevelCheck(t *testing.T) {
	configEnvironment(t, "log_level = \"trace\"\n"+configBase+movieHook)
	t.Setenv("MOTTE_WEBHOOK_URL", "https://receiver.example")
	if logs, err := runCLI(t, "-check"); err == nil || !bytes.Contains(logs, []byte("log_level")) {
		t.Fatalf("invalid level: %v %s", err, logs)
	}
	t.Setenv("MOTTE_LOG_LEVEL", "warn")
	if logs, err := runCLI(t, "-check"); err != nil {
		t.Fatalf("valid override: %v %s", err, logs)
	}
}

func TestDryRunSkipLogs(t *testing.T) {
	// A generic debug line without the rule cannot identify a requester skip.
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v3/movie", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "[")
		for n := 1; n <= 3; n++ {
			if n > 1 {
				fmt.Fprint(w, ",")
			}
			fmt.Fprintf(w, `{"id":%[1]d,"title":"Movie %[1]d","tmdbId":%[1]d,"movieFileId":%[1]d,"movieFile":{"id":%[1]d,"dateAdded":"2024-01-01T00:00:00Z"}}`, n)
		}
		fmt.Fprint(w, "]")
	})
	mux.HandleFunc("GET /api/v1/media/resolve", func(w http.ResponseWriter, r *http.Request) {
		guid := r.URL.Query().Get("guid")
		if guid == "tmdb://1" {
			fmt.Fprintf(w, `{"guid":%q,"matches":[]}`, guid)
			return
		}
		fmt.Fprintf(w, `{"guid":%q,"matches":[{"mediaType":"movie","available":true,"targets":[{"serverId":"s","ratingKey":%q,"available":true}]}]}`, guid, guid[len("tmdb://"):])
	})
	mux.HandleFunc("GET /api/v1/media/{key}", func(w http.ResponseWriter, r *http.Request) {
		key := r.PathValue("key")
		requests := "[]"
		if key == "2" {
			requests = `[{"requesterMatched":true,"miruUserId":"user","requestedAtMs":1000}]`
		}
		fmt.Fprintf(w, `{"serverId":"s","ratingKey":%q,"mediaType":"movie","seerr":{"requests":%s}}`, key, requests)
	})
	mux.HandleFunc("GET /api/v1/streams", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"totalCount":1,"streams":[{"serverId":"s","media":{"ratingKey":"2","mediaType":"movie"}}]}`)
	})

	movieScan(t, movieHook+`
[[rules]]
name="requested"
scope="movie"
when="requesters.size() > 0"
action="delete"
`, mux)
	t.Setenv("MOTTE_DRY_RUN", "true")

	for _, debug := range []bool{false, true} {
		if debug {
			t.Setenv("MOTTE_LOG_LEVEL", "debug")
		}
		logs, err := runCLI(t, "-once")
		if err != nil {
			t.Fatalf("dry run failed %v %s", err, logs)
		}

		var summaries, skips int
		seen := map[string]bool{}
		for _, line := range bytes.Split(bytes.TrimSpace(logs), []byte("\n")) {
			var e struct {
				Level, Scope, Title, GUID, Rule, Reason string
				ID                                      int
				FileID                                  int `json:"file_id"`
				Outcomes                                map[string]int
			}
			if err := json.Unmarshal(line, &e); err != nil {
				t.Fatal(err)
			}
			if e.Outcomes != nil {
				summaries++
				if e.Level != "INFO" || e.Scope != "movie" {
					t.Fatalf("summary %s", line)
				}
				for _, reason := range []string{"unresolved", "active", "no_request_identity", "dry_run"} {
					if e.Outcomes[reason] != 1 {
						t.Fatalf("wrong count for %s in %s", reason, line)
					}
				}
			}
			if e.Reason == "" {
				continue
			}
			skips++
			want := map[string]int{"unresolved": 1, "active": 2, "no_request_identity": 3}[e.Reason]
			if !debug || want == 0 || seen[e.Reason] || e.Level != "DEBUG" || e.Scope != "movie" ||
				e.ID != want || e.FileID != want || e.Title != fmt.Sprintf("Movie %d", want) ||
				e.GUID != fmt.Sprintf("tmdb://%d", want) || (want == 3 && e.Rule != "requested") {
				t.Fatalf("unexpected skip %s", line)
			}
			seen[e.Reason] = true
		}
		if summaries != 1 || debug && skips != 3 {
			t.Fatalf("debug=%v got %s", debug, logs)
		}
	}
}
