package main

import (
	"context"
	"fmt"
	"net/url"
	"time"
)

type play struct {
	viewer  string
	stopped time.Time
	watched bool
}

func (a api) viewers(ctx context.Context) (map[string]string, error) {
	var response struct {
		Users *[]struct {
			ID             string  `json:"id"`
			AccountID      *string `json:"accountId"`
			LinkedProfiles []struct {
				UserID string `json:"userId"`
			} `json:"linkedProfiles"`
		} `json:"users"`
	}
	if err := a.get(ctx, "/api/v1/users?merged=true&includeStats=false", &response); err != nil {
		return nil, err
	}
	if response.Users == nil {
		return nil, fmt.Errorf("users response missing users")
	}
	result := make(map[string]string)
	for _, user := range *response.Users {
		if user.ID == "" {
			return nil, fmt.Errorf("user missing id")
		}
		if user.AccountID != nil && (*user.AccountID == "" || *user.AccountID != user.ID || len(user.LinkedProfiles) == 0) {
			return nil, fmt.Errorf("invalid linked account %q", user.ID)
		}
		for _, profile := range user.LinkedProfiles {
			if profile.UserID == "" {
				return nil, fmt.Errorf("profile missing user id")
			}
			if existing, ok := result[profile.UserID]; ok && existing != user.ID {
				return nil, fmt.Errorf("profile %q has conflicting accounts", profile.UserID)
			}
			result[profile.UserID] = user.ID
		}
	}
	return result, nil
}

func (a api) history(ctx context.Context, t target, viewers map[string]string) ([]play, error) {
	if t.ServerID == "" || t.RatingKey == "" {
		return nil, fmt.Errorf("history requires server and rating key")
	}
	keys := []string{t.RatingKey}
	if t.Kind == "show" {
		// The show history filter can silently truncate the expanded keys
		// (hononeko/miru#496). Check the separate children limit before batching.
		if !t.Available {
			return nil, fmt.Errorf("cannot expand unavailable show")
		}
		var children struct {
			ServerID  string `json:"serverId"`
			Parent    string `json:"parentRatingKey"`
			AllLeaves *bool  `json:"allLeaves"`
			Children  *[]struct {
				RatingKey string `json:"ratingKey"`
				MediaType string `json:"mediaType"`
			} `json:"children"`
		}
		query := url.Values{"serverId": {t.ServerID}, "allLeaves": {"true"}}
		if err := a.get(ctx, "/api/v1/media/"+url.PathEscape(t.RatingKey)+"/children?"+query.Encode(), &children); err != nil {
			return nil, err
		}
		if children.ServerID != t.ServerID || children.Parent != t.RatingKey ||
			children.AllLeaves == nil || !*children.AllLeaves ||
			children.Children == nil || len(*children.Children) == 0 || len(*children.Children) >= 5000 {
			return nil, fmt.Errorf("incomplete show children")
		}
		keys = nil
		seen := make(map[string]bool)
		for _, child := range *children.Children {
			if child.RatingKey == "" || child.MediaType != "episode" || seen[child.RatingKey] {
				return nil, fmt.Errorf("invalid show child %q", child.RatingKey)
			}
			seen[child.RatingKey] = true
			keys = append(keys, child.RatingKey)
		}
	}
	var plays []play
	for len(keys) > 0 {
		n := min(len(keys), 50)
		batch, err := a.historyBatch(ctx, t.ServerID, keys[:n], viewers)
		if err != nil {
			return nil, err
		}
		plays = append(plays, batch...)
		keys = keys[n:]
	}
	return plays, nil
}

func (a api) historyBatch(ctx context.Context, serverID string, keys []string, viewers map[string]string) ([]play, error) {
	query := url.Values{"serverId": {serverID}, "pageSize": {"100"}, "includeTotal": {"true"}, "ratingKey": keys}
	allowed := make(map[string]bool, len(keys))
	for _, key := range keys {
		allowed[key] = true
	}
	var plays []play
	var total *int
	seenCursors := make(map[string]bool)
	seenItems := make(map[string]bool)
	for {
		var response struct {
			Items *[]struct {
				ID        string `json:"id"`
				ServerID  string `json:"serverId"`
				RatingKey string `json:"ratingKey"`
				UserID    string `json:"userId"`
				Stopped   *int64 `json:"stoppedAtMs"`
				Watched   *bool  `json:"isWatched"`
			} `json:"items"`
			Total *int    `json:"totalCount"`
			Next  *string `json:"nextCursor"`
		}
		if err := a.get(ctx, "/api/v1/history?"+query.Encode(), &response); err != nil {
			return nil, err
		}
		if response.Items == nil || response.Total == nil || *response.Total < 0 {
			return nil, fmt.Errorf("history response incomplete")
		}
		if total == nil {
			total = response.Total
		} else if *total != *response.Total {
			return nil, fmt.Errorf("history total changed")
		}
		for _, item := range *response.Items {
			if item.ID == "" || seenItems[item.ID] || item.ServerID != serverID || !allowed[item.RatingKey] || item.UserID == "" || item.Stopped == nil || *item.Stopped <= 0 || item.Watched == nil {
				return nil, fmt.Errorf("invalid or duplicate history item %q", item.ID)
			}
			seenItems[item.ID] = true
			viewer := item.UserID
			if canonical, ok := viewers[viewer]; ok {
				viewer = canonical
			}
			plays = append(plays, play{viewer: viewer, stopped: time.UnixMilli(*item.Stopped), watched: *item.Watched})
		}
		if len(plays) > *total {
			return nil, fmt.Errorf("history exceeds total")
		}
		if response.Next == nil || *response.Next == "" {
			if len(plays) != *total {
				return nil, fmt.Errorf("history incomplete: got %d of %d", len(plays), *total)
			}
			return plays, nil
		}
		if len(*response.Items) == 0 || seenCursors[*response.Next] || len(plays) >= *total {
			return nil, fmt.Errorf("invalid history cursor")
		}
		seenCursors[*response.Next] = true
		query.Set("cursor", *response.Next)
	}
}
