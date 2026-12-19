package hg

import (
	"context"
	"slices"
)

// PreferCloudProgressRecord reports whether cand should replace cur when two
// cloud history rows refer to the same series across pages or book types:
// the further row, the newer of two at the same point (#1026).
func PreferCloudProgressRecord(cand, cur CloudProgress) bool {
	if Ahead(cand.EpisodeIndex, cand.Position, cur.EpisodeIndex, cur.Position) {
		return true
	}
	if Ahead(cur.EpisodeIndex, cur.Position, cand.EpisodeIndex, cand.Position) {
		return false
	}
	return cand.UpdatedAt.After(cur.UpdatedAt)
}

// MergeCloudProgressRecords picks the better of two cloud rows for the same
// series and preserves any non-empty metadata from the other row.
func MergeCloudProgressRecords(cur, cand CloudProgress) CloudProgress {
	best, other := cur, cand
	if PreferCloudProgressRecord(cand, cur) {
		best, other = cand, cur
	}
	best.Series = fillSeries(best.Series, other.Series)
	if best.EpisodeCount == 0 {
		best.EpisodeCount = other.EpisodeCount
	}
	if best.Series.EpisodeCount == 0 {
		best.Series.EpisodeCount = best.EpisodeCount
	}
	if best.EpisodeID == "" && best.EpisodeIndex == other.EpisodeIndex {
		best.EpisodeID = other.EpisodeID
	}
	if best.Duration == 0 && best.EpisodeIndex == other.EpisodeIndex {
		best.Duration = other.Duration
	}
	if best.BookType == 0 {
		best.BookType = other.BookType
	}
	return best
}

// ReadCloudHistory pages through the account's history of series, long-form
// albums, and single videos; the newest row of a series wins. Albums and
// single videos are extra: when they fail to load, the series still count.
func ReadCloudHistory(ctx context.Context, api interface {
	CloudHistory(ctx context.Context, bookType, offset, limit int) (CloudHistoryPage, error)
}) ([]CloudProgress, error) {
	const (
		pageSize   = 100
		historyCap = 2000
	)
	var out []CloudProgress
	at := map[string]int{}
	for _, bookType := range []int{BookTypeSeries, BookTypeAlbum, BookTypeSingle} {
		read := 0
		for offset := 0; read < historyCap; {
			page, err := api.CloudHistory(ctx, bookType, offset, pageSize)
			if err != nil {
				if bookType == BookTypeSeries && read == 0 {
					return nil, err
				}
				break
			}
			read += len(page.Items)
			for _, p := range page.Items {
				if i, ok := at[p.Series.ID]; !ok {
					at[p.Series.ID] = len(out)
					out = append(out, p)
				} else {
					out[i] = MergeCloudProgressRecords(out[i], p)
				}
			}
			if !page.HasMore || page.NextOffset <= offset {
				break
			}
			offset = page.NextOffset
		}
	}
	slices.SortStableFunc(out, func(x, y CloudProgress) int { return y.UpdatedAt.Compare(x.UpdatedAt) })
	return out, nil
}
