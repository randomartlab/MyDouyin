package hg

import (
	"regexp"
	"strings"
)

// Older history files have only titles. Require a complete season suffix on
// at least one title, never a common prefix or an unqualified trailing number.
var seasonSuffix = regexp.MustCompile(`(?i)\s*[(（【]?\s*(第\s*[0-9一二三四五六七八九十百两]+\s*季|season\s*\d+|s\d+)\s*[)）】]?$`)

func seasonBase(title string) (string, bool) {
	title = strings.TrimSpace(title)
	base := seasonSuffix.ReplaceAllString(title, "")
	return strings.Trim(strings.TrimSpace(base), "《》"), base != title
}

// FavoriteResumes maps original shelf IDs to the newest watched season.
// Keep the actual favorite and each season's episode state independent.
func FavoriteResumes(favorites, history []WatchEntry, cached func(string) []Season) map[string]WatchEntry {
	byID := make(map[string]WatchEntry, len(history))
	byAlbum := map[string][]string{}
	type titleMatch struct {
		id       string
		explicit bool
	}
	byTitle := map[string][]titleMatch{}
	linked := map[string][]string{}
	for _, e := range history {
		if e.EpisodeIndex <= 0 || e.SeriesID == "" {
			continue
		}
		id := e.SeriesID
		byID[id] = e
		if e.AlbumID != "" && e.AlbumID != "0" {
			byAlbum[e.AlbumID] = append(byAlbum[e.AlbumID], id)
		}
		if base, explicit := seasonBase(e.Title); base != "" {
			byTitle[base] = append(byTitle[base], titleMatch{id, explicit})
		}
		if cached != nil {
			for _, season := range cached(id) {
				linked[season.SeriesID] = append(linked[season.SeriesID], id)
			}
		}
	}
	out := map[string]WatchEntry{}
	for _, f := range favorites {
		best := byID[f.SeriesID]
		if f.AlbumID == "" || f.AlbumID == "0" {
			f.AlbumID = best.AlbumID
		}
		consider := func(id string) {
			e, ok := byID[id]
			if !ok || (f.AlbumID != "" && e.AlbumID != "" && f.AlbumID != e.AlbumID) {
				return
			}
			if best.SeriesID == "" || e.UpdatedAt.After(best.UpdatedAt) {
				best = e
			}
		}
		for _, id := range byAlbum[f.AlbumID] {
			consider(id)
		}
		for _, id := range linked[f.SeriesID] {
			consider(id)
		}
		if cached != nil {
			for _, season := range cached(f.SeriesID) {
				consider(season.SeriesID)
			}
		}
		base, explicit := seasonBase(f.Title)
		for _, match := range byTitle[base] {
			if explicit || match.explicit {
				consider(match.id)
			}
		}
		if best.SeriesID != "" {
			out[f.SeriesID] = best
		}
	}
	return out
}
