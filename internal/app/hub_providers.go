package app

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/fq"
	"douyin/internal/hg"
	"douyin/internal/hub"
	livepkg "douyin/internal/live"
	"douyin/internal/plugin"
	"douyin/internal/yt"
)

// hubEnsure sets up src's mode without entering it, so the hub can search it
// and load its covers, as entering it the first time would.
func (a *app) hubEnsure(src hub.Source) {
	switch src {
	case hub.TikTok:
		a.ensureTikTokClient()
	case hub.Hongguo:
		a.ensureHG()
	case hub.Bili:
		a.ensureBili()
	case hub.YouTube:
		a.ensureYT()
	case hub.Renren:
		a.ensureRR()
	case hub.TVBox:
		a.ensureTV()
	case hub.Fanqie:
		a.ensureFQ()
	case hub.Live:
		a.ensureLive()
	case hub.Ximalaya:
		a.ensureXM()
	default:
		if m, ok := a.lookupPluginManifest(string(src)); ok {
			a.ensurePlugin(m.ID)
		}
	}
}

// hubProviders are the modes that can answer right now: their client is up,
// and for a history, signed in. Search works signed out on every site.
func (a *app) hubProviders() []hub.Provider {
	var ps []hub.Provider
	if a.c != nil {
		ps = append(ps, dyHubProvider{a: a})
	}
	if a.tt != nil {
		ps = append(ps, ttHubProvider{a: a})
	}
	if a.hg != nil && a.hg.svc != nil {
		h := a.hg
		ps = append(ps, hgHubProvider{svc: h.svc, hist: h.hist,
			cloud: slices.Clone(h.auth.cloudHistory()), read: h.auth.histRead})
	}
	if a.bili != nil && a.bili.svc != nil {
		ps = append(ps, biliHubProvider{a: a, b: a.bili})
	}
	if a.yt != nil && a.yt.svc != nil {
		ps = append(ps, ytHubProvider{a: a, y: a.yt})
	}
	if a.rr != nil && a.rr.svc != nil {
		ps = append(ps, rrHubProvider{a: a, r: a.rr})
	}
	if a.tv != nil && a.tv.svc != nil {
		ps = append(ps, newTVHubProvider(a, a.tv))
	}
	if a.fq != nil && a.fq.svc != nil {
		ps = append(ps, fqHubProvider{svc: a.fq.svc})
	}
	if a.ml != nil && a.ml.service() != nil {
		ps = append(ps, newLiveHubProvider(a))
	}
	if a.xm != nil && a.xm.svc != nil {
		ps = append(ps, xmHubProvider{x: a.xm})
	}
	for _, m := range a.pluginManifests() {
		if id := strings.TrimSpace(m.ID); id != "" {
			p := pluginHubProvider{reg: a.pluginReg, manifest: m}
			if pa := a.plugins[id]; pa != nil {
				p.hist = pa.hist
			}
			if p.hist == nil {
				p.histPath = a.pluginHistoryPath(id)
			}
			ps = append(ps, p)
		}
	}
	return ps
}

// hubHistoryNow runs off the UI thread with providers captured before launch.
func (a *app) hubHistoryNow(ctx context.Context, providers []hub.Provider) []hub.Item {
	local := a.hub.Recent(0)
	server, _ := hub.RecentAll(ctx, providers)
	return a.hub.Visible(hub.Merge(local, server))
}

// dyHubProvider is MyDouyin's (and, swapped in, MyTikTok's) way into the hub.
type dyHubProvider struct{ a *app }

func (p dyHubProvider) Source() hub.Source { return hub.Douyin }

func (p dyHubProvider) Recent(context.Context) ([]hub.Item, error) {
	c := p.a.c
	if c == nil || !p.a.signedIn {
		return nil, nil
	}
	vs, err := c.History()()
	if err != nil {
		return nil, err
	}
	// 观看历史 carries no watch time: its items stay undated, so they fill in
	// metadata and follow the timed ones rather than pass for just watched.
	return dyHubItems(vs, hub.Douyin), nil
}

func (p dyHubProvider) Search(_ context.Context, q string) ([]hub.Item, error) {
	c := p.a.c
	if c == nil {
		return nil, nil
	}
	vs, err := c.SearchGeneralElseVideos(q)()
	if err != nil {
		return nil, err
	}
	return dyHubItems(vs, hub.Douyin), nil
}

func dyHubItems(vs []dy.Video, src hub.Source) []hub.Item {
	out := make([]hub.Item, 0, len(vs))
	for _, v := range vs {
		if src == hub.Douyin && v.Live != nil {
			v = normalizeLiveCardVideo(v)
		}
		if v.ID == "" {
			continue
		}
		out = append(out, hub.Item{
			Source:   src,
			ID:       v.ID,
			Title:    v.Desc,
			Author:   v.Author,
			UID:      v.AuthorUID,
			Cover:    v.Cover,
			Live:     v.Live != nil,
			Duration: v.Duration,
		})
	}
	return out
}

// ttHubProvider serves MyTikTok's search; TikTok has no history API, so its
// timeline comes from the local log alone.
type ttHubProvider struct{ a *app }

func (p ttHubProvider) Source() hub.Source { return hub.TikTok }

func (p ttHubProvider) Recent(context.Context) ([]hub.Item, error) { return nil, nil }

func (p ttHubProvider) Search(_ context.Context, q string) ([]hub.Item, error) {
	if p.a.tt == nil {
		return nil, nil
	}
	vs, err := p.a.tt.Search(q)()
	if err != nil {
		return nil, err
	}
	return dyHubItems(vs, hub.TikTok), nil
}

// Account fields belong to the UI thread. Recent can read the locked local
// store and a snapshot of the signed-in account, including an offline fallback.
type hgHubProvider struct {
	svc   hg.Service
	hist  *hg.HistoryStore
	cloud []hg.CloudProgress
	read  *hgHistoryRead
}

func (p hgHubProvider) Source() hub.Source { return hub.Hongguo }

func (p hgHubProvider) Recent(ctx context.Context) ([]hub.Item, error) {
	if p.read != nil {
		select {
		case <-p.read.done:
			p.cloud = p.read.items
		case <-ctx.Done():
		}
	}
	entries := hgMergeHistory(p.hist, p.cloud)
	out := make([]hub.Item, 0, len(entries))
	for _, e := range entries {
		out = append(out, hgHubItem(e.WatchEntry))
	}
	return out, nil
}

func hgHubItem(e hg.WatchEntry) hub.Item {
	return hub.Item{
		Source:    hub.Hongguo,
		ID:        e.SeriesID,
		Episode:   e.EpisodeIndex,
		Title:     e.Title,
		Author:    "",
		Cover:     e.CoverURL,
		Duration:  e.Duration,
		Progress:  e.Position,
		WatchedAt: e.UpdatedAt,
		RewoundAt: e.RewoundAt,
	}
}

func (p hgHubProvider) Search(ctx context.Context, q string) ([]hub.Item, error) {
	page, err := p.svc.Search(ctx, q, "", hg.SearchAll)
	if err != nil {
		return nil, err
	}
	out := make([]hub.Item, 0, len(page.Items))
	for _, s := range page.Items {
		if s.ID == "" {
			continue
		}
		out = append(out, hub.Item{
			Source: hub.Hongguo,
			ID:     s.ID,
			Title:  s.Title,
			Author: strings.Join(s.Actors, " "),
			Cover:  s.CoverURL,
		})
	}
	return out, nil
}

// biliHubProvider serves MyBili: its search, and its history when signed in.
// A Bangumi episode goes on the timeline as its season, with the episode in
// Ref, so the card reopens it in the Bangumi player.
type biliHubProvider struct {
	a *app
	b *biliApp
}

func (p biliHubProvider) Source() hub.Source { return hub.Bili }

func (p biliHubProvider) Recent(ctx context.Context) ([]hub.Item, error) {
	if !p.b.signedIn {
		return nil, nil
	}
	page, err := p.b.svc.History(ctx, bili.HistoryCursor{})
	if err != nil {
		return nil, err
	}
	out := make([]hub.Item, 0, len(page.Items))
	for _, it := range page.Items {
		pos := it.Progress
		if pos < 0 { // finished
			pos = it.Video.Duration
		}
		item := hub.Item{
			Source:    hub.Bili,
			ID:        it.Video.BVID,
			Title:     it.Video.Title,
			Author:    it.Video.Owner.Name,
			Cover:     it.Video.Cover,
			Duration:  it.Video.Duration,
			Progress:  pos,
			WatchedAt: it.ViewAt,
			Ref:       it.Video.CID, // the part, as biliReportProgress records it
		}
		if it.Business == "pgc" {
			if it.SeasonID <= 0 {
				continue
			}
			item.ID, item.Ref, item.Author = biliSeasonID(it.SeasonID), it.EPID, ""
		}
		if item.ID == "" {
			continue
		}
		out = append(out, item)
	}
	return out, nil
}

// biliSeasonID is a Bangumi season's id on the timeline, one entry for the
// whole season as for a drama: "ss" and the number, as the player names it.
func biliSeasonID(season int64) string { return "ss" + strconv.FormatInt(season, 10) }

// biliSeasonOf reads a season back from biliSeasonID, 0 for a plain video.
func biliSeasonOf(id string) int64 {
	if !strings.HasPrefix(id, "ss") {
		return 0
	}
	n, _ := strconv.ParseInt(id[2:], 10, 64)
	return n
}

func (p biliHubProvider) Search(ctx context.Context, q string) ([]hub.Item, error) {
	vs, _, err := p.b.svc.Search(ctx, q, 1)
	if err != nil {
		return nil, err
	}
	out := make([]hub.Item, 0, len(vs))
	for _, v := range vs {
		if v.BVID == "" {
			continue
		}
		out = append(out, hub.Item{
			Source:   hub.Bili,
			ID:       v.BVID,
			Title:    v.Title,
			Author:   v.Owner.Name,
			Cover:    v.Cover,
			Duration: v.Duration,
		})
	}
	return out, nil
}

// ytHubProvider serves MyYouTube: its search, and its library history when
// signed in. YouTube's feed carries no watch time, so its items stay undated
// and keep the feed's order after the timed ones.
type ytHubProvider struct {
	a *app
	y *ytApp
}

func (p ytHubProvider) Source() hub.Source { return hub.YouTube }

func (p ytHubProvider) Recent(ctx context.Context) ([]hub.Item, error) {
	if !p.y.signedIn {
		return nil, nil
	}
	page, err := p.y.svc.LibraryFeed(ctx, yt.BrowseHistory, "")
	if err != nil {
		return nil, err
	}
	return ytHubItems(page.Items), nil
}

func ytHubItems(vs []yt.Video) []hub.Item {
	out := make([]hub.Item, 0, len(vs))
	for _, v := range vs {
		if v.ID == "" {
			continue
		}
		out = append(out, hub.Item{
			Source:   hub.YouTube,
			ID:       v.ID,
			Title:    v.Title,
			Author:   v.Author,
			Cover:    v.Cover,
			Live:     v.IsLive,
			Duration: time.Duration(v.DurationSec) * time.Second,
		})
	}
	return out
}

func (p ytHubProvider) Search(ctx context.Context, q string) ([]hub.Item, error) {
	page, err := p.y.svc.Search(ctx, q, "")
	if err != nil {
		return nil, err
	}
	return ytHubItems(page.Items), nil
}

// rrHubProvider serves MyRenren: its search, and its server watch history when
// signed in.
type rrHubProvider struct {
	a *app
	r *rrApp
}

func (p rrHubProvider) Source() hub.Source { return hub.Renren }

func (p rrHubProvider) Recent(ctx context.Context) ([]hub.Item, error) {
	if !p.r.signedIn {
		return nil, nil
	}
	page, err := p.r.svc.History(ctx, 1, 50)
	if err != nil {
		return nil, err
	}
	out := make([]hub.Item, 0, len(page.Items))
	for _, it := range page.Items {
		if it.DramaID == "" {
			continue
		}
		ref, _ := strconv.ParseInt(strings.TrimSpace(it.EpisodeSID), 10, 64)
		out = append(out, hub.Item{
			Source:    hub.Renren,
			ID:        it.DramaID,
			Episode:   it.EpisodeNo,
			Ref:       ref,
			Title:     it.Title,
			Cover:     it.CoverURL,
			Duration:  it.Duration,
			Progress:  it.Position,
			WatchedAt: it.UpdatedAt,
		})
	}
	return out, nil
}

func (p rrHubProvider) Search(ctx context.Context, q string) ([]hub.Item, error) {
	page, err := p.r.svc.Search(ctx, q, "", 12)
	if err != nil {
		return nil, err
	}
	out := make([]hub.Item, 0, len(page.Items))
	for _, d := range page.Items {
		if d.ID == "" {
			continue
		}
		meta := strings.TrimSpace(strings.Join(rrNonEmpty(d.Area, d.Year, d.DramaTypeLabel()), " · "))
		out = append(out, hub.Item{
			Source: hub.Renren,
			ID:     d.ID,
			Title:  d.Title,
			Author: meta,
			Cover:  d.CoverURL,
		})
	}
	return out, nil
}

func rrNonEmpty(vals ...string) []string {
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// fqHubProvider serves MyFanqie's built-in novel search. Reading history is
// recorded into hub.Log directly via fqRecordHubProgress when enabled, so
// Recent avoids extra work or network requests.
type fqHubProvider struct {
	svc *fq.Service
}

func (p fqHubProvider) Source() hub.Source { return hub.Fanqie }

func (p fqHubProvider) Recent(context.Context) ([]hub.Item, error) { return nil, nil }

func (p fqHubProvider) Search(ctx context.Context, q string) ([]hub.Item, error) {
	if p.svc == nil {
		return nil, nil
	}
	res, err := p.svc.Search(ctx, q, 0, hubSearchPerSource)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, nil
	}
	out := make([]hub.Item, 0, len(res.Items))
	for _, b := range res.Items {
		id := fqHubEncodeID(b.SourceID, b.BookID)
		if id == "" {
			continue
		}
		out = append(out, hub.Item{
			Source: hub.Fanqie,
			ID:     id,
			Title:  b.Title,
			Author: b.Author,
			Cover:  b.CoverURL,
		})
	}
	return out, nil
}

// liveHubProvider integrates MyLive (hub.Live) with cross-mode history and search:
// Recent returns watch log entries for hub.Live, while Search resolves direct live
// links/commands via livehub.ResolveInput and matches subscribed channels.
type liveHubProvider struct {
	log      *hub.Log
	svc      liveService
	channels []livepkg.Channel
	statuses []livepkg.RoomStatus
}

// Take a UI-thread snapshot before Search runs on a worker.
func newLiveHubProvider(a *app) liveHubProvider {
	l := a.ml
	p := liveHubProvider{log: a.hub, svc: l.service()}
	if l.follows != nil {
		p.channels = l.follows.List()
		p.statuses = make([]livepkg.RoomStatus, len(p.channels))
		for i, ch := range p.channels {
			p.statuses[i], _ = l.roomStatus(ch)
		}
	}
	return p
}

func (p liveHubProvider) Source() hub.Source { return hub.Live }

func (p liveHubProvider) Recent(context.Context) ([]hub.Item, error) {
	if p.log == nil {
		return nil, nil
	}
	var out []hub.Item
	for _, it := range p.log.Recent(0) {
		if it.Source == hub.Live {
			out = append(out, it)
		}
	}
	return out, nil
}

func (p liveHubProvider) Search(ctx context.Context, q string) ([]hub.Item, error) {
	q = strings.TrimSpace(q)
	svc := p.svc
	if q == "" || svc == nil {
		return nil, nil
	}
	seen := map[string]bool{}
	var out []hub.Item

	if resolved, err := svc.ResolveInput(ctx, q, ""); err == nil && resolved.OK && livepkg.IsLivePlatform(resolved.Platform) && resolved.RoomID != "" {
		id := liveEncodeHubID(resolved.Platform, resolved.RoomID, resolved.VideoID)
		title := firstNonEmptyStr(resolved.SuggestedName, livePlatformLabel(resolved.Platform)+" "+resolved.RoomID)
		author := resolved.SuggestedName
		var cover string
		sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		target := firstNonEmptyStr(resolved.VideoID, resolved.RoomID)
		if st, serr := svc.CheckStatus(sctx, resolved.Platform, target); serr == nil {
			title = firstNonEmptyStr(st.Title, st.Anchor, title)
			author = firstNonEmptyStr(st.Anchor, author)
			cover = st.Cover
		}
		cancel()
		seen[liveSearchKey(livepkg.SearchRoom{Platform: resolved.Platform, RoomID: resolved.RoomID, VideoID: resolved.VideoID})] = true
		out = append(out, hub.Item{
			Source: hub.Live,
			ID:     id,
			Title:  title,
			Author: firstNonEmptyStr(author, livePlatformLabel(resolved.Platform)),
			Cover:  cover,
			Live:   true,
		})
	}

	ql := strings.ToLower(q)
	for i, ch := range p.channels {
		if !livepkg.IsLivePlatform(ch.Platform) {
			continue
		}
		id := liveEncodeHubID(ch.Platform, ch.RoomID, "")
		key := liveSearchKey(livepkg.SearchRoom{Platform: ch.Platform, RoomID: ch.RoomID})
		if id == "" || seen[key] {
			continue
		}
		st := p.statuses[i]
		match := strings.Contains(strings.ToLower(ch.Name), ql) ||
			strings.Contains(strings.ToLower(ch.RoomID), ql) ||
			strings.Contains(strings.ToLower(ch.Group), ql) ||
			strings.Contains(strings.ToLower(livePlatformLabel(ch.Platform)), ql) ||
			strings.Contains(strings.ToLower(st.Title), ql) ||
			strings.Contains(strings.ToLower(st.Anchor), ql)
		if !match {
			continue
		}
		seen[key] = true
		out = append(out, hub.Item{
			Source: hub.Live,
			ID:     id,
			Title:  firstNonEmptyStr(st.Title, ch.Name),
			Author: ch.Name,
			Cover:  st.Cover,
			Live:   true,
		})
	}
	return out, nil
}

type xmHubProvider struct {
	x *xmApp
}

func (p xmHubProvider) Source() hub.Source { return hub.Ximalaya }

func (p xmHubProvider) Recent(ctx context.Context) ([]hub.Item, error) {
	if p.x == nil || p.x.svc == nil {
		return nil, nil
	}
	entries, err := p.x.svc.History(ctx, 1, 50)
	if err != nil {
		return nil, err
	}
	out := make([]hub.Item, 0, len(entries))
	for _, e := range entries {
		if e.AlbumID == "" {
			continue
		}
		ref, _ := strconv.ParseInt(strings.TrimSpace(e.TrackID), 10, 64)
		out = append(out, hub.Item{
			Source:    hub.Ximalaya,
			ID:        e.AlbumID,
			Episode:   e.OrderNo,
			Ref:       ref,
			Title:     xmFirstNonEmpty(e.AlbumTitle, e.TrackTitle),
			Author:    e.Author,
			Cover:     e.CoverURL,
			Duration:  time.Duration(e.DurationSec) * time.Second,
			Progress:  time.Duration(e.PositionSec) * time.Second,
			WatchedAt: e.UpdatedAt,
		})
	}
	return out, nil
}

func (p xmHubProvider) Search(ctx context.Context, q string) ([]hub.Item, error) {
	if p.x == nil || p.x.svc == nil {
		return nil, nil
	}
	res, err := p.x.svc.SearchAlbums(ctx, q, 1, hubSearchPerSource)
	if err != nil {
		return nil, err
	}
	out := make([]hub.Item, 0, len(res.Items))
	for _, al := range res.Items {
		if al.ID == "" {
			continue
		}
		out = append(out, hub.Item{
			Source: hub.Ximalaya,
			ID:     al.ID,
			Title:  al.Title,
			Author: al.Author,
			Cover:  al.CoverURL,
		})
	}
	return out, nil
}

type pluginHubProvider struct {
	reg      *plugin.Registry
	manifest plugin.Manifest
	hist     *plugin.HistoryStore
	histPath string
}

func (p pluginHubProvider) Source() hub.Source {
	return hub.Source(strings.TrimSpace(p.manifest.ID))
}

func (p pluginHubProvider) Recent(context.Context) ([]hub.Item, error) {
	hist := p.hist
	if hist == nil {
		if !localFileExists(p.histPath) {
			return nil, nil
		}
		var err error
		hist, err = plugin.NewHistoryStore(p.histPath)
		if err != nil || hist == nil {
			return nil, nil
		}
	}
	entries := hist.List()
	src := p.Source()
	out := make([]hub.Item, 0, len(entries))
	for _, e := range entries {
		if strings.TrimSpace(e.VariantID) == "" {
			continue
		}
		out = append(out, hub.Item{
			Source:    src,
			ID:        e.VariantID,
			Episode:   e.EpisodeNum,
			Title:     pluginFirstNonEmpty(e.Title, e.VariantID),
			Author:    e.Remarks,
			Cover:     e.PosterURL,
			Duration:  pluginSecDuration(e.DurationSec),
			Progress:  pluginSecDuration(e.PositionSec),
			WatchedAt: e.UpdatedAt,
		})
	}
	return out, nil
}

func (p pluginHubProvider) Search(ctx context.Context, q string) ([]hub.Item, error) {
	if p.reg == nil {
		return nil, nil
	}
	id := strings.TrimSpace(p.manifest.ID)
	if id == "" {
		return nil, nil
	}
	if len(p.manifest.Capabilities) > 0 && !p.manifest.HasCapability(plugin.CapSearch) {
		return nil, nil
	}
	inst, err := p.reg.Open(id)
	if err != nil || inst == nil {
		return nil, err
	}
	res, err := inst.BrowseCatalog(ctx, plugin.BrowseQuery{
		Query: strings.TrimSpace(q),
		Page:  1,
		Limit: hubSearchPerSource,
	})
	if err != nil {
		if errors.Is(err, plugin.ErrUnsupported) {
			return nil, nil
		}
		return nil, err
	}
	src := hub.Source(id)
	out := make([]hub.Item, 0, len(res.Cards))
	for _, c := range res.Cards {
		if strings.TrimSpace(c.ID) == "" {
			continue
		}
		meta := strings.TrimSpace(strings.Join(rrNonEmpty(c.Area, pluginKindLabel(c.ContentKind), c.Remarks), " · "))
		out = append(out, hub.Item{
			Source:      src,
			ID:          c.ID,
			Title:       c.Title,
			Author:      meta,
			Cover:       c.PosterURL,
			ContentKind: c.ContentKind,
		})
	}
	return out, nil
}
