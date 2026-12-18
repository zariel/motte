package main

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"time"
)

type play struct {
	viewer          string
	stopped         time.Time
	watched         bool
	season, episode *int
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

func (a api) history(ctx context.Context, targets []target, viewers map[string]string) ([]play, error) {
	var plays []play
	// A former episode key can also appear in a synced show listing.
	// Rating keys are unique only within their server.
	seen := make(map[[2]string]bool)
	for _, t := range targets {
		if t.ServerID == "" || t.RatingKey == "" {
			return nil, fmt.Errorf("history requires server and rating key")
		}
		keys := []string{t.RatingKey}
		if t.Kind == "show" && t.Available {
			var err error
			keys, err = a.episodeKeys(ctx, t)
			if err != nil {
				return nil, err
			}
		}

		keys = slices.DeleteFunc(keys, func(key string) bool {
			id := [2]string{t.ServerID, key}
			duplicate := seen[id]
			seen[id] = true
			return duplicate
		})
		for batch := range slices.Chunk(keys, 50) {
			items, err := a.historyBatch(ctx, t.ServerID, batch, viewers)
			if err != nil {
				return nil, err
			}
			plays = append(plays, items...)
		}
	}
	return plays, nil
}

func (a api) episodeKeys(ctx context.Context, t target) ([]string, error) {
	// Miru checks for a completed deep sync when serving cached leaves.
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
	var keys []string
	seen := make(map[string]bool)
	for _, child := range *children.Children {
		if child.RatingKey == "" || child.MediaType != "episode" || seen[child.RatingKey] {
			return nil, fmt.Errorf("invalid show child %q", child.RatingKey)
		}
		seen[child.RatingKey] = true
		keys = append(keys, child.RatingKey)
	}
	return keys, nil
}

func (a api) historyBatch(ctx context.Context, serverID string, keys []string, viewers map[string]string) ([]play, error) {
	query := url.Values{"serverId": {serverID}, "pageSize": {"100"}, "includeTotal": {"true"}}
	query["ratingKey"] = keys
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
				ID                      string `json:"id"`
				MediaType               string
				ParentIndex, MediaIndex *int
				ServerID                string `json:"serverId"`
				RatingKey               string `json:"ratingKey"`
				UserID                  string `json:"userId"`
				Stopped                 *int64 `json:"stoppedAtMs"`
				Watched                 *bool  `json:"isWatched"`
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
			if item.ID == "" || seenItems[item.ID] || item.ServerID != serverID || item.RatingKey == "" || item.UserID == "" || item.Stopped == nil || *item.Stopped <= 0 || item.Watched == nil {
				return nil, fmt.Errorf("invalid or duplicate history item %q", item.ID)
			}
			if !allowed[item.RatingKey] {
				return nil, fmt.Errorf("unexpected history key %q", item.RatingKey)
			}
			seenItems[item.ID] = true
			viewer := item.UserID
			if canonical, ok := viewers[viewer]; ok {
				viewer = canonical
			}
			p := play{viewer: viewer, stopped: time.UnixMilli(*item.Stopped), watched: *item.Watched}
			if item.MediaType == "episode" {
				p.season, p.episode = item.ParentIndex, item.MediaIndex
			}
			plays = append(plays, p)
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
