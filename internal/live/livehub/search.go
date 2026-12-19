package livehub

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"douyin/internal/dy"
	"douyin/internal/live"
)

// Search queries a single platform or all configured providers concurrently,
// interleaving live broadcasts first.
// If Douyin requires verification (dy.ErrVerify) or login (dy.ErrNeedLogin),
// that actionable error is returned alongside any partial results from sibling
// platforms so the caller can display partial results immediately and trigger
// verification or sign-in.
func (h *Hub) Search(ctx context.Context, keyword string, platform live.Platform) ([]live.SearchRoom, error) {
	kw := strings.TrimSpace(keyword)
	if kw == "" {
		return nil, nil
	}

	var targets []live.Platform
	if live.IsLivePlatform(platform) {
		targets = []live.Platform{platform}
	} else {
		targets = []live.Platform{
			live.PlatformHuya,
			live.PlatformDouyu,
			live.PlatformBili,
			live.PlatformDouyin,
		}
		if h.twitchReachable() {
			targets = append(targets, live.PlatformTwitch)
		}
		if h.providers[live.PlatformYouTube] != nil {
			targets = append(targets, live.PlatformYouTube)
		}
	}

	perPlatformLimit := 10
	if len(targets) == 1 {
		perPlatformLimit = 20
	}

	results := make([][]live.SearchRoom, len(targets))
	errs := make([]error, len(targets))

	var wg sync.WaitGroup
	for i, plat := range targets {
		wg.Add(1)
		go func(idx int, p live.Platform) {
			defer wg.Done()
			budget := 15 * time.Second
			if p == live.PlatformTwitch && len(targets) > 1 {
				budget = twitchSearchBudget
			} else if p == live.PlatformYouTube && len(targets) > 1 {
				budget = 5 * time.Second
			}
			pctx, cancel := context.WithTimeout(ctx, budget)
			defer cancel()
			rooms, err := h.searchPlatform(pctx, p, kw, perPlatformLimit)
			results[idx] = rooms
			errs[idx] = err
			if p == live.PlatformTwitch && ctx.Err() == nil {
				h.noteTwitchReach(err)
			}
		}(i, plat)
	}
	wg.Wait()

	var actionableErr error
	for _, err := range errs {
		if errors.Is(err, dy.ErrVerify) || errors.Is(err, dy.ErrNeedLogin) {
			actionableErr = err
			break
		}
	}

	// Interleave live rooms first across platforms, followed by offline rooms.
	var liveOut, otherOut []live.SearchRoom
	maxLen := 0
	for _, list := range results {
		if len(list) > maxLen {
			maxLen = len(list)
		}
	}
	seen := map[string]bool{}
	for col := range maxLen {
		for pIdx := range results {
			if col >= len(results[pIdx]) {
				continue
			}
			rm := results[pIdx][col]
			if rm.RoomID == "" {
				continue
			}
			dedup := string(rm.Platform) + ":" + strings.ToLower(rm.RoomID)
			if rm.Platform == live.PlatformYouTube {
				dedup = string(rm.Platform) + ":" + rm.RoomID + ":" + rm.VideoID
			}
			if seen[dedup] {
				continue
			}
			seen[dedup] = true
			if rm.State == live.StateLive || rm.State == live.StateReplay {
				liveOut = append(liveOut, rm)
			} else {
				otherOut = append(otherOut, rm)
			}
		}
	}

	combined := append(liveOut, otherOut...)
	if len(combined) > 0 {
		return combined, actionableErr
	}
	if actionableErr != nil {
		return nil, actionableErr
	}
	if len(targets) == 1 && errs[0] != nil {
		return nil, errs[0]
	}
	for _, err := range errs {
		if err != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, nil
}

// Twitch is often out of reach without a proxy. A search of every platform
// gives it a short budget, and leaves it out for a while once it couldn't be
// reached, so the other platforms' results don't wait on it; asking Twitch
// alone always tries.
const (
	twitchSearchBudget   = 3 * time.Second
	twitchUnreachableFor = 10 * time.Minute
)

func (h *Hub) twitchReachable() bool {
	h.twitchMu.Lock()
	defer h.twitchMu.Unlock()
	return !time.Now().Before(h.twitchDownUntil)
}

func (h *Hub) noteTwitchReach(err error) {
	h.twitchMu.Lock()
	defer h.twitchMu.Unlock()
	h.twitchDownUntil = time.Time{}
	if err != nil {
		h.twitchDownUntil = time.Now().Add(twitchUnreachableFor)
	}
}

func (h *Hub) searchPlatform(ctx context.Context, p live.Platform, kw string, limit int) ([]live.SearchRoom, error) {
	if s, ok := h.providers[p].(interface {
		Search(context.Context, string, int) ([]live.SearchRoom, error)
	}); ok {
		return s.Search(ctx, kw, limit)
	}
	switch p {
	case live.PlatformHuya:
		if h.huya == nil {
			return nil, nil
		}
		return h.huya.SearchRooms(ctx, kw, limit)

	case live.PlatformDouyu:
		if h.douyu == nil {
			return nil, nil
		}
		return h.douyu.SearchRooms(ctx, kw, limit)

	case live.PlatformTwitch:
		return h.twitch.SearchRooms(ctx, kw, limit)

	case live.PlatformBili:
		if h.bili == nil {
			return nil, nil
		}
		rooms, _, err := h.bili.SearchLive(ctx, kw, 1)
		if err != nil {
			return nil, err
		}
		out := make([]live.SearchRoom, 0, min(limit, len(rooms)))
		for _, r := range rooms {
			if r.RoomID <= 0 {
				continue
			}
			out = append(out, live.SearchRoom{
				Platform: live.PlatformBili,
				RoomID:   strconv.FormatInt(r.RoomID, 10),
				Title:    firstNonEmpty(r.Title, r.UName),
				Anchor:   r.UName,
				Category: r.AreaName,
				Cover:    r.Cover,
				Avatar:   r.Face,
				Online:   r.Online,
				State:    mapBiliLiveState(r.LiveStatus),
			})
			if len(out) >= limit {
				break
			}
		}
		return out, nil

	case live.PlatformDouyin:
		if h.dy == nil {
			return nil, nil
		}
		type dyRes struct {
			rooms []live.SearchRoom
			err   error
		}
		ch := make(chan dyRes, 1)
		go func() {
			videos, err := h.dy.SearchLive(kw)()
			seenRID := map[string]bool{}
			var out []live.SearchRoom
			appendVideoRoom := func(v dy.Video) {
				if v.Live == nil || len(out) >= limit {
					return
				}
				rid := firstNonEmpty(v.Live.WebRID, v.Live.RoomID)
				if rid == "" || seenRID[rid] {
					return
				}
				seenRID[rid] = true
				st := live.StateLive
				if v.Live.Ended {
					st = live.StateOffline
				}
				out = append(out, live.SearchRoom{
					Platform: live.PlatformDouyin,
					RoomID:   rid,
					Title:    firstNonEmpty(v.Desc, v.Author),
					Anchor:   v.Author,
					Cover:    firstNonEmpty(v.Cover, v.Poster),
					Avatar:   v.Avatar,
					Online:   int64(v.Likes),
					State:    st,
				})
			}
			for _, v := range videos {
				appendVideoRoom(v)
			}
			// Also check user search so streamers whose live room title doesn't repeat
			// their English handle or nickname (e.g. "ishowspeed") still match when on air.
			if len(out) < limit && !errors.Is(err, dy.ErrVerify) && !errors.Is(err, dy.ErrNeedLogin) {
				if users, uerr := h.dy.SearchUsers(kw); uerr == nil {
					for _, u := range users {
						if u.Live != nil {
							appendVideoRoom(*u.Live)
						}
					}
				} else if err == nil && len(out) == 0 {
					err = uerr
				}
			}
			if len(out) > 0 {
				ch <- dyRes{rooms: out}
				return
			}
			ch <- dyRes{err: err}
		}()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case res := <-ch:
			return res.rooms, res.err
		}
	}
	return nil, nil
}
