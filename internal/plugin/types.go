// Package plugin defines the cross-platform plugin manifest, typed media
// domain contract, watch-history store, and pure-Go moejs plugin host shared
// by internal/core, internal/app, and internal/companiond.
package plugin

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	GroupShortVideo     = "short_video"
	GroupHongguo        = "hongguo"
	GroupVideoCommunity = "video_community"
	GroupVODDrama       = "vod_drama"
	GroupLiveHub        = "live_hub"
	GroupReadListen     = "read_listen"
)

const (
	CapHome       = "home"
	CapCatalog    = "catalog"
	CapShortDrama = "short_drama"
	CapCalendar   = "calendar"
	CapDetail     = "detail"
	CapSearch     = "search"
	CapSuggest    = "suggest"
	CapDanmaku    = "danmaku"
	CapAISearch   = "ai_search"
	CapCookieAuth = "cookie_auth"
	CapWebLogin   = "web_login"
	// CapQRLogin declares the plugin can drive a native QR-code login flow
	// (qrStart/qrPoll hooks) surfaced through the mode's QR auth endpoints.
	CapQRLogin = "qr_login"
	// CapComments declares the plugin serves a comment list (comments hook).
	CapComments = "comments"
	// CapCommentPost declares the plugin can publish comments (postComment hook).
	CapCommentPost = "comment_post"
	// CapInteract declares the plugin can like and collect a work and follow
	// its author for the signed-in account (interact hook).
	CapInteract = "interact"
	// CapReader declares the plugin serves long-form text chapters
	// (readChapter/saveChapterProgress hooks) surfaced through the mode's
	// chapter endpoints.
	CapReader = "reader"
	// CapAudio declares the plugin's works are listened to (radio, podcasts,
	// music): the desktop shows its library and history as audio.
	CapAudio = "audio"
	// CapPlayerTranscript declares the plugin supplies transcript policy for
	// the host's video digest player extension.
	CapPlayerTranscript = "player_transcript_v1"
)

// knownCapabilities lists every capability this host implements. Plugins
// declaring anything else require a newer MyDouyin.
var knownCapabilities = []string{
	CapHome,
	CapCatalog,
	CapShortDrama,
	CapCalendar,
	CapDetail,
	CapSearch,
	CapSuggest,
	CapDanmaku,
	CapAISearch,
	CapCookieAuth,
	CapWebLogin,
	CapQRLogin,
	CapComments,
	CapCommentPost,
	CapInteract,
	CapReader,
	CapAudio,
	CapPlayerTranscript,
}

// RuntimeConfig configures network and persistence paths for one plugin instance.
type RuntimeConfig struct {
	BaseURL    string // optional override of Manifest.Network.BaseURL (e.g. httptest server)
	ProfileDir string // directory holding <id>-session.json and <id>-history.json ("" for in-memory)
	ProxyURL   string // optional outbound HTTP/SOCKS5 proxy URL
	Direct     bool   // true bypasses ProxyURL and uses direct/system proxy
}

type NetworkPolicy struct {
	LoginURL     string   `json:"loginUrl,omitempty"`
	BaseURL      string   `json:"baseUrl,omitempty"`
	ProxyPolicy  string   `json:"proxyPolicy,omitempty"` // "direct", "proxy", "system"
	AllowedHosts []string `json:"allowedHosts,omitempty"`
	ImageReferer string   `json:"imageReferer,omitempty"`
}

type RouteSpec struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	ProviderID string `json:"providerId,omitempty"`
}

type FilterOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type FilterGroup struct {
	Key     string         `json:"key"`
	Label   string         `json:"label"`
	Options []FilterOption `json:"options"`
}

type ChannelSpec struct {
	ID      string        `json:"id"`
	Title   string        `json:"title"`
	Kind    string        `json:"kind"` // "shelves", "grid", "short_feed"
	Filters []FilterGroup `json:"filters,omitempty"`
}

type OpenMatcher struct {
	URLHosts          []string `json:"urlHosts,omitempty"`
	IDPattern         string   `json:"idPattern,omitempty"`
	IDQueryParams     []string `json:"idQueryParams,omitempty"`
	SearchQueryParams []string `json:"searchQueryParams,omitempty"`
}

type Manifest struct {
	ID            string   `json:"id"`
	Version       string   `json:"version,omitempty"`
	MinAppVersion string   `json:"minAppVersion,omitempty"`
	Name          string   `json:"name"`
	Label         string   `json:"label"`
	Aliases       []string `json:"aliases,omitempty"`
	Group         string   `json:"group,omitempty"`
	AccentColor   string   `json:"accentColor,omitempty"`
	IsVertical    bool     `json:"isVertical,omitempty"`
	HomePreload   bool     `json:"homePreload,omitempty"`
	// Layout "waterfall" (LayoutWaterfall): the desktop shows the plugin's
	// channels in its sidebar and their notes as a masonry of covers, as
	// xiaohongshu.com does.
	Layout           string         `json:"layout,omitempty"`
	Entry            string         `json:"entry,omitempty"`
	Icon             string         `json:"icon,omitempty"`
	IconPNG          string         `json:"iconPng,omitempty"`
	Network          NetworkPolicy  `json:"network,omitempty"`
	Capabilities     []string       `json:"capabilities,omitempty"`
	Channels         []ChannelSpec  `json:"channels,omitempty"`
	Routes           []RouteSpec    `json:"routes,omitempty"`
	CatalogFilters   []FilterGroup  `json:"catalogFilters,omitempty"`
	ShortSortOptions []FilterOption `json:"shortSortOptions,omitempty"`
	CalendarKinds    []FilterOption `json:"calendarKinds,omitempty"`
	AIExamplePrompts []string       `json:"aiExamplePrompts,omitempty"`
	SearchHint       string         `json:"searchHint,omitempty"`
	Open             OpenMatcher    `json:"open,omitempty"`

	Builtin   bool   `json:"builtin,omitempty"`
	SourceDir string `json:"-"`
	IconBytes []byte `json:"-"`
	PNGBytes  []byte `json:"-"`
}

func (m Manifest) EffectiveGroup() string {
	if g := strings.TrimSpace(m.Group); g != "" {
		return g
	}
	return GroupVODDrama
}

func (m Manifest) EffectiveAccent() string {
	if c := strings.TrimSpace(m.AccentColor); c != "" {
		return c
	}
	return "#6366F1"
}

func (m Manifest) SessionFileName() string {
	return strings.TrimSpace(m.ID) + "-session.json"
}

func (m Manifest) HistoryFileName() string {
	return strings.TrimSpace(m.ID) + "-history.json"
}

func (m Manifest) HasCapability(capName string) bool {
	capName = strings.TrimSpace(capName)
	return slices.ContainsFunc(m.Capabilities, func(c string) bool {
		return strings.EqualFold(strings.TrimSpace(c), capName)
	})
}

// IsAudio reports whether the plugin serves audio. Plugins that predate
// CapAudio count as audio when they sit in the read/listen group without
// serving text chapters.
func (m Manifest) IsAudio() bool {
	switch {
	case m.HasCapability(CapAudio):
		return true
	case m.HasCapability(CapReader):
		return false
	}
	return m.EffectiveGroup() == GroupReadListen
}

// EffectiveCapabilities is Capabilities plus CapAudio when IsAudio counts a
// manifest that predates CapAudio as audio, so clients route by capability alone.
func (m Manifest) EffectiveCapabilities() []string {
	caps := slices.Clone(m.Capabilities)
	if m.IsAudio() && !m.HasCapability(CapAudio) {
		caps = append(caps, CapAudio)
	}
	return caps
}

func (m Manifest) MatchesAlias(raw string) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return false
	}
	if strings.ToLower(m.ID) == s || strings.ToLower(m.Name) == s || strings.ToLower(m.Label) == s {
		return true
	}
	return slices.ContainsFunc(m.Aliases, func(a string) bool {
		return strings.ToLower(strings.TrimSpace(a)) == s
	})
}

func (m Manifest) MatchesHost(rawHost string) bool {
	host := strings.ToLower(strings.TrimSpace(rawHost))
	host = strings.TrimPrefix(host, "www.")
	host = strings.TrimPrefix(host, "m.")
	if host == "" {
		return false
	}
	for _, h := range m.Open.URLHosts {
		want := strings.ToLower(strings.TrimSpace(h))
		want = strings.TrimPrefix(want, "www.")
		if want == "" {
			continue
		}
		if host == want || strings.HasSuffix(host, "."+want) {
			return true
		}
	}
	return false
}

var reAnyHTTPURL = regexp.MustCompile(`https?://[^\s<>"']+`)

// MatchOpen matches raw user paste text (an ID or a share link) against m.Open.
// When ok is true and itemID != "", the caller can open that item directly;
// when ok is true and searchQuery != "", the link belongs to this plugin's host
// without a direct item ID so the caller can run a search in this plugin.
func (m Manifest) MatchOpen(text string) (itemID, rawURL, searchQuery string, ok bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", "", "", false
	}
	var idRe *regexp.Regexp
	if pat := strings.TrimSpace(m.Open.IDPattern); pat != "" {
		idRe, _ = regexp.Compile(pat)
	}
	foundURL := reAnyHTTPURL.FindString(trimmed)
	if foundURL == "" {
		if idRe != nil {
			if sub := idRe.FindStringSubmatch(trimmed); len(sub) > 0 {
				id := sub[0]
				if len(sub) > 1 && sub[1] != "" {
					id = sub[1]
				}
				return id, "", "", true
			}
		}
		return "", "", "", false
	}

	u, err := url.Parse(foundURL)
	if err != nil || !m.MatchesHost(u.Hostname()) {
		return "", "", "", false
	}
	var segs []string
	for _, seg := range strings.Split(u.Path, "/") {
		if seg = strings.TrimSpace(seg); seg != "" {
			segs = append(segs, seg)
		}
	}
	if idRe != nil {
		for _, seg := range segs {
			if sub := idRe.FindStringSubmatch(seg); len(sub) > 0 {
				id := sub[0]
				if len(sub) > 1 && sub[1] != "" {
					id = sub[1]
				}
				return id, foundURL, "", true
			}
		}
	}
	q := u.Query()
	idParams := m.Open.IDQueryParams
	if len(idParams) == 0 {
		idParams = []string{"id", "variant_id", "variantId"}
	}
	for _, key := range idParams {
		v := strings.TrimSpace(q.Get(key))
		if v == "" {
			continue
		}
		if idRe == nil || idRe.MatchString(v) {
			return v, foundURL, "", true
		}
	}

	searchParams := m.Open.SearchQueryParams
	if len(searchParams) == 0 {
		searchParams = []string{"q", "query", "prompt"}
	}
	for _, key := range searchParams {
		if v := strings.TrimSpace(q.Get(key)); v != "" {
			return "", foundURL, v, true
		}
	}
	if around := strings.TrimSpace(strings.Replace(trimmed, foundURL, "", 1)); around != "" {
		return "", foundURL, around, true
	}
	return "", foundURL, "", false
}

// LayoutWaterfall is Manifest.Layout for a note-community site (MyXHS).
const LayoutWaterfall = "waterfall"

// ContentKindGallery opens a photo post through detail, without episode or stream requests.
const ContentKindGallery = "gallery"

type CatalogCard struct {
	ID          string   `json:"id"`
	WorkID      string   `json:"work_id,omitempty"`
	Title       string   `json:"title"`
	ContentKind string   `json:"content_kind,omitempty"`
	Year        int      `json:"year,omitempty"`
	Area        string   `json:"area,omitempty"`
	Language    string   `json:"language,omitempty"`
	Genres      []string `json:"genres,omitempty"`
	Actors      []string `json:"actors,omitempty"`
	Directors   []string `json:"directors,omitempty"`
	PosterURL   string   `json:"poster_url,omitempty"`
	BackdropURL string   `json:"backdrop_url,omitempty"`
	Remarks     string   `json:"remarks,omitempty"`
	Description string   `json:"description,omitempty"`
	HeatValue   float64  `json:"heat_value,omitempty"`
	Score       string   `json:"score,omitempty"`
	Playable    bool     `json:"playable,omitempty"`
	// PosterAspect is the poster's width over its height, for a waterfall
	// that keeps each cover's shape; AvatarURL is the author's picture.
	PosterAspect float64 `json:"poster_aspect,omitempty"`
	AvatarURL    string  `json:"avatar_url,omitempty"`
	// AuthorID and AuthorToken open the author's page (Profiler, and the
	// list UserList).
	AuthorID    string `json:"author_id,omitempty"`
	AuthorToken string `json:"author_token,omitempty"`
	// ReadAt is when the signed-in user last read it, on any device (Unix
	// milliseconds; 0 when unread or unknown): a reader plugin's 继续阅读.
	ReadAt int64 `json:"read_at,omitempty"`
}

type FeedSection struct {
	ID       string `json:"id"`
	Type     string `json:"type,omitempty"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle,omitempty"`
	// More names the full list behind the section's 查看全部, opened through
	// BrowseCatalog with Filters["list"]; cards of ContentKind "list" open the
	// list named by their ID the same way.
	More  string        `json:"more,omitempty"`
	Cards []CatalogCard `json:"cards"`
}

// ContentKindList marks a card that opens a list of works (a category), not a work.
const ContentKindList = "list"

type HomeFeed struct {
	Sections   []FeedSection `json:"sections"`
	NextCursor string        `json:"next_cursor,omitempty"`
	HasMore    bool          `json:"has_more,omitempty"`
}

type BrowseQuery struct {
	Query   string            `json:"query,omitempty"`
	Kind    string            `json:"kind,omitempty"`
	Genre   string            `json:"genre,omitempty"`
	Area    string            `json:"area,omitempty"`
	Year    string            `json:"year,omitempty"`
	Sort    string            `json:"sort,omitempty"`
	Page    int               `json:"page,omitempty"`
	Limit   int               `json:"limit,omitempty"`
	Filters map[string]string `json:"filters,omitempty"`
}

type BrowsePage struct {
	Cards   []CatalogCard `json:"cards"`
	Page    int           `json:"page"`
	HasMore bool          `json:"has_more"`
}

type Suggestion struct {
	Label     string `json:"label"`
	Subtitle  string `json:"subtitle,omitempty"`
	VariantID string `json:"variant_id,omitempty"`
	Playable  bool   `json:"playable,omitempty"`
}

type PlaybackEntry struct {
	EpisodeID       string `json:"episode_id"`
	Token           string `json:"token"`
	DisplayName     string `json:"display_name,omitempty"`
	EpisodeNumber   int    `json:"episode_number,omitempty"`
	ProviderID      string `json:"provider_id,omitempty"`
	PlayFrom        string `json:"play_from,omitempty"`
	ResolveRequired bool   `json:"resolve_required,omitempty"`
}

type ShortDramaItem struct {
	Card  CatalogCard   `json:"card"`
	Entry PlaybackEntry `json:"playback_entry"`
}

type ShortDramaFeed struct {
	Items      []ShortDramaItem `json:"items"`
	NextCursor string           `json:"next_cursor,omitempty"`
	HasMore    bool             `json:"has_more,omitempty"`
}

type CalendarDay struct {
	Day   string        `json:"day"`
	Label string        `json:"label"`
	Cards []CatalogCard `json:"cards"`
}

type SeasonVariant struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Season  string `json:"season,omitempty"`
	Remarks string `json:"remarks,omitempty"`
}

type GalleryImage struct {
	URL    string `json:"url"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

type WorkDetail struct {
	Card                CatalogCard     `json:"card"`
	Images              []GalleryImage  `json:"images,omitempty"` // reading order, for content_kind "gallery"
	Description         string          `json:"description,omitempty"`
	CurrentEpisodeCount int             `json:"current_episode_count,omitempty"`
	TotalEpisodeCount   int             `json:"total_episode_count,omitempty"`
	EpisodeProgressText string          `json:"episode_progress_text,omitempty"`
	Variants            []SeasonVariant `json:"variants,omitempty"`
	// Social is a social note's author, counts and the viewer's own likes,
	// for a detail laid out as the site's note page (MyXHS).
	Social *NoteSocial `json:"social,omitempty"`
}

type NoteSocial struct {
	AuthorID     string   `json:"author_id,omitempty"`
	AuthorName   string   `json:"author_name,omitempty"`
	AuthorAvatar string   `json:"author_avatar,omitempty"`
	TimeText     string   `json:"time_text,omitempty"`
	Location     string   `json:"location,omitempty"`
	Tags         []string `json:"tags,omitempty"`
	Likes        int64    `json:"likes,omitempty"`
	Collects     int64    `json:"collects,omitempty"`
	Comments     int64    `json:"comments,omitempty"`
	Shares       int64    `json:"shares,omitempty"`
	Liked        bool     `json:"liked,omitempty"`
	Collected    bool     `json:"collected,omitempty"`
	Following    bool     `json:"following,omitempty"`
	AuthorToken  string   `json:"author_token,omitempty"`
	// AtUsers are the people the text mentions as "@name".
	AtUsers []NoteUser `json:"at_users,omitempty"`
}

// NoteUser is someone a note or comment names: its author or an @mention;
// Token is what opening their page asks for on the site.
type NoteUser struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Token string `json:"token,omitempty"`
}

// UserList is the BrowseQuery list filter of u's notes, their page.
func UserList(u NoteUser) string { return "user:" + u.ID + ":" + u.Token }

// UserProfile heads someone's page: who they are and their counts.
type UserProfile struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Avatar    string `json:"avatar,omitempty"`
	RedID     string `json:"red_id,omitempty"`
	Location  string `json:"location,omitempty"`
	Desc      string `json:"desc,omitempty"`
	Follows   int64  `json:"follows,omitempty"`
	Fans      int64  `json:"fans,omitempty"`
	Liked     int64  `json:"liked,omitempty"`
	Following bool   `json:"following,omitempty"`
}

// Profiler is optionally implemented by plugin runtimes with people's pages
// (plugin hook userProfile); their notes are BrowseCatalog's UserList.
type Profiler interface {
	UserProfile(ctx context.Context, userID string) (UserProfile, error)
}

// Interaction actions for Interactor.Interact.
const (
	InteractLike    = "like"
	InteractCollect = "collect"
	InteractFollow  = "follow"
)

// Emojier is optionally implemented by plugin runtimes whose texts carry
// the site's emoji names, as "[微笑R]" on xiaohongshu.com: Emojis maps each
// name to its picture (plugin hook emojis).
type Emojier interface {
	Emojis(ctx context.Context) (map[string]string, error)
}

// Interactor is optionally implemented by plugin runtimes that like and
// collect a work and follow its author (manifest capability "interact");
// on false undoes it.
type Interactor interface {
	Interact(ctx context.Context, workID, action string, on bool) error
}

type EpisodeItem struct {
	ID            string `json:"id"`
	Number        int    `json:"number"`
	Track         string `json:"track,omitempty"`
	Key           string `json:"key,omitempty"`
	Title         string `json:"title"`
	Token         string `json:"token"`
	PlaybackCount int    `json:"playback_count,omitempty"`
}

type EpisodePage struct {
	Episodes   []EpisodeItem `json:"episodes"`
	Offset     int           `json:"offset"`
	Limit      int           `json:"limit"`
	TotalCount int           `json:"total_count"`
	HasMore    bool          `json:"has_more"`
}

type LineOption struct {
	ID               string   `json:"id"`
	ProviderID       string   `json:"provider_id"`
	Label            string   `json:"label"`
	URL              string   `json:"url"`
	URLKind          string   `json:"url_kind"`
	BackupURLs       []string `json:"backup_urls,omitempty"`
	ResolveRequired  bool     `json:"resolve_required,omitempty"`
	PreferenceWeight int      `json:"preference_weight,omitempty"`
	Quality          string   `json:"quality,omitempty"`
}

type EpisodeResolve struct {
	EpisodeID        string       `json:"episode_id"`
	EpisodeToken     string       `json:"episode_token"`
	DisplayName      string       `json:"display_name,omitempty"`
	EpisodeNumber    int          `json:"episode_number,omitempty"`
	PrevEpisodeToken string       `json:"prev_episode_token,omitempty"`
	NextEpisodeToken string       `json:"next_episode_token,omitempty"`
	Lines            []LineOption `json:"lines"`
}

type ResolvedStream struct {
	StreamURL           string            `json:"stream_url"`
	URLKind             string            `json:"url_kind"`
	IsLive              bool              `json:"is_live,omitempty"`
	ProviderID          string            `json:"provider_id,omitempty"`
	Label               string            `json:"label,omitempty"`
	Headers             map[string]string `json:"headers,omitempty"`
	SniffContainerMagic bool              `json:"sniff_container_magic,omitempty"`
	EpisodeID           string            `json:"episode_id,omitempty"`
	EpisodeToken        string            `json:"episode_token,omitempty"`
	DisplayName         string            `json:"display_name,omitempty"`
	NextEpisodeToken    string            `json:"next_episode_token,omitempty"`
	Lines               []LineOption      `json:"lines,omitempty"`
}

// IsLiveURLKind reports whether urlKind identifies a continuous live stream.
func IsLiveURLKind(urlKind string) bool {
	switch strings.ToLower(strings.TrimSpace(urlKind)) {
	case "live", "live_audio", "live_hls", "audio_live":
		return true
	default:
		return false
	}
}

// IsAudioURLKind reports whether urlKind identifies a pure-audio stream.
func IsAudioURLKind(urlKind string) bool {
	switch strings.ToLower(strings.TrimSpace(urlKind)) {
	case "live_audio", "audio_live", "audio", "mp3", "aac", "m4a", "ogg", "flac":
		return true
	default:
		return false
	}
}

func (r ResolvedStream) IsLiveStream() bool {
	return r.IsLive || IsLiveURLKind(r.URLKind)
}

func (r ResolvedStream) IsAudioOnly() bool {
	return IsAudioURLKind(r.URLKind)
}

func (l LineOption) IsLiveStream() bool {
	return IsLiveURLKind(l.URLKind)
}

func (l LineOption) IsAudioOnly() bool {
	return IsAudioURLKind(l.URLKind)
}

type DanmakuItem struct {
	TimeMs float64 `json:"time_ms"`
	Text   string  `json:"text"`
	Color  uint32  `json:"color"`
	Mode   int     `json:"mode"`
}

type AISearchResult struct {
	Answer string        `json:"answer"`
	Cards  []CatalogCard `json:"cards"`
}

type AuthInfo struct {
	SignedIn  bool   `json:"signed_in"`
	IsGuest   bool   `json:"is_guest,omitempty"`
	UserID    string `json:"user_id,omitempty"`
	Nickname  string `json:"nickname,omitempty"`
	QuotaUsed int64  `json:"quota_used,omitempty"`
	QuotaMax  int64  `json:"quota_max,omitempty"`
}

type HistoryEntry struct {
	VariantID    string    `json:"variant_id"`
	Title        string    `json:"title"`
	PosterURL    string    `json:"poster_url,omitempty"`
	ContentKind  string    `json:"content_kind,omitempty"`
	Remarks      string    `json:"remarks,omitempty"`
	EpisodeID    string    `json:"episode_id,omitempty"`
	EpisodeToken string    `json:"episode_token,omitempty"`
	EpisodeNum   int       `json:"episode_num,omitempty"`
	EpisodeTitle string    `json:"episode_title,omitempty"`
	ProviderID   string    `json:"provider_id,omitempty"`
	PositionSec  float64   `json:"position_sec"`
	DurationSec  float64   `json:"duration_sec"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Instance is one loaded plugin runtime ready to answer platform requests.
type Instance interface {
	ID() string
	Manifest() Manifest
	History() *HistoryStore
	Reconfigure(cfg RuntimeConfig) error
	Channels(ctx context.Context) ([]ChannelSpec, error)
	HomeFeed(ctx context.Context, cursor string) (HomeFeed, error)
	BrowseCatalog(ctx context.Context, q BrowseQuery) (BrowsePage, error)
	Suggest(ctx context.Context, prefix string) ([]Suggestion, error)
	ShortDramaFeed(ctx context.Context, sort, cursor string, limit int) (ShortDramaFeed, error)
	WatchCalendar(ctx context.Context, kind string) ([]CalendarDay, error)
	Detail(ctx context.Context, variantID string) (WorkDetail, error)
	Episodes(ctx context.Context, variantID string, offset, limit int) (EpisodePage, error)
	AllEpisodes(ctx context.Context, variantID string) ([]EpisodeItem, error)
	ResolveEpisode(ctx context.Context, episodeToken string) (EpisodeResolve, error)
	ResolveLine(ctx context.Context, ticket string) (LineOption, error)
	ResolvePlayable(ctx context.Context, episodeToken, preferredProviderID string) (ResolvedStream, error)
	Danmaku(ctx context.Context, episodeID string) ([]DanmakuItem, error)
	AISearch(ctx context.Context, prompt string, onDelta func(text string)) (AISearchResult, error)
	AuthStatus(ctx context.Context) (AuthInfo, error)
	ImportCookie(raw string) error
	Logout(ctx context.Context) error
	MediaClient() *http.Client
	Close() error
}

// DanmakuStreamer is optionally implemented by Instance runtimes that emit
// progressive danmaku batches (such as window 0 before remaining windows).
type DanmakuStreamer interface {
	DanmakuStream(ctx context.Context, episodeID string, onBatch func([]DanmakuItem)) ([]DanmakuItem, error)
}

// CommentItem is one comment row as returned by the plugin's comments hook.
type CommentItem struct {
	ID         string   `json:"id"`
	Author     string   `json:"author"`
	Avatar     string   `json:"avatar,omitempty"`
	Text       string   `json:"text"`
	TimeText   string   `json:"time_text,omitempty"`
	Location   string   `json:"location,omitempty"`
	LikeCount  int64    `json:"like_count,omitempty"`
	Liked      bool     `json:"liked,omitempty"`
	ReplyCount int64    `json:"reply_count,omitempty"`
	Pinned     bool     `json:"pinned,omitempty"`
	IsAuthor   bool     `json:"is_author,omitempty"`
	Images     []string `json:"images,omitempty"`
	// AuthorID and AuthorToken open the author's page; AtUsers are the
	// people the text mentions.
	AuthorID    string     `json:"author_id,omitempty"`
	AuthorToken string     `json:"author_token,omitempty"`
	AtUsers     []NoteUser `json:"at_users,omitempty"`
	// Replies are the first replies the site lists under the comment, as
	// xiaohongshu.com shows them without a press; ReplyCursor and
	// ReplyHasMore go on from there (Commenter with this comment's id).
	Replies      []CommentReplyItem `json:"replies,omitempty"`
	ReplyCursor  string             `json:"reply_cursor,omitempty"`
	ReplyHasMore bool               `json:"reply_has_more,omitempty"`
}

// CommentReplyItem is one expanded sub-comment of a root comment.
type CommentReplyItem struct {
	CommentItem
	ReplyTo string `json:"reply_to,omitempty"`
}

// CommentsPage is one page of root comments plus already-expanded reply
// previews. ReplyCursor/ReplyHasMore continue expansion of the root comment
// named by RootID.
type CommentsPage struct {
	Comments     []CommentItem      `json:"comments"`
	Cursor       string             `json:"cursor,omitempty"`
	HasMore      bool               `json:"has_more,omitempty"`
	RootID       string             `json:"root_id,omitempty"`
	Replies      []CommentReplyItem `json:"replies,omitempty"`
	ReplyCursor  string             `json:"reply_cursor,omitempty"`
	ReplyHasMore bool               `json:"reply_has_more,omitempty"`
}

// CommentPostInput is one comment or reply submitted to the plugin.
type CommentPostInput struct {
	WorkID          string `json:"work_id"`
	Text            string `json:"text"`
	TargetCommentID string `json:"target_comment_id,omitempty"`
}

// Commenter is optionally implemented by plugin runtimes that serve comments
// (manifest capability "comments").
type Commenter interface {
	Comments(ctx context.Context, workID, cursor, rootCommentID, replyCursor string) (CommentsPage, error)
}

// CommentPoster is optionally implemented by plugin runtimes that can publish
// comments (manifest capability "comment_post").
type CommentPoster interface {
	PostComment(ctx context.Context, in CommentPostInput) (CommentItem, error)
}

// QRSessionStart is one QR login ticket created by the plugin.
type QRSessionStart struct {
	SessionID       string `json:"session_id"`
	QRURL           string `json:"qr_url"`
	ExpiresInSec    int    `json:"expires_in_sec"`
	PollIntervalSec int    `json:"poll_interval_sec,omitempty"`
	Hint            string `json:"hint,omitempty"`
}

// QRSessionPoll is the poll result; Status is waiting/scanned/confirmed/
// expired/failed (same vocabulary as the desktop QR auth endpoints).
type QRSessionPoll struct {
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
	Account string `json:"account,omitempty"`
}

// QRAuthenticator is optionally implemented by plugin runtimes that can drive
// a native QR-code login (manifest capability "qr_login").
type QRAuthenticator interface {
	QRSessionStart(ctx context.Context) (QRSessionStart, error)
	QRSessionPoll(ctx context.Context, sessionID string) (QRSessionPoll, error)
}

// ChapterContent is one text chapter as plain paragraphs (manifest capability
// "reader"). ItemID/PrevID/NextID are the plugin's opaque episode identifiers.
type ChapterContent struct {
	BookID     string   `json:"book_id"`
	ItemID     string   `json:"item_id"`
	Title      string   `json:"title"`
	Paragraphs []string `json:"paragraphs,omitempty"`
	Locked     bool     `json:"locked,omitempty"`
	Notice     string   `json:"notice,omitempty"`
	Index      int      `json:"index"`
	Total      int      `json:"total"`
	PrevID     string   `json:"prev_id,omitempty"`
	NextID     string   `json:"next_id,omitempty"`
	// Paragraph is the plugin's resume position for this chapter (0 for none),
	// mirroring core.ReadChapter.Paragraph so the desktop reader can restore it.
	Paragraph int `json:"paragraph,omitempty"`
	// ProgressAt is when that record was last written, from any device
	// (Unix milliseconds; 0 when the plugin keeps no record or does not say).
	ProgressAt int64 `json:"progress_at,omitempty"`
	// Images are the chapter's pictures, each standing in an empty paragraph
	// or, Inline, at a U+FFFC in a paragraph's text.
	Images []ChapterImage `json:"images,omitempty"`
}

// ChapterImage is a picture in a chapter: Paragraphs[Index] is the empty
// paragraph it takes, Ratio its height over its width (0 when unknown).
type ChapterImage struct {
	Index int     `json:"index"`
	URL   string  `json:"url"`
	Ratio float64 `json:"ratio,omitempty"`
	// Inline: a picture inside the paragraph's text (a rare character the
	// book has no glyph for), at its next U+FFFC rather than a paragraph of
	// its own, shown at the text's size.
	Inline bool `json:"inline,omitempty"`
}

// ChapterProgress is a reading position upload for one chapter.
type ChapterProgress struct {
	BookID    string `json:"book_id"`
	ItemID    string `json:"item_id"`
	Paragraph int    `json:"paragraph,omitempty"`
	Offset    int    `json:"offset,omitempty"`
}

// ChapterReader is optionally implemented by plugin runtimes that serve
// long-form text (manifest capability "reader").
type ChapterReader interface {
	ReadChapter(ctx context.Context, bookID, itemID string) (ChapterContent, error)
	SaveChapterProgress(ctx context.Context, p ChapterProgress) error
}

// Factory builds an Instance for a custom/mock registered plugin (used in tests
// or compiled-in Go adapters).
type Factory func(manifest Manifest, cfg RuntimeConfig, hist *HistoryStore) (Instance, error)

// Bundle packages a plugin directory for installation or Companion sync.
type Bundle struct {
	ID           string            `json:"id"`
	ManifestJSON []byte            `json:"manifestJson"`
	Files        map[string][]byte `json:"files"`
}

type VerifyStep struct {
	Name       string `json:"name"`
	OK         bool   `json:"ok"`
	DurationMs int64  `json:"durationMs"`
	Detail     string `json:"detail,omitempty"`
	Error      string `json:"error,omitempty"`
}

type VerifyReport struct {
	PluginID string       `json:"pluginId"`
	OK       bool         `json:"ok"`
	Steps    []VerifyStep `json:"steps"`
}

type RegistryOptions struct {
	PluginsDir     string
	ProfileDir     string
	ProxyURL       string
	HostVersion    string
	DisableBuiltin bool
}
