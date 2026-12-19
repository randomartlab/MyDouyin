package livehub

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"douyin/internal/live"
)

// biliFollowPages bounds the Bilibili list of followed rooms on air, 20 a
// page: 200 rooms.
const biliFollowPages = 10

// AccountFollows asks each platform's signed-in account which rooms it
// follows are on air now (#767). Platforms answer on their own: one failing
// (a proxy refusing the connection, an expired login) keeps the others'.
// The answers come in the order of the platforms asked.
func (h *Hub) AccountFollows(ctx context.Context) []live.AccountFollows {
	asks := []struct {
		platform live.Platform
		ask      func(context.Context) live.AccountFollows
	}{
		{live.PlatformHuya, h.huyaFollows},
		{live.PlatformDouyu, h.douyuFollows},
		{live.PlatformBili, h.biliFollows},
		{live.PlatformDouyin, h.douyinFollows},
	}
	// Only explicitly registered desktop platforms can extend account sync.
	// The default TV/IPTV hub keeps its original four platform answers.
	var desktop []live.Platform
	for platform := range h.providers {
		if live.IsDesktopOnly(platform) {
			desktop = append(desktop, platform)
		}
	}
	sort.Slice(desktop, func(i, j int) bool { return desktop[i] < desktop[j] })
	for _, platform := range desktop {
		if provider, ok := h.providers[platform].(interface {
			AccountFollows(context.Context) live.AccountFollows
		}); ok {
			asks = append(asks, struct {
				platform live.Platform
				ask      func(context.Context) live.AccountFollows
			}{platform, provider.AccountFollows})
		}
	}
	out := make([]live.AccountFollows, len(asks))
	var wg sync.WaitGroup
	for i, a := range asks {
		wg.Go(func() {
			res := a.ask(ctx)
			res.Platform = a.platform
			if res.Err != nil {
				res.Sync, res.Rooms = live.FollowFailed, nil
			}
			out[i] = res
		})
	}
	wg.Wait()
	return out
}

// huyaFollows: Huya's follow list (huyauserui.getUserSubscribeToInfoList)
// is only served over its binary Tars protocol, which this client does not
// speak, so a signed-in Huya account is reported as unsupported.
func (h *Hub) huyaFollows(context.Context) live.AccountFollows {
	if h.huyaCookies == nil || strings.TrimSpace(h.huyaCookies()) == "" {
		return live.AccountFollows{Sync: live.FollowSignedOut}
	}
	return live.AccountFollows{Sync: live.FollowUnsupported}
}

func (h *Hub) douyuFollows(ctx context.Context) live.AccountFollows {
	if h.douyu == nil || !h.douyu.SignedIn() {
		return live.AccountFollows{Sync: live.FollowSignedOut}
	}
	rooms, err := h.douyu.FollowedLive(ctx)
	return live.AccountFollows{Sync: live.FollowSynced, Rooms: rooms, Err: err}
}

func (h *Hub) biliFollows(ctx context.Context) live.AccountFollows {
	if h.bili == nil || !h.bili.LoggedIn() {
		return live.AccountFollows{Sync: live.FollowSignedOut}
	}
	var rooms []live.RoomStatus
	now := time.Now()
	for page := 1; page <= biliFollowPages; page++ {
		rows, more, err := h.bili.LiveFollowing(ctx, page)
		if err != nil {
			return live.AccountFollows{Err: err}
		}
		for _, r := range rows {
			id := strconv.FormatInt(r.RoomID, 10)
			rooms = append(rooms, live.RoomStatus{
				Platform:   live.PlatformBili,
				RoomID:     id,
				RealRoomID: id,
				Title:      r.Title,
				Anchor:     r.UName,
				Category:   firstNonEmpty(r.AreaName, r.ParentAreaName),
				Cover:      r.Cover,
				Avatar:     r.Face,
				State:      live.StateLive,
				CheckedAt:  now,
			})
		}
		if !more {
			break
		}
	}
	return live.AccountFollows{Sync: live.FollowSynced, Rooms: rooms}
}

func (h *Hub) douyinFollows(ctx context.Context) live.AccountFollows {
	if h.dy == nil || !h.dy.SignedIn() {
		return live.AccountFollows{Sync: live.FollowSignedOut}
	}
	videos, err := h.dy.FollowLiveContext(ctx)
	if err != nil {
		return live.AccountFollows{Err: err}
	}
	now := time.Now()
	rooms := make([]live.RoomStatus, 0, len(videos))
	for _, v := range videos {
		rooms = append(rooms, live.RoomStatus{
			Platform:   live.PlatformDouyin,
			RoomID:     v.Live.WebRID,
			RealRoomID: v.Live.RoomID,
			Title:      v.Desc,
			Anchor:     v.Author,
			Cover:      v.Cover,
			Avatar:     v.Avatar,
			State:      live.StateLive,
			CheckedAt:  now,
		})
	}
	return live.AccountFollows{Sync: live.FollowSynced, Rooms: rooms}
}
