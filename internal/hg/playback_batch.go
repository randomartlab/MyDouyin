package hg

import (
	"strconv"
	"time"
)

const playbackBatchSize = 5

func (c *Client) rememberEpisodes(eps []Episode) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.nextEpisode == nil || len(c.nextEpisode)+len(eps) > maxContentTypes {
		c.nextEpisode = make(map[string]string)
	}
	for i, ep := range eps {
		delete(c.nextEpisode, ep.ID)
		if ep.ID != "" && i+1 < len(eps) && ep.ContentType == eps[i+1].ContentType && len(c.nextEpisode) < maxContentTypes {
			c.nextEpisode[ep.ID] = eps[i+1].ID
		}
	}
}

func (c *Client) playbackIDs(id, ct string) []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	ids := []string{id}
	for len(ids) < playbackBatchSize {
		id = c.nextEpisode[id]
		if id == "" || strconv.Itoa(c.contentTypes[id]) != ct {
			break
		}
		ids = append(ids, id)
	}
	return ids
}

// Only unused neighbours are kept. A fresh resolve after a CDN error must
// never return the same broken URL from the cache.
type playbackBatch struct {
	deviceID string
	cfg      PlaybackConfig
	until    time.Time
	pending  map[string]Playback
}

func newPlaybackBatch(models playbackModels, ids []string, deviceID string, cfg PlaybackConfig) playbackBatch {
	b := playbackBatch{deviceID: deviceID, cfg: cfg, until: time.Now().Add(15 * time.Minute), pending: make(map[string]Playback)}
	for _, id := range ids {
		pb, _, err := models.episode(id, true)
		if err == nil && HasDecodableStream(pb) {
			b.pending[id] = pb
		}
	}
	return b
}

func (b *playbackBatch) take(id, deviceID string, cfg PlaybackConfig, now time.Time) (Playback, bool) {
	pb, ok := b.pending[id]
	if !ok {
		return Playback{}, false
	}
	delete(b.pending, id)
	if b.deviceID != deviceID || !b.cfg.Equal(cfg) || !now.Before(b.until) || IsExpired(pb, now) {
		return Playback{}, false
	}
	return pb, true
}
