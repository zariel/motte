package main

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"time"
)

type item struct {
	kind, title, path      string
	id, fileID, providerID int
	showTMDBID             int
	showIMDBID             string
	added                  time.Time
	size                   int64
	monitored              bool
	ended                  *bool
	files                  []arrFile
	episodes               map[episodeNumber]int
}

type arrFile struct {
	ID        int       `json:"id"`
	DateAdded time.Time `json:"dateAdded"`
	Path      string    `json:"path"`
	Size      int64     `json:"size"`
}

type arrMovie struct {
	ID          int      `json:"id"`
	TMDBID      int      `json:"tmdbId"`
	Title       string   `json:"title"`
	MovieFileID int      `json:"movieFileId"`
	MovieFile   *arrFile `json:"movieFile"`
	Monitored   bool     `json:"monitored"`
}

func (m arrMovie) candidate() item {
	return item{kind: "movie", title: m.Title, path: m.MovieFile.Path, id: m.ID, fileID: m.MovieFile.ID,
		providerID: m.TMDBID, added: m.MovieFile.DateAdded, size: m.MovieFile.Size, monitored: m.Monitored}
}

func (a api) movies(ctx context.Context) ([]item, error) {
	var movies []arrMovie
	if err := a.get(ctx, "/api/v3/movie?excludeLocalCovers=true", &movies); err != nil {
		return nil, err
	}

	var items []item
	for _, movie := range movies {
		if movie.ID <= 0 || movie.TMDBID <= 0 || movie.MovieFileID <= 0 || movie.MovieFile == nil ||
			movie.MovieFile.ID != movie.MovieFileID || movie.MovieFile.DateAdded.IsZero() || movie.MovieFile.Size < 0 {
			continue
		}
		items = append(items, movie.candidate())
	}
	return items, nil
}

type arrSeries struct {
	ID        int    `json:"id"`
	TVDBID    int    `json:"tvdbId"`
	TMDBID    int    `json:"tmdbId"`
	IMDBID    string `json:"imdbId"`
	Title     string `json:"title"`
	Path      string `json:"path"`
	Monitored bool   `json:"monitored"`
	Ended     *bool  `json:"ended"`
}

func (a api) series(ctx context.Context) ([]arrSeries, error) {
	var series []arrSeries
	err := a.get(ctx, "/api/v3/series", &series)
	return series, err
}

func (a api) showCandidate(ctx context.Context, show arrSeries) (item, error) {
	i := item{kind: "show", title: show.Title, path: show.Path, id: show.ID, providerID: show.TVDBID,
		showTMDBID: show.TMDBID, showIMDBID: show.IMDBID, monitored: show.Monitored, ended: show.Ended}
	if err := a.get(ctx, fmt.Sprintf("/api/v3/episodefile?seriesId=%d", show.ID), &i.files); err != nil {
		return item{}, err
	}

	slices.SortFunc(i.files, func(a, b arrFile) int { return cmp.Compare(a.ID, b.ID) })
	for n, file := range i.files {
		if file.ID <= 0 || (n > 0 && file.ID == i.files[n-1].ID) || file.DateAdded.IsZero() ||
			file.Size < 0 || file.Size > math.MaxInt64-i.size {
			return item{}, fmt.Errorf("invalid file metadata for show %d", show.ID)
		}
		i.size += file.Size
		if file.DateAdded.After(i.added) {
			i.added = file.DateAdded
		}
	}
	return i, nil
}

func (a api) shows(ctx context.Context) ([]item, error) {
	series, err := a.series(ctx)
	if err != nil {
		return nil, err
	}
	var items []item
	for _, show := range series {
		if show.ID <= 0 || show.TVDBID <= 0 {
			continue
		}
		i, err := a.showCandidate(ctx, show)
		if err != nil {
			return nil, err
		}
		if len(i.files) > 0 {
			items = append(items, i)
		}
	}
	return items, nil
}

type arrEpisode struct {
	ID            int      `json:"id"`
	TVDBID        int      `json:"tvdbId"`
	SeriesID      int      `json:"seriesId"`
	Title         string   `json:"title"`
	EpisodeFileID int      `json:"episodeFileId"`
	EpisodeFile   *arrFile `json:"episodeFile"`
	Monitored     bool     `json:"monitored"`
	SeasonNumber  *int     `json:"seasonNumber"`
	EpisodeNumber *int     `json:"episodeNumber"`
}

func (e arrEpisode) candidate() item {
	return item{kind: "episode", title: e.Title, path: e.EpisodeFile.Path, id: e.ID, fileID: e.EpisodeFile.ID,
		providerID: e.TVDBID, added: e.EpisodeFile.DateAdded, size: e.EpisodeFile.Size, monitored: e.Monitored}
}

func (a api) seriesEpisodes(ctx context.Context, id int) ([]arrEpisode, error) {
	var episodes []arrEpisode
	err := a.get(ctx, fmt.Sprintf("/api/v3/episode?seriesId=%d&includeEpisodeFile=true", id), &episodes)
	return episodes, err
}

func (a api) episodes(ctx context.Context) ([]item, error) {
	series, err := a.series(ctx)
	if err != nil {
		return nil, err
	}

	var items []item
	for _, show := range series {
		if show.ID <= 0 {
			continue
		}
		episodes, err := a.seriesEpisodes(ctx, show.ID)
		if err != nil {
			return nil, fmt.Errorf("list episodes for series %d: %w", show.ID, err)
		}

		// Count references before filtering episodes so an ineligible episode still protects its shared file.
		refs := make(map[int]int)
		for _, episode := range episodes {
			refs[episode.EpisodeFileID]++
		}
		for _, episode := range episodes {
			if episode.ID <= 0 || episode.TVDBID <= 0 || episode.SeriesID != show.ID || episode.EpisodeFileID <= 0 ||
				refs[episode.EpisodeFileID] != 1 || episode.EpisodeFile == nil || episode.EpisodeFile.ID != episode.EpisodeFileID ||
				episode.EpisodeFile.DateAdded.IsZero() || episode.EpisodeFile.Size < 0 {
				continue
			}
			i := episode.candidate()
			i.title = show.Title + " - " + i.title
			items = append(items, i)
		}
	}
	return items, nil
}

func (a api) remove(ctx context.Context, i item, action string) error {
	if i.id <= 0 || i.providerID <= 0 || (i.kind != "show" && i.fileID <= 0) {
		return fmt.Errorf("invalid identity for %s %d with file ID %d", i.kind, i.id, i.fileID)
	}

	var current item
	var deletePath string
	switch i.kind {
	case "movie":
		path := fmt.Sprintf("/api/v3/movie/%d", i.id)
		switch action {
		case "delete":
			deletePath = path + "?deleteFiles=true&addImportExclusion=true"
		case "delete-file":
			deletePath = fmt.Sprintf("/api/v3/moviefile/%d", i.fileID)
		default:
			return fmt.Errorf("unsupported movie action %q", action)
		}

		var movie arrMovie
		if err := a.get(ctx, path, &movie); err != nil {
			return err
		}
		if movie.MovieFileID != i.fileID || movie.MovieFile == nil {
			return fmt.Errorf("movie %d no longer has file %d", i.id, i.fileID)
		}
		current = movie.candidate()
	case "episode":
		if action != "delete-file" {
			return fmt.Errorf("unsupported episode action %q", action)
		}
		var episodes []arrEpisode
		if err := a.get(ctx, fmt.Sprintf("/api/v3/episode?episodeFileId=%d&includeEpisodeFile=true", i.fileID), &episodes); err != nil {
			return err
		}
		if len(episodes) != 1 || episodes[0].EpisodeFileID != i.fileID || episodes[0].EpisodeFile == nil {
			return fmt.Errorf("file %d is missing or no longer belongs to exactly one episode", i.fileID)
		}
		current = episodes[0].candidate()
		deletePath = fmt.Sprintf("/api/v3/episodefile/%d", i.fileID)
	case "show":
		if action != "delete" {
			return fmt.Errorf("unsupported show action %q", action)
		}
		path := fmt.Sprintf("/api/v3/series/%d", i.id)
		var show arrSeries
		if err := a.get(ctx, path, &show); err != nil {
			return err
		}
		if show.ID != i.id || show.TVDBID != i.providerID || show.TMDBID != i.showTMDBID || show.IMDBID != i.showIMDBID {
			return fmt.Errorf("show %d changed identity since inventory", i.id)
		}
		var err error
		current, err = a.showCandidate(ctx, show)
		if err != nil {
			return err
		}
		if (i.ended == nil) != (current.ended == nil) || (i.ended != nil && *i.ended != *current.ended) {
			return fmt.Errorf("show %d status changed since inventory", i.id)
		}
		if len(i.files) == 0 || !slices.EqualFunc(i.files, current.files, func(a, b arrFile) bool {
			return a.ID == b.ID && a.Path == b.Path && a.Size == b.Size && a.DateAdded.Equal(b.DateAdded)
		}) {
			return fmt.Errorf("show %d files changed since inventory", i.id)
		}
		if i.episodes != nil {
			episodes, err := a.episodeFiles(ctx, current)
			if err != nil {
				return err
			}
			if !maps.Equal(episodes, i.episodes) {
				return fmt.Errorf("show %d episode assignments changed since evaluation", i.id)
			}
		}
		deletePath = path + "?deleteFiles=true&addImportListExclusion=true"
	default:
		return fmt.Errorf("unknown item kind %q", i.kind)
	}

	// The API has no conditional deletion. Recheck the selected identity and file metadata immediately before writing.
	if current.id != i.id || current.fileID != i.fileID || current.providerID != i.providerID ||
		current.path != i.path || current.size != i.size || !current.added.Equal(i.added) || current.monitored != i.monitored {
		return fmt.Errorf("%s %d or its file metadata changed since inventory", i.kind, i.id)
	}
	return a.write(ctx, http.MethodDelete, deletePath, nil)
}
