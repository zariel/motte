package main

import (
	"context"
	"fmt"
	"slices"
)

type episodeNumber struct{ season, number int }

func (a api) episodeFiles(ctx context.Context, i item) (map[episodeNumber]int, error) {
	episodes, err := a.seriesEpisodes(ctx, i.id)
	if err != nil {
		return nil, err
	}
	files := make(map[int]bool, len(i.files))
	for _, file := range i.files {
		files[file.ID] = false
	}
	required := map[episodeNumber]int{}
	for _, episode := range episodes {
		if episode.EpisodeFileID == 0 {
			continue
		}
		if episode.SeriesID != i.id || episode.SeasonNumber == nil || *episode.SeasonNumber < 0 || episode.EpisodeNumber == nil || *episode.EpisodeNumber <= 0 {
			return nil, fmt.Errorf("incomplete episode identity")
		}
		if _, ok := files[episode.EpisodeFileID]; !ok {
			return nil, fmt.Errorf("episode references unexpected file")
		}
		key := episodeNumber{*episode.SeasonNumber, *episode.EpisodeNumber}
		if required[key] != 0 {
			return nil, fmt.Errorf("duplicate episode identity")
		}
		required[key] = episode.EpisodeFileID
		files[episode.EpisodeFileID] = true
	}
	if len(required) == 0 {
		return nil, fmt.Errorf("no file-backed episodes")
	}
	for _, covered := range files {
		if !covered {
			return nil, fmt.Errorf("file has no episode")
		}
	}
	return required, nil
}

func completedBy(required map[episodeNumber]int, plays []play) ([]string, error) {
	watched := map[string]map[episodeNumber]bool{}
	for _, p := range plays {
		if !p.watched {
			continue
		}
		if p.season == nil || p.episode == nil || *p.season < 0 || *p.episode <= 0 {
			return nil, fmt.Errorf("watched episode has no identity")
		}
		key := episodeNumber{*p.season, *p.episode}
		if required[key] == 0 {
			continue
		}
		if watched[p.viewer] == nil {
			watched[p.viewer] = map[episodeNumber]bool{}
		}
		watched[p.viewer][key] = true
	}
	var completed []string
	for viewer, episodes := range watched {
		if len(episodes) == len(required) {
			completed = append(completed, viewer)
		}
	}
	slices.Sort(completed)
	return completed, nil
}
