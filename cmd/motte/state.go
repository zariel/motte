package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type eligibility struct {
	Since     time.Time `json:"since"`
	Delivered bool      `json:"delivered,omitempty"`
}

type state struct {
	Version int                    `json:"version"`
	Matches map[string]eligibility `json:"matches"`
}

func readState(path string) (state, error) {
	var st state
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return state{1, map[string]eligibility{}}, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return st, err
	}
	if st.Version != 1 || st.Matches == nil {
		return st, fmt.Errorf("invalid state or unsupported version %d", st.Version)
	}
	for _, v := range st.Matches {
		if v.Since.IsZero() {
			return st, errors.New("missing eligibility timestamp")
		}
	}
	return st, nil
}

func (st state) save(path string) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".motte-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = json.NewEncoder(f).Encode(st); err == nil {
		err = f.Sync()
	}
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	// A restart must see a complete generation of the grace timers.
	return os.Rename(f.Name(), path)
}

func (s *service) matchKey(i item, r rule) string {
	// A new rule, source or file must earn its own grace period.
	h := sha256.New()
	fmt.Fprintf(h, "%q %q %q %q %x %d %d %q %q %d %d", s.miru.url, s.manager(i.kind).url, i.kind, r.name, r.hash, i.id, i.fileID, i.guid(), i.path, i.size, i.added.UnixNano())
	if r.action == "webhook" {
		fmt.Fprintf(h, " %q", s.webhook.url)
	}
	for _, f := range i.files {
		fmt.Fprintf(h, " %d %q %d %d", f.ID, f.Path, f.Size, f.DateAdded.UnixNano())
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}
