package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"time"
)

type api struct{ url, key string }

var client = &http.Client{
	Timeout: 30 * time.Second,
	// API keys and webhook credentials belong only to the configured endpoint.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (a api) get(ctx context.Context, path string, out any) error {
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.url+path, nil)
		if err != nil {
			return err
		}
		req.Header.Set("X-Api-Key", a.key)
		retry, err := send(req, out)
		if !retry || attempt == 2 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(200+rand.IntN(200)) * time.Millisecond << attempt):
		}
	}
}

// An interrupted write may have succeeded. Only a new inventory and rule
// evaluation can authorize another attempt.
func (a api) write(ctx context.Context, method, path string, body any) error {
	var data []byte
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, a.url+path, bytes.NewReader(data))
	if err != nil {
		return errors.New("invalid write URL")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method == http.MethodPost {
		if a.key != "" {
			req.Header.Set("Authorization", "Bearer "+a.key)
		}
	} else {
		req.Header.Set("X-Api-Key", a.key)
	}
	_, err = send(req, nil)
	return err
}

type statusError int

func (e statusError) Error() string { return fmt.Sprintf("HTTP %d", e) }

func send(req *http.Request, out any) (bool, error) {
	resp, err := client.Do(req)
	if err != nil {
		// Webhook paths can contain tokens.
		var e *url.Error
		if errors.As(err, &e) {
			err = e.Err
		}
		return true, fmt.Errorf("%s %s: %w", req.Method, req.URL.Host, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode == 429 || resp.StatusCode >= 500, fmt.Errorf("%s %s: %w", req.Method, req.URL.Host, statusError(resp.StatusCode))
	}
	if out == nil {
		_, err = io.Copy(io.Discard, resp.Body)
		return false, err
	}
	dec := json.NewDecoder(resp.Body)
	if err = dec.Decode(out); err != nil {
		return false, fmt.Errorf("decode %s: %w", req.URL.Path, err)
	}
	if dec.Decode(new(any)) != io.EOF {
		return false, fmt.Errorf("trailing data from %s", req.URL.Path)
	}
	return false, nil
}
