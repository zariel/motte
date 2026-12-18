package main

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"time"
)

type target struct {
	ServerID  string
	RatingKey string
	Available bool
	Kind      string `json:"-"`
}

func (i item) guid() string {
	scheme := "tvdb"
	if i.kind == "movie" {
		scheme = "tmdb"
	}
	return scheme + "://" + strconv.Itoa(i.providerID)
}

func (a api) resolve(ctx context.Context, i item) ([]target, error) {
	// Miru may index a show only under its primary provider. The TVDB
	// identifier remains canonical for rules, receipts and grace timers.
	guids := []string{i.guid()}
	if i.kind == "show" {
		if i.showTMDBID > 0 {
			guids = append(guids, "tmdb://"+strconv.Itoa(i.showTMDBID))
		}
		if i.showIMDBID != "" {
			guids = append(guids, "imdb://"+i.showIMDBID)
		}
	}

	var targets []target
	var availability map[[2]string]bool
	for _, guid := range guids {
		var data struct {
			GUID    string
			Matches []struct {
				MediaType string
				Available bool
				Targets   []target
			}
		}
		q := url.Values{"guid": {guid}, "mediaType": {i.kind}}
		if err := a.get(ctx, "/api/v1/media/resolve?"+q.Encode(), &data); err != nil {
			return nil, err
		}
		if data.GUID != guid || data.Matches == nil {
			return nil, fmt.Errorf("invalid resolution for %s", guid)
		}
		if len(data.Matches) == 0 {
			continue
		}
		if len(data.Matches) != 1 {
			return nil, nil
		}
		m := data.Matches[0]
		if m.MediaType != i.kind || !m.Available {
			return nil, nil
		}
		seen := map[[2]string]bool{}
		live := false
		for n, t := range m.Targets {
			k := [2]string{t.ServerID, t.RatingKey}
			if _, duplicate := seen[k]; t.ServerID == "" || t.RatingKey == "" || duplicate {
				return nil, fmt.Errorf("invalid Miru target for %s", guid)
			}
			seen[k] = t.Available
			live = live || t.Available
			m.Targets[n].Kind = i.kind
		}
		if !live {
			return nil, nil
		}
		if availability != nil && !maps.Equal(availability, seen) {
			return nil, nil
		}
		availability = seen
		targets = m.Targets
	}
	// Non-live keys can identify episodes retained only in playback history.
	return targets, nil
}

type streamParents map[[2]string]string

func (a api) active(ctx context.Context, targets []target, parents streamParents) (bool, error) {
	var data struct {
		TotalCount *int
		Streams    []struct {
			ServerID string
			Media    struct{ RatingKey, GrandparentRatingKey, MediaType string }
		}
	}
	if err := a.get(ctx, "/api/v1/streams", &data); err != nil {
		return false, err
	}
	if data.TotalCount == nil || data.Streams == nil || len(data.Streams) != *data.TotalCount {
		return false, fmt.Errorf("incomplete stream list")
	}
	for _, stream := range data.Streams {
		if stream.ServerID == "" || stream.Media.RatingKey == "" || stream.Media.MediaType == "" {
			return false, fmt.Errorf("incomplete active stream")
		}
	}
	for _, stream := range data.Streams {
		for _, t := range targets {
			if t.ServerID != stream.ServerID {
				continue
			}
			if stream.Media.RatingKey == t.RatingKey {
				return true, nil
			}
			if t.Kind == "show" && stream.Media.MediaType == "episode" {
				parent := stream.Media.GrandparentRatingKey
				if parent == "" {
					parent = a.episodeParent(ctx, parents, stream.ServerID, stream.Media.RatingKey)
				}
				if parent == "" || parent == t.RatingKey {
					return true, nil
				}
			}
		}
	}
	return false, nil
}

func (a api) episodeParent(ctx context.Context, parents streamParents, serverID, ratingKey string) string {
	key := [2]string{serverID, ratingKey}
	if parent, cached := parents[key]; cached {
		return parent
	}

	var details struct{ ServerID, RatingKey, MediaType, GrandparentRatingKey string }
	err := a.get(ctx, mediaDetailsPath(serverID, ratingKey), &details)
	// Unknown parentage protects all shows on this server for the rest of this scan.
	if err != nil || details.ServerID != serverID || details.RatingKey != ratingKey || details.MediaType != "episode" {
		parents[key] = ""
	} else {
		parents[key] = details.GrandparentRatingKey
	}
	return parents[key]
}

func mediaDetailsPath(serverID, ratingKey string) string {
	return "/api/v1/media/" + url.PathEscape(ratingKey) + "?serverId=" + url.QueryEscape(serverID)
}

type requestInfo struct {
	ids       []string
	requested time.Time
	available time.Time
}

func (a api) requests(ctx context.Context, targets []target, viewers map[string]string) (requestInfo, error) {
	ids := map[string]bool{}
	var info requestInfo
	allAvailable := true
	for _, t := range targets {
		if !t.Available {
			continue
		}
		var details struct {
			ServerID, RatingKey, MediaType string
			Seerr                          struct {
				Requests []struct {
					RequesterMatched             bool
					MiruUserID, MiruAccountID    string
					RequestedAtMs, AvailableAtMs int64
					MediaStatus                  string
				}
			}
		}
		path := mediaDetailsPath(t.ServerID, t.RatingKey)
		if err := a.get(ctx, path, &details); err != nil {
			return requestInfo{}, err
		}
		if details.ServerID != t.ServerID || details.RatingKey != t.RatingKey || details.MediaType != t.Kind {
			return requestInfo{}, fmt.Errorf("wrong media details")
		}
		// Missing request provenance cannot justify a negative requester test.
		if len(details.Seerr.Requests) == 0 {
			return requestInfo{}, nil
		}
		for _, r := range details.Seerr.Requests {
			id := cmp.Or(r.MiruAccountID, viewers[r.MiruUserID], r.MiruUserID)
			if !r.RequesterMatched || id == "" || r.RequestedAtMs <= 0 {
				return requestInfo{}, nil
			}
			ids[id] = true
			if at := time.UnixMilli(r.RequestedAtMs); at.After(info.requested) {
				info.requested = at
			}
			if r.AvailableAtMs <= 0 || (r.MediaStatus != "available" && r.MediaStatus != "partially_available") {
				allAvailable = false
			} else if at := time.UnixMilli(r.AvailableAtMs); at.After(info.available) {
				info.available = at
			}
		}
	}
	info.ids = slices.Sorted(maps.Keys(ids))
	// An incomplete set of availability timestamps cannot establish the latest one.
	if !allAvailable {
		info.available = time.Time{}
	}
	return info, nil
}
