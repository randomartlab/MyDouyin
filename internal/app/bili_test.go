package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/media"
)

type stubBiliService struct {
	mu sync.Mutex

	recommendFn    func(ctx context.Context, freshIdx int) ([]bili.Video, error)
	appRecommendFn func(ctx context.Context, idx int, pull bool) ([]bili.Video, error)
	regionFn       func(ctx context.Context, tid int, page int) ([]bili.Video, bool, error)
	popularFn      func(ctx context.Context, page int) ([]bili.Video, bool, error)
	rankingFn      func(ctx context.Context, rid int) ([]bili.Video, error)
	searchFn       func(ctx context.Context, keyword string, page int) ([]bili.Video, bool, error)
	suggestFn      func(ctx context.Context, term string) ([]string, error)
	hotSearchFn    func(ctx context.Context) ([]bili.HotWord, error)
	detailFn       func(ctx context.Context, bvid string) (bili.VideoDetail, error)
	relatedFn      func(ctx context.Context, bvid string) ([]bili.Video, error)
	playURLFn      func(ctx context.Context, bvid string, cid int64, qn int) (bili.Playback, error)
	danmakuFn      func(ctx context.Context, cid int64, duration time.Duration) ([]bili.Danmaku, error)
	commentsFn     func(ctx context.Context, aid int64, offset string, sortMode int) (bili.CommentPage, error)
	repliesFn      func(ctx context.Context, aid, rootRPID int64, page int) (bili.CommentPage, error)
	resolveFn      func(ctx context.Context, rawURL string) (string, error)
	fetchImageFn   func(url string) ([]byte, error)
	videoShotFn    func(bvid string, cid int64) (*media.Frames, error)

	// Phase 2 auth, subtitles/chapters, and interaction hooks
	loggedIn        bool
	account         bili.Account
	navFn           func(ctx context.Context) (bili.Account, bool, error)
	qrGenerateFn    func(ctx context.Context) (bili.QRCode, error)
	qrPollFn        func(ctx context.Context, key string) (bili.QRPollResult, error)
	importCookieFn  func(ctx context.Context, raw string) (bili.Account, error)
	refreshCookieFn func(ctx context.Context) (bool, error)
	logoutFn        func(ctx context.Context) error
	playerInfoFn    func(ctx context.Context, bvid string, cid int64) (bili.PlayerInfo, error)
	onlineFn        func(ctx context.Context, bvid string, cid int64) (string, error)
	fetchSubtitleFn func(ctx context.Context, rawURL string) ([]bili.SubtitleCue, error)
	videoRelFn      func(ctx context.Context, bvid string) (bili.VideoRelation, error)
	authorRelFn     func(ctx context.Context, mid int64) (bool, error)
	likeVideoFn     func(ctx context.Context, bvid string, like bool) error
	coinVideoFn     func(ctx context.Context, bvid string, count int, alsoLike bool) error
	tripleVideoFn   func(ctx context.Context, bvid string) (bili.VideoRelation, error)
	favFoldersFn    func(ctx context.Context, aid int64) ([]bili.FavFolder, error)
	favoriteVideoFn func(ctx context.Context, aid int64, addIDs, delIDs []int64) error
	batchDelFavFn   func(ctx context.Context, folderID int64, aids []int64) error
	moveFavFn       func(ctx context.Context, srcFolderID, dstFolderID int64, aids []int64) error
	cleanInvalidFn  func(ctx context.Context, folderID int64) error
	followAuthorFn  func(ctx context.Context, mid int64, follow bool) error
	blockAuthorFn   func(ctx context.Context, mid int64, blocked bool) error
	postCommentFn   func(ctx context.Context, aid, rootRPID, parentRPID int64, message string) (bili.Comment, error)
	likeCommentFn   func(ctx context.Context, aid, rpid int64, like bool) error
	sendDanmakuFn   func(ctx context.Context, aid, cid int64, at time.Duration, text string, color uint32, mode int) (int64, error)
	reportProgFn    func(ctx context.Context, w bili.WatchProgress) error

	// Phase 3 hooks
	dynamicFn       func(ctx context.Context, q bili.DynamicQuery) (bili.DynamicPage, error)
	dynamicUpsFn    func(ctx context.Context) ([]bili.DynamicUp, error)
	historyFn       func(ctx context.Context, cursor bili.HistoryCursor) (bili.HistoryPage, error)
	favResourcesFn  func(ctx context.Context, folderID int64, page int) ([]bili.Video, bool, error)
	watchLaterFn    func(ctx context.Context) ([]bili.Video, error)
	addWatchLaterFn func(ctx context.Context, bvid string) error
	remWatchLaterFn func(ctx context.Context, aid int64) error
	spaceProfileFn  func(ctx context.Context, mid int64) (bili.SpaceProfile, error)
	spaceVideosFn   func(ctx context.Context, mid int64, page int, order, fallback string) ([]bili.Video, bool, bool, error)
	searchUsersFn   func(ctx context.Context, keyword string, page int) ([]bili.SearchUser, bool, error)
	searchPGCFn     func(ctx context.Context, keyword string, page int) ([]bili.PGCSeason, bool, error)
	searchLiveFn    func(ctx context.Context, keyword string, page int) ([]bili.LiveRoom, bool, error)
	liveRecFn       func(ctx context.Context, page int) ([]bili.LiveRoom, bool, error)
	liveFollowingFn func(ctx context.Context, page int) ([]bili.LiveRoom, bool, error)
	liveRoomInfoFn  func(ctx context.Context, roomID int64) (bili.LiveRoom, error)
	livePlayURLFn   func(ctx context.Context, roomID int64, qn int) (bili.LivePlayback, error)
	liveDanmuInfoFn func(ctx context.Context, roomID int64) (bili.LiveDanmuInfo, error)
	liveConnectFn   func(ctx context.Context, roomID int64, onEvent func(bili.LiveEvent)) (func(), error)
	sendLiveDMFn    func(ctx context.Context, roomID int64, msg string) error
	pgcIndexFn      func(ctx context.Context, seasonType int, page int) ([]bili.PGCSeason, bool, error)
	pgcDetailFn     func(ctx context.Context, seasonID, epID int64) (bili.PGCSeason, error)
	pgcStatusFn     func(ctx context.Context, seasonID int64) (bili.PGCUserStatus, error)
	pgcFollowsFn    func(ctx context.Context, list, page int) ([]bili.PGCSeason, bool, error)
	followPGCFn     func(ctx context.Context, seasonID int64, follow bool) error
	pgcPlayURLFn    func(ctx context.Context, epID, cid int64, qn int) (bili.Playback, error)

	recommendFresh []int
	regionCalls    []int
	playCalls      []int64
}

func (s *stubBiliService) Recommend(ctx context.Context, freshIdx int) ([]bili.Video, error) {
	s.mu.Lock()
	s.recommendFresh = append(s.recommendFresh, freshIdx)
	fn := s.recommendFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, freshIdx)
	}
	return nil, nil
}

func (s *stubBiliService) AppRecommend(ctx context.Context, idx int, pull bool) ([]bili.Video, error) {
	s.mu.Lock()
	fn := s.appRecommendFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, idx, pull)
	}
	return nil, nil
}

func (s *stubBiliService) RegionFeed(ctx context.Context, tid int, page int) ([]bili.Video, bool, error) {
	s.mu.Lock()
	s.regionCalls = append(s.regionCalls, tid)
	fn := s.regionFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, tid, page)
	}
	return nil, false, nil
}

func (s *stubBiliService) Popular(ctx context.Context, page int) ([]bili.Video, bool, error) {
	s.mu.Lock()
	fn := s.popularFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, page)
	}
	return nil, false, nil
}

func (s *stubBiliService) Ranking(ctx context.Context, rid int) ([]bili.Video, error) {
	s.mu.Lock()
	fn := s.rankingFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, rid)
	}
	return nil, nil
}

func (s *stubBiliService) Search(ctx context.Context, keyword string, page int) ([]bili.Video, bool, error) {
	s.mu.Lock()
	fn := s.searchFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, keyword, page)
	}
	return nil, false, nil
}

func (s *stubBiliService) SearchWithOrder(ctx context.Context, keyword string, page int, order bili.SearchOrder) ([]bili.Video, bool, error) {
	return s.Search(ctx, keyword, page)
}

func (s *stubBiliService) Suggest(ctx context.Context, term string) ([]string, error) {
	s.mu.Lock()
	fn := s.suggestFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, term)
	}
	return nil, nil
}

func (s *stubBiliService) HotSearch(ctx context.Context) ([]bili.HotWord, error) {
	s.mu.Lock()
	fn := s.hotSearchFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return nil, nil
}

func (s *stubBiliService) VideoDetail(ctx context.Context, bvid string) (bili.VideoDetail, error) {
	s.mu.Lock()
	fn := s.detailFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, bvid)
	}
	return bili.VideoDetail{Video: bili.Video{BVID: bvid}}, nil
}

func (s *stubBiliService) Related(ctx context.Context, bvid string) ([]bili.Video, error) {
	s.mu.Lock()
	fn := s.relatedFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, bvid)
	}
	return nil, nil
}

func (s *stubBiliService) PlayURL(ctx context.Context, bvid string, cid int64, qn int) (bili.Playback, error) {
	s.mu.Lock()
	s.playCalls = append(s.playCalls, cid)
	fn := s.playURLFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, bvid, cid, qn)
	}
	return bili.Playback{
		BVID:         bvid,
		CID:          cid,
		Quality:      64,
		QualityLabel: "720P",
		URL:          "https://cdn.example/video.mp4",
		Duration:     3 * time.Minute,
		MediaHeaders: map[string]string{"Referer": "https://www.bilibili.com/", "User-Agent": bili.DefaultUA},
	}, nil
}

func (s *stubBiliService) VideoShot(ctx context.Context, bvid string, cid int64) (*media.Frames, error) {
	s.mu.Lock()
	fn := s.videoShotFn
	s.mu.Unlock()
	if fn != nil {
		return fn(bvid, cid)
	}
	return nil, nil
}

func (s *stubBiliService) Danmaku(ctx context.Context, cid int64, duration time.Duration) ([]bili.Danmaku, error) {
	s.mu.Lock()
	fn := s.danmakuFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, cid, duration)
	}
	return nil, nil
}

func (s *stubBiliService) Comments(ctx context.Context, aid int64, offset string, sortMode int) (bili.CommentPage, error) {
	s.mu.Lock()
	fn := s.commentsFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, aid, offset, sortMode)
	}
	return bili.CommentPage{}, nil
}

func (s *stubBiliService) Replies(ctx context.Context, aid, rootRPID int64, page int) (bili.CommentPage, error) {
	s.mu.Lock()
	fn := s.repliesFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, aid, rootRPID, page)
	}
	return bili.CommentPage{}, nil
}

func (s *stubBiliService) FetchImage(_ context.Context, u string) ([]byte, error) {
	s.mu.Lock()
	fn := s.fetchImageFn
	s.mu.Unlock()
	if fn != nil {
		return fn(u)
	}
	return nil, nil
}
func (s *stubBiliService) ResolveShortLink(ctx context.Context, rawURL string) (string, error) {
	s.mu.Lock()
	fn := s.resolveFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, rawURL)
	}
	return rawURL, nil
}
func (s *stubBiliService) MediaClient() *http.Client { return nil }

func (s *stubBiliService) LoggedIn() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loggedIn
}

func (s *stubBiliService) CurrentAccount() bili.Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.account
}

func (s *stubBiliService) NavAccount(ctx context.Context) (bili.Account, bool, error) {
	s.mu.Lock()
	fn, acc, ok := s.navFn, s.account, s.loggedIn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return acc, ok, nil
}

func (s *stubBiliService) QRGenerate(ctx context.Context) (bili.QRCode, error) {
	s.mu.Lock()
	fn := s.qrGenerateFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return bili.QRCode{URL: "https://passport.bilibili.com/scan?key=TEST", Key: "TEST"}, nil
}

func (s *stubBiliService) QRPoll(ctx context.Context, key string) (bili.QRPollResult, error) {
	s.mu.Lock()
	fn := s.qrPollFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, key)
	}
	return bili.QRPollResult{Status: bili.QRWaiting, Message: "等待扫码"}, nil
}

func (s *stubBiliService) ImportCookie(ctx context.Context, raw string) (bili.Account, error) {
	s.mu.Lock()
	fn := s.importCookieFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, raw)
	}
	return bili.Account{}, nil
}

func (s *stubBiliService) CheckAndRefreshCookie(ctx context.Context) (bool, error) {
	s.mu.Lock()
	fn := s.refreshCookieFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return false, nil
}

func (s *stubBiliService) Logout(ctx context.Context) error {
	s.mu.Lock()
	fn := s.logoutFn
	s.loggedIn = false
	s.account = bili.Account{}
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return nil
}

func (s *stubBiliService) PlayerInfo(ctx context.Context, bvid string, cid int64) (bili.PlayerInfo, error) {
	s.mu.Lock()
	fn := s.playerInfoFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, bvid, cid)
	}
	return bili.PlayerInfo{}, nil
}

func (s *stubBiliService) FetchSubtitle(ctx context.Context, rawURL string) ([]bili.SubtitleCue, error) {
	s.mu.Lock()
	fn := s.fetchSubtitleFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, rawURL)
	}
	return nil, nil
}

func (s *stubBiliService) OnlineTotal(ctx context.Context, bvid string, cid int64) (string, error) {
	s.mu.Lock()
	fn := s.onlineFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, bvid, cid)
	}
	return "", nil
}

func (s *stubBiliService) VideoRelation(ctx context.Context, bvid string) (bili.VideoRelation, error) {
	s.mu.Lock()
	fn := s.videoRelFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, bvid)
	}
	return bili.VideoRelation{}, nil
}

func (s *stubBiliService) AuthorRelation(ctx context.Context, mid int64) (bool, error) {
	s.mu.Lock()
	fn := s.authorRelFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, mid)
	}
	return false, nil
}

func (s *stubBiliService) LikeVideo(ctx context.Context, bvid string, like bool) error {
	s.mu.Lock()
	fn := s.likeVideoFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, bvid, like)
	}
	return nil
}

func (s *stubBiliService) CoinVideo(ctx context.Context, bvid string, count int, alsoLike bool) error {
	s.mu.Lock()
	fn := s.coinVideoFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, bvid, count, alsoLike)
	}
	return nil
}

func (s *stubBiliService) TripleVideo(ctx context.Context, bvid string) (bili.VideoRelation, error) {
	s.mu.Lock()
	fn := s.tripleVideoFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, bvid)
	}
	return bili.VideoRelation{Liked: true, Coins: 2, Favorited: true}, nil
}

func (s *stubBiliService) FavFolders(ctx context.Context, aid int64) ([]bili.FavFolder, error) {
	s.mu.Lock()
	fn := s.favFoldersFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, aid)
	}
	return nil, nil
}

func (s *stubBiliService) FavoriteVideo(ctx context.Context, aid int64, addIDs, delIDs []int64) error {
	s.mu.Lock()
	fn := s.favoriteVideoFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, aid, addIDs, delIDs)
	}
	return nil
}

func (s *stubBiliService) BatchDeleteFavResources(ctx context.Context, folderID int64, aids []int64) error {
	s.mu.Lock()
	fn := s.batchDelFavFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, folderID, aids)
	}
	return nil
}

func (s *stubBiliService) MoveFavResources(ctx context.Context, srcFolderID, dstFolderID int64, aids []int64) error {
	s.mu.Lock()
	fn := s.moveFavFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, srcFolderID, dstFolderID, aids)
	}
	return nil
}

func (s *stubBiliService) CleanInvalidFavResources(ctx context.Context, folderID int64) error {
	s.mu.Lock()
	fn := s.cleanInvalidFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, folderID)
	}
	return nil
}

func (s *stubBiliService) FollowAuthor(ctx context.Context, mid int64, follow bool) error {
	s.mu.Lock()
	fn := s.followAuthorFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, mid, follow)
	}
	return nil
}

func (s *stubBiliService) SetAuthorBlocked(ctx context.Context, mid int64, blocked bool) error {
	s.mu.Lock()
	fn := s.blockAuthorFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, mid, blocked)
	}
	return nil
}

func (s *stubBiliService) PostComment(ctx context.Context, aid, rootRPID, parentRPID int64, message string) (bili.Comment, error) {
	s.mu.Lock()
	fn := s.postCommentFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, aid, rootRPID, parentRPID, message)
	}
	return bili.Comment{RPID: 1, Author: "我", Content: message, Created: time.Now()}, nil
}

func (s *stubBiliService) LikeComment(ctx context.Context, aid, rpid int64, like bool) error {
	s.mu.Lock()
	fn := s.likeCommentFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, aid, rpid, like)
	}
	return nil
}

func (s *stubBiliService) EmotePanel(context.Context) ([]bili.EmotePackage, error) {
	return nil, nil
}

func (s *stubBiliService) SendDanmaku(ctx context.Context, aid, cid int64, at time.Duration, text string, color uint32, mode int) (int64, error) {
	s.mu.Lock()
	fn := s.sendDanmakuFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, aid, cid, at, text, color, mode)
	}
	return 1, nil
}

func (s *stubBiliService) ReportProgress(ctx context.Context, w bili.WatchProgress) error {
	s.mu.Lock()
	fn := s.reportProgFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, w)
	}
	return nil
}

func (s *stubBiliService) DynamicVideos(ctx context.Context, q bili.DynamicQuery) (bili.DynamicPage, error) {
	s.mu.Lock()
	fn := s.dynamicFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, q)
	}
	return bili.DynamicPage{}, nil
}

func (s *stubBiliService) DynamicUps(ctx context.Context) ([]bili.DynamicUp, error) {
	s.mu.Lock()
	fn := s.dynamicUpsFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return nil, nil
}

func (s *stubBiliService) History(ctx context.Context, cursor bili.HistoryCursor) (bili.HistoryPage, error) {
	s.mu.Lock()
	fn := s.historyFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, cursor)
	}
	return bili.HistoryPage{}, nil
}

func (s *stubBiliService) FavResources(ctx context.Context, folderID int64, page int) ([]bili.Video, bool, error) {
	s.mu.Lock()
	fn := s.favResourcesFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, folderID, page)
	}
	return nil, false, nil
}

func (s *stubBiliService) WatchLater(ctx context.Context) ([]bili.Video, error) {
	s.mu.Lock()
	fn := s.watchLaterFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return nil, nil
}

func (s *stubBiliService) AddWatchLater(ctx context.Context, bvid string) error {
	s.mu.Lock()
	fn := s.addWatchLaterFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, bvid)
	}
	return nil
}

func (s *stubBiliService) RemoveWatchLater(ctx context.Context, aid int64) error {
	s.mu.Lock()
	fn := s.remWatchLaterFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, aid)
	}
	return nil
}

func (s *stubBiliService) SpaceProfile(ctx context.Context, mid int64) (bili.SpaceProfile, error) {
	s.mu.Lock()
	fn := s.spaceProfileFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, mid)
	}
	return bili.SpaceProfile{MID: mid}, nil
}

func (s *stubBiliService) SpaceVideos(ctx context.Context, mid int64, page int, order, fallback string) ([]bili.Video, bool, bool, error) {
	s.mu.Lock()
	fn := s.spaceVideosFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, mid, page, order, fallback)
	}
	return nil, false, false, nil
}

func (s *stubBiliService) SearchUsers(ctx context.Context, keyword string, page int) ([]bili.SearchUser, bool, error) {
	s.mu.Lock()
	fn := s.searchUsersFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, keyword, page)
	}
	return nil, false, nil
}

func (s *stubBiliService) SearchPGC(ctx context.Context, keyword string, page int) ([]bili.PGCSeason, bool, error) {
	s.mu.Lock()
	fn := s.searchPGCFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, keyword, page)
	}
	return nil, false, nil
}

func (s *stubBiliService) SearchLive(ctx context.Context, keyword string, page int) ([]bili.LiveRoom, bool, error) {
	s.mu.Lock()
	fn := s.searchLiveFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, keyword, page)
	}
	return nil, false, nil
}

func (s *stubBiliService) LiveRecommend(ctx context.Context, page int) ([]bili.LiveRoom, bool, error) {
	s.mu.Lock()
	fn := s.liveRecFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, page)
	}
	return nil, false, nil
}

func (s *stubBiliService) LiveFollowing(ctx context.Context, page int) ([]bili.LiveRoom, bool, error) {
	s.mu.Lock()
	fn := s.liveFollowingFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, page)
	}
	return nil, false, nil
}

func (s *stubBiliService) LiveRoomInfo(ctx context.Context, roomID int64) (bili.LiveRoom, error) {
	s.mu.Lock()
	fn := s.liveRoomInfoFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, roomID)
	}
	return bili.LiveRoom{RoomID: roomID, LiveStatus: 1}, nil
}

func (s *stubBiliService) LivePlayURL(ctx context.Context, roomID int64, qn int) (bili.LivePlayback, error) {
	s.mu.Lock()
	fn := s.livePlayURLFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, roomID, qn)
	}
	return bili.LivePlayback{
		RoomID:       roomID,
		LiveStatus:   1,
		Quality:      250,
		QualityLabel: "超清",
		URLs:         []string{"https://hls.example/live.m3u8"},
		MediaHeaders: map[string]string{"Referer": "https://live.bilibili.com/"},
	}, nil
}

func (s *stubBiliService) LiveDanmuInfo(ctx context.Context, roomID int64) (bili.LiveDanmuInfo, error) {
	s.mu.Lock()
	fn := s.liveDanmuInfoFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, roomID)
	}
	return bili.LiveDanmuInfo{}, nil
}

func (s *stubBiliService) LiveConnect(ctx context.Context, roomID int64, onEvent func(bili.LiveEvent)) (func(), error) {
	s.mu.Lock()
	fn := s.liveConnectFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, roomID, onEvent)
	}
	return func() {}, nil
}

func (s *stubBiliService) SendLiveDanmaku(ctx context.Context, roomID int64, msg string) error {
	s.mu.Lock()
	fn := s.sendLiveDMFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, roomID, msg)
	}
	return nil
}

func (s *stubBiliService) PGCIndex(ctx context.Context, seasonType int, page int) ([]bili.PGCSeason, bool, error) {
	s.mu.Lock()
	fn := s.pgcIndexFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, seasonType, page)
	}
	return nil, false, nil
}

func (s *stubBiliService) PGCSeasonDetail(ctx context.Context, seasonID, epID int64) (bili.PGCSeason, error) {
	s.mu.Lock()
	fn := s.pgcDetailFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, seasonID, epID)
	}
	return bili.PGCSeason{SeasonID: seasonID}, nil
}

func (s *stubBiliService) PGCUserStatus(ctx context.Context, seasonID int64) (bili.PGCUserStatus, error) {
	s.mu.Lock()
	fn := s.pgcStatusFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, seasonID)
	}
	return bili.PGCUserStatus{}, nil
}

func (s *stubBiliService) PGCFollows(ctx context.Context, list, page int) ([]bili.PGCSeason, bool, error) {
	s.mu.Lock()
	fn := s.pgcFollowsFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, list, page)
	}
	return nil, false, nil
}

func (s *stubBiliService) FollowPGC(ctx context.Context, seasonID int64, follow bool) error {
	s.mu.Lock()
	fn := s.followPGCFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, seasonID, follow)
	}
	return nil
}

func (s *stubBiliService) PGCPlayURL(ctx context.Context, epID, cid int64, qn int) (bili.Playback, error) {
	s.mu.Lock()
	fn := s.pgcPlayURLFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, epID, cid, qn)
	}
	return bili.Playback{
		BVID:         "ep1",
		CID:          cid,
		Quality:      80,
		QualityLabel: "1080P",
		URL:          "https://cdn.example/pgc.mp4",
		Duration:     24 * time.Minute,
		MediaHeaders: map[string]string{"Referer": "https://www.bilibili.com/"},
	}, nil
}

type biliOpenedPlayers struct {
	mu   sync.Mutex
	list []*fakeHGVideoPlayer
}

func (o *biliOpenedPlayers) add(fp *fakeHGVideoPlayer) {
	o.mu.Lock()
	o.list = append(o.list, fp)
	o.mu.Unlock()
}

func (o *biliOpenedPlayers) len() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.list)
}

func (o *biliOpenedPlayers) at(i int) *fakeHGVideoPlayer {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.list[i]
}

func newBiliTestApp(t *testing.T, svc bili.Service) (*app, *ui.Tester, *biliOpenedPlayers) {
	t.Helper()
	dir := t.TempDir()
	opened := &biliOpenedPlayers{}
	a := withRoots(&app{
		pages:        []*page{stub("推荐", 1)},
		posted:       make(chan func(), 128),
		settingsFile: filepath.Join(dir, "settings.json"),
		volume:       1,
		newBiliService: func(bili.Config) bili.Service {
			return svc
		},
		openBiliStream: func(_ context.Context, rawURL string, opts media.StreamOptions, _ bool) (players, error) {
			fp := &fakeHGVideoPlayer{
				url:    rawURL,
				opts:   opts,
				dur:    3 * time.Minute,
				volume: 1,
				speed:  1,
			}
			opened.add(fp)
			return players{vp: fp}, nil
		},
	})
	stubOfflineServices(a)
	tt := newTester(a)
	t.Cleanup(func() {
		a.biliClose()
		a.hgClose()
		a.settingsSave.cancel()
	})
	return a, tt, opened
}

func TestBiliModeSwitchLazyInitAndPersistence(t *testing.T) {
	t.Parallel()
	initCalls := 0
	svc := &stubBiliService{
		recommendFn: func(context.Context, int) ([]bili.Video, error) {
			return []bili.Video{{AID: 1, BVID: "BV1aa411c7m1", CID: 11, Title: "B站推荐视频"}}, nil
		},
	}
	dir := t.TempDir()
	settingsPath := filepath.Join(dir, "settings.json")
	a := withRoots(&app{
		pages:        []*page{stub("推荐", 1)},
		posted:       make(chan func(), 64),
		settingsFile: settingsPath,
		volume:       1,
		newBiliService: func(bili.Config) bili.Service {
			initCalls++
			return svc
		},
	})
	tt := newTester(a)
	tt.Frame()
	if a.bili != nil || initCalls != 0 {
		t.Fatalf("expected lazy bili init in Douyin mode, got initCalls=%d", initCalls)
	}

	// Cmd+3 enters MyBili mode (video community group primary).
	tt.Key(ui.Cmd, ui.Key3)
	tt.Frame()
	if a.mode != modeBili || a.windowTitle() != "MyBili" || a.brandLogo() != biliLogo {
		t.Fatalf("mode=%v title=%q logo=%v", a.mode, a.windowTitle(), a.brandLogo())
	}
	if p := paletteFor(false, modeBili); p.accent != biliAccent {
		t.Fatalf("modeBili accent = %v, want %v", p.accent, biliAccent)
	}
	if initCalls != 1 {
		t.Fatalf("initCalls = %d, want 1", initCalls)
	}

	// Verify persisted mode restores cleanly.
	flushTestSettings(t, a)
	reloaded := &app{}
	reloaded.loadSettings(settingsPath)
	if reloaded.mode != modeBili {
		t.Fatalf("reloaded mode = %v, want modeBili", reloaded.mode)
	}
}

type orderedBiliSearch struct{ *stubBiliService }

func (s orderedBiliSearch) SearchWithOrder(_ context.Context, keyword string, page int, order bili.SearchOrder) ([]bili.Video, bool, error) {
	title := fmt.Sprintf("%s-%s-%d", keyword, order, page)
	return []bili.Video{{BVID: title, Title: title}}, page == 1, nil
}

func TestBiliVideoSearchSort(t *testing.T) {
	a, tt, _ := newBiliTestApp(t, orderedBiliSearch{&stubBiliService{}})
	a.switchMode(modeBili)
	a.biliSearch("猫")
	waitUntil(t, a, tt, "default order", func() bool { return tt.HasText("猫-totalrank-1") })
	for _, tab := range []string{"番剧/影视", "直播", "UP 主", "视频"} {
		if err := tt.Click(tab); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if tt.HasText("综合排序") != (tab == "视频") {
			t.Fatalf("unexpected sort bar on %s: %q", tab, tt.Texts())
		}
	}
	for _, opt := range []struct{ label, order string }{
		{"最多播放", "click"}, {"最新发布", "pubdate"}, {"最多弹幕", "dm"}, {"最多收藏", "stow"},
	} {
		if err := tt.Click(opt.label); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, a, tt, opt.label, func() bool { return tt.HasText("猫-" + opt.order + "-2") })
		if !tt.HasText("猫-"+opt.order+"-1") || tt.HasText("猫-totalrank-1") {
			t.Fatalf("stale or missing results for %s: %q", opt.label, tt.Texts())
		}
	}
	a.biliSearch("狗")
	waitUntil(t, a, tt, "new keyword resets order", func() bool { return tt.HasText("狗-totalrank-1") })
}

func TestBiliOriginalHomepagePartitionsRefreshPopularRankSearch(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{
		recommendFn: func(_ context.Context, freshIdx int) ([]bili.Video, error) {
			if freshIdx == 1 {
				return []bili.Video{
					{
						AID: 10, BVID: "BV1rcmd00001", CID: 101,
						Title:    "Go 原生桌面客户端实录",
						Duration: 754 * time.Second,
						Owner:    bili.Author{MID: 1, Name: "硬核UP"},
						Stat:     bili.Stat{View: 125000, Danmaku: 430},
					},
				}, nil
			}
			return []bili.Video{
				{
					AID: 11, BVID: "BV1rcmd00002", CID: 102,
					Title: "换一换后的新推荐",
					Owner: bili.Author{MID: 2, Name: "二号UP"},
				},
			}, nil
		},
		regionFn: func(_ context.Context, tid int, _ int) ([]bili.Video, bool, error) {
			return []bili.Video{
				{AID: 20, BVID: "BV1food00001", CID: 201, Title: "深夜拉面探店", Owner: bili.Author{Name: "美食家"}},
			}, true, nil
		},
		popularFn: func(context.Context, int) ([]bili.Video, bool, error) {
			return []bili.Video{
				{AID: 30, BVID: "BV1hot000001", CID: 301, Title: "全站热门第一弹", Owner: bili.Author{Name: "热门UP"}},
			}, false, nil
		},
		rankingFn: func(_ context.Context, rid int) ([]bili.Video, error) {
			if rid == 1010 {
				return []bili.Video{{AID: 41, BVID: "BV1rk0000002", CID: 402, Title: "知识区榜首", Owner: bili.Author{Name: "教授"}}}, nil
			}
			return []bili.Video{{AID: 40, BVID: "BV1rk0000001", CID: 401, Title: "全站排行榜冠军", Owner: bili.Author{Name: "冠军UP"}}}, nil
		},
		hotSearchFn: func(context.Context) ([]bili.HotWord, error) {
			return []bili.HotWord{{Keyword: "黑神话", ShowName: "黑神话新实机"}}, nil
		},
		searchFn: func(_ context.Context, kw string, _ int) ([]bili.Video, bool, error) {
			return []bili.Video{{AID: 50, BVID: "BV1srch00001", CID: 501, Title: "搜索结果：" + kw, Owner: bili.Author{Name: "搜索UP"}}}, false, nil
		},
	}

	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	tt.Frame()
	waitUntil(t, a, tt, "home recommend and hot search loaded", func() bool {
		return a.bili != nil && a.bili.hotLoaded && a.bili.homeList(0).loaded
	})

	if !tt.HasText("Go 原生桌面客户端实录") || !tt.HasText("12.5万") || !tt.HasText("12:34") || !tt.HasText("硬核UP") {
		t.Fatalf("homepage card missing expected fields: %q", tt.Texts())
	}

	// "换一换" loads a fresh batch and replaces the screen.
	if err := tt.Click("换一换"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "home refreshed batch", func() bool {
		return a.bili.homeList(0).loaded && len(a.bili.homeList(0).items) == 1 && a.bili.homeList(0).items[0].BVID == "BV1rcmd00002"
	})
	if !tt.HasText("换一换后的新推荐") {
		t.Fatalf("refreshed batch not visible: %q", tt.Texts())
	}

	// Switch to 美食 partition (v2 tid 1020).
	if err := tt.Click("美食"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "food partition loaded", func() bool {
		return a.bili.partitionID == 1020 && a.bili.homeList(1020).loaded
	})
	if !tt.HasText("深夜拉面探店") {
		t.Fatalf("food partition card missing: %q", tt.Texts())
	}

	// Switch to 热门 and 排行榜.
	a.biliSelectRoot(biliRootPopular)
	tt.Frame()
	waitUntil(t, a, tt, "popular loaded", func() bool { return a.bili.popular.loaded })
	if !tt.HasText("全站热门第一弹") {
		t.Fatalf("popular item missing: %q", tt.Texts())
	}

	a.biliSelectRoot(biliRootRank)
	tt.Frame()
	waitUntil(t, a, tt, "rank loaded", func() bool { return a.bili.rankList(0).loaded })
	if !tt.HasText("全站排行榜冠军") {
		t.Fatalf("rank item missing: %q", tt.Texts())
	}
	if err := tt.Click("知识"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "knowledge rank loaded", func() bool { return a.bili.rankRID == 1010 && a.bili.rankList(1010).loaded })
	if !tt.HasText("知识区榜首") {
		t.Fatalf("knowledge rank missing: %q", tt.Texts())
	}

	// Search keyword and verify results.
	a.biliSearch("Go语言")
	tt.Frame()
	waitUntil(t, a, tt, "search loaded", func() bool {
		top := a.bili.top()
		return top != nil && top.kind == biliPageSearch && top.results.loaded
	})
	if !tt.HasText("搜索结果：Go语言") {
		t.Fatalf("search result missing: %q", tt.Texts())
	}

	// Direct BV ID input opens the player immediately.
	a.biliSearch("https://www.bilibili.com/video/BV1nVs16tESg/")
	tt.Frame()
	if !a.biliPlaying() || a.bili.player.video.BVID != "BV1nVs16tESg" {
		t.Fatalf("direct BV search did not open player: playing=%v", a.biliPlaying())
	}

	// Render cleanly in dark theme as well.
	a.orbit.theme = "dark"
	tt.Frame()
}

func TestBiliPlayerMultiPartDanmakuCommentsAndRelated(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{
		recommendFn: func(context.Context, int) ([]bili.Video, error) {
			return []bili.Video{{
				AID: 100, BVID: "BV1play00001", CID: 1001,
				Title: "多P教学视频", Duration: 3 * time.Minute,
				Owner: bili.Author{MID: 9, Name: "讲师甲"},
				Stat:  bili.Stat{View: 88000, Danmaku: 520, Like: 6600, Coin: 3200, Favorite: 4100},
			}}, nil
		},
		detailFn: func(_ context.Context, bvid string) (bili.VideoDetail, error) {
			if bvid == "BV1rel000002" {
				return bili.VideoDetail{
					Video: bili.Video{AID: 200, BVID: bvid, CID: 2001, Title: "相关下一条", Duration: 2 * time.Minute},
					Pages: []bili.Page{{CID: 2001, Index: 1, Part: "正片", Duration: 2 * time.Minute}},
				}, nil
			}
			return bili.VideoDetail{
				Video: bili.Video{
					AID: 100, BVID: bvid, CID: 1001, Title: "多P教学视频",
					Desc: "这是简介内容", Duration: 3 * time.Minute,
					Owner: bili.Author{MID: 9, Name: "讲师甲"},
					Stat:  bili.Stat{View: 88000, Danmaku: 520, Like: 6600, Coin: 3200, Favorite: 4100},
				},
				Pages: []bili.Page{
					{CID: 1001, Index: 1, Part: "第一章", Duration: 3 * time.Minute},
					{CID: 1002, Index: 2, Part: "第二章", Duration: 4 * time.Minute},
				},
			}, nil
		},
		danmakuFn: func(_ context.Context, cid int64, _ time.Duration) ([]bili.Danmaku, error) {
			if cid == 1002 {
				return []bili.Danmaku{{ID: 2, At: 25 * time.Second, Mode: 1, Color: 0xFFFFFF, Text: "第二章打卡"}}, nil
			}
			return []bili.Danmaku{{ID: 1, At: 15 * time.Second, Mode: 1, Color: 0xFB7299, Text: "前方高能弹幕"}}, nil
		},
		commentsFn: func(_ context.Context, aid int64, _ string, _ int) (bili.CommentPage, error) {
			return bili.CommentPage{
				Items: []bili.Comment{{
					RPID: 700, MID: 77, Author: "观众A", Content: "讲得真清楚", Likes: 99, ReplyCount: 1, Location: "北京",
				}},
				Total:        50,
				GuestLimited: true,
			}, nil
		},
		repliesFn: func(_ context.Context, _, _ int64, _ int) (bili.CommentPage, error) {
			return bili.CommentPage{
				Items: []bili.Comment{{RPID: 701, Author: "观众B", Content: "同感！"}},
			}, nil
		},
		relatedFn: func(context.Context, string) ([]bili.Video, error) {
			return []bili.Video{{AID: 200, BVID: "BV1rel000002", CID: 2001, Title: "相关下一条", Owner: bili.Author{Name: "关联UP"}}}, nil
		},
	}

	a, tt, opened := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	tt.Frame()
	waitUntil(t, a, tt, "home loaded", func() bool { return a.bili.homeList(0).loaded })

	if err := tt.Click("多P教学视频"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "player, detail, danmaku, comments, related loaded", func() bool {
		bp := a.bili.player
		return bp != nil && bp.pl.vp != nil && bp.detailLoaded && bp.dmLoaded && bp.relatedLoaded && bp.comments != nil && bp.comments.loaded
	})

	if opened.len() != 1 || opened.at(0).opts.Headers["Referer"] == "" {
		t.Fatalf("expected PlayURL opened with Bilibili Referer header, got %d", opened.len())
	}

	// Space pauses, Right seeks +5s.
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if !a.bili.player.paused {
		t.Fatal("expected Space to pause Bilibili playback")
	}
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	p0 := opened.at(0)
	p0.mu.Lock()
	seeks0 := append([]time.Duration(nil), p0.seeks...)
	p0.mu.Unlock()
	if len(seeks0) == 0 || seeks0[0] != 5*time.Second {
		t.Fatalf("expected Right arrow to seek +5s, got seeks=%v", seeks0)
	}

	// Switch to part 2 via 选集 tab.
	a.bili.player.drawerTab = biliDrawerTabParts
	tt.Frame()
	if err := tt.Click("P2  第二章"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "part 2 stream and danmaku loaded", func() bool {
		return a.bili.player.partIdx == 1 && a.bili.player.pl.vp != nil && opened.len() == 2 && a.bili.player.dmLoaded && len(a.bili.player.danmaku) == 1 && a.bili.player.danmaku[0].Text == "第二章打卡"
	})
	p0.mu.Lock()
	p0Closed := p0.closed
	p0.mu.Unlock()
	if !p0Closed {
		t.Fatal("expected part 1 player closed on part switch")
	}

	// Danmaku drawer click seeks to bullet timestamp.
	a.bili.player.drawerTab = biliDrawerTabDanmaku
	tt.Frame()
	if err := tt.Click("00:25 第二章打卡"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := opened.at(1).Position(); got != 25*time.Second {
		t.Fatalf("danmaku click seek pos = %v, want 25s", got)
	}

	// Comments drawer renders comment, expands replies, and shows guest notice.
	a.bili.player.drawerTab = biliDrawerTabComments
	tt.Frame()
	if !tt.HasText("讲得真清楚") || !tt.HasText("游客模式") {
		t.Fatalf("comments drawer missing content: %q", tt.Texts())
	}
	if err := tt.Click("共 1 条回复 ›"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "sub replies loaded", func() bool {
		th := a.bili.player.comments.threads[700]
		return th != nil && th.loaded && len(th.items) == 1
	})
	if !tt.HasText("同感！") {
		t.Fatalf("expanded reply missing: %q", tt.Texts())
	}

	// Related tab click switches to the related video.
	a.bili.player.drawerTab = biliDrawerTabRelated
	tt.Frame()
	if err := tt.Click("相关下一条"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "related video playing", func() bool {
		return a.bili.player != nil && a.bili.player.video.BVID == "BV1rel000002" && a.bili.player.pl.vp != nil && opened.len() == 3
	})

	// Escape exits player and closes media cleanly.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.biliPlaying() || a.bili.player != nil {
		t.Fatal("expected Escape to close Bilibili player and return to feed")
	}
	p2 := opened.at(2)
	p2.mu.Lock()
	p2Closed := p2.closed
	p2.mu.Unlock()
	if !p2Closed {
		t.Fatal("expected active player closed on Escape")
	}
}

func TestBiliQRLoginUpgradesPlayerToDASH(t *testing.T) {
	t.Parallel()
	var (
		mu        sync.Mutex
		pollCalls int
	)
	svc := &stubBiliService{}
	svc.recommendFn = func(context.Context, int) ([]bili.Video, error) {
		return []bili.Video{{
			AID: 200, BVID: "BV1dash000001", CID: 2001, Title: "4K 测试片",
			Duration: 3 * time.Minute, Owner: bili.Author{MID: 88, Name: "影视飓风"},
		}}, nil
	}
	svc.detailFn = func(_ context.Context, bvid string) (bili.VideoDetail, error) {
		return bili.VideoDetail{
			Video: bili.Video{AID: 200, BVID: bvid, CID: 2001, Title: "4K 测试片", Duration: 3 * time.Minute, Owner: bili.Author{MID: 88, Name: "影视飓风"}},
			Pages: []bili.Page{{CID: 2001, Index: 1, Part: "正片", Duration: 3 * time.Minute}},
		}, nil
	}
	svc.playURLFn = func(_ context.Context, bvid string, cid int64, _ int) (bili.Playback, error) {
		if svc.LoggedIn() {
			return bili.Playback{
				BVID: bvid, CID: cid, Quality: 80, QualityLabel: "1080P",
				URL:      "https://upos.bilivideo.com/v1080.m4s",
				Duration: 3 * time.Minute,
				DASH: &bili.DASHStream{
					Video: bili.DASHMedia{ID: 80, URLs: []string{"https://upos.bilivideo.com/v1080.m4s"}, InitRange: "0-983", IndexRange: "984-1527", Codecs: "avc1.640032", Width: 1920, Height: 1080},
					Audio: &bili.DASHMedia{ID: 30280, URLs: []string{"https://upos.bilivideo.com/a192.m4s"}, InitRange: "0-600", IndexRange: "601-900", Codecs: "mp4a.40.2"},
				},
				MediaHeaders: map[string]string{"Referer": "https://www.bilibili.com/"},
			}, nil
		}
		return bili.Playback{
			BVID: bvid, CID: cid, Quality: 64, QualityLabel: "720P",
			URL:          "https://upos.bilivideo.com/720.mp4",
			Duration:     3 * time.Minute,
			MediaHeaders: map[string]string{"Referer": "https://www.bilibili.com/"},
		}, nil
	}
	svc.qrPollFn = func(context.Context, string) (bili.QRPollResult, error) {
		mu.Lock()
		pollCalls++
		n := pollCalls
		mu.Unlock()
		if n == 1 {
			return bili.QRPollResult{Status: bili.QRScanned, Message: "已扫码，请在手机上点击确认"}, nil
		}
		acc := bili.Account{MID: 42000, Name: "大会员测试号", Level: 6, VIPType: 2, VIPLabel: "年度大会员", Coins: 66}
		svc.mu.Lock()
		svc.loggedIn = true
		svc.account = acc
		svc.mu.Unlock()
		return bili.QRPollResult{Status: bili.QRSuccess, Message: "登录成功", Account: acc}, nil
	}

	a, tt, opened := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	a.bili.qrPollInterval = 15 * time.Millisecond
	waitUntil(t, a, tt, "feed loaded", func() bool { return tt.HasText("4K 测试片") })

	if err := tt.Click("4K 测试片"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "guest 720p opened", func() bool {
		return a.bili.player != nil && a.bili.player.pl.vp != nil && opened.len() == 1
	})
	if opened.at(0).opts.DASH != nil {
		t.Fatal("expected guest playback to use 720P durl without DASH")
	}

	// Click top-right 登录 -> QR dialog opens, polls to success, upgrades active video to 1080P DASH!
	if err := tt.Click("登录"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "QR login succeeded and upgraded stream to DASH", func() bool {
		return a.bili.signedIn && !a.bili.loginOpen && opened.len() == 2 && a.bili.player != nil && a.bili.player.pl.vp != nil
	})
	if a.bili.account.Name != "大会员测试号" {
		t.Fatalf("unexpected signed-in account: %+v", a.bili.account)
	}
	if opened.at(1).opts.DASH == nil || opened.at(1).opts.DASH.Video.Width != 1920 || opened.at(1).opts.DASH.Audio == nil {
		t.Fatalf("expected post-login reload to use DASH with video+audio, got %+v", opened.at(1).opts.DASH)
	}
}

func TestBiliSubtitlesChaptersAndInteractions(t *testing.T) {
	t.Parallel()
	var (
		mu             sync.Mutex
		likedVideo     bool
		followedAuthor bool
		sentDanmaku    string
		postedComment  string
		likedCommentID int64
	)
	svc := &stubBiliService{
		loggedIn: true,
		account:  bili.Account{MID: 77, Name: "小明", Level: 5},
	}
	svc.recommendFn = func(context.Context, int) ([]bili.Video, error) {
		return []bili.Video{{
			AID: 300, BVID: "BV1sub000001", CID: 3001, Title: "字幕互动测试",
			Duration: 2 * time.Minute, Owner: bili.Author{MID: 99, Name: "老师UP"},
			Stat: bili.Stat{View: 1000, Like: 10, Coin: 5, Favorite: 3},
		}}, nil
	}
	svc.detailFn = func(_ context.Context, bvid string) (bili.VideoDetail, error) {
		return bili.VideoDetail{
			Video: bili.Video{
				AID: 300, BVID: bvid, CID: 3001, Title: "字幕互动测试",
				Duration: 2 * time.Minute, Owner: bili.Author{MID: 99, Name: "老师UP"},
				Stat: bili.Stat{View: 1000, Like: 10, Coin: 5, Favorite: 3},
			},
			Pages: []bili.Page{{CID: 3001, Index: 1, Part: "P1", Duration: 2 * time.Minute}},
		}, nil
	}
	svc.playerInfoFn = func(context.Context, string, int64) (bili.PlayerInfo, error) {
		return bili.PlayerInfo{
			Subtitles: []bili.SubtitleTrack{{ID: 1, Lang: "ai-zh", Label: "中文（自动生成）", URL: "https://aisubtitle.hdslb.com/1.json"}},
			Chapters:  []bili.Chapter{{From: 0, To: 30 * time.Second, Title: "片头"}, {From: 30 * time.Second, To: 2 * time.Minute, Title: "正片"}},
		}, nil
	}
	svc.fetchSubtitleFn = func(context.Context, string) ([]bili.SubtitleCue, error) {
		return []bili.SubtitleCue{{From: 0, To: 10 * time.Second, Text: "这里是字幕测试文本"}}, nil
	}
	svc.commentsFn = func(context.Context, int64, string, int) (bili.CommentPage, error) {
		return bili.CommentPage{
			Total: 1,
			Items: []bili.Comment{{RPID: 555, Author: "热评用户", Content: "前排支持", Likes: 8}},
		}, nil
	}
	svc.likeVideoFn = func(_ context.Context, _ string, like bool) error {
		mu.Lock()
		likedVideo = like
		mu.Unlock()
		return nil
	}
	svc.followAuthorFn = func(_ context.Context, _ int64, follow bool) error {
		mu.Lock()
		followedAuthor = follow
		mu.Unlock()
		return nil
	}
	svc.sendDanmakuFn = func(_ context.Context, _, _ int64, _ time.Duration, text string, _ uint32, _ int) (int64, error) {
		mu.Lock()
		sentDanmaku = text
		mu.Unlock()
		return 12345, nil
	}
	svc.postCommentFn = func(_ context.Context, _, _, _ int64, msg string) (bili.Comment, error) {
		mu.Lock()
		postedComment = msg
		mu.Unlock()
		return bili.Comment{RPID: 556, Author: "小明", Content: msg, Created: time.Now()}, nil
	}
	svc.likeCommentFn = func(_ context.Context, _, rpid int64, _ bool) error {
		mu.Lock()
		likedCommentID = rpid
		mu.Unlock()
		return nil
	}

	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	waitUntil(t, a, tt, "feed ready", func() bool { return tt.HasText("字幕互动测试") })
	if err := tt.Click("字幕互动测试"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "player + info + comments loaded", func() bool {
		bp := a.bili.player
		return bp != nil && bp.pl.vp != nil && bp.infoLoaded && bp.comments != nil && bp.comments.loaded
	})

	// Select subtitle track -> verify subtitle cue renders on stage!
	a.biliSelectSubtitle(a.bili.player, 0)
	waitUntil(t, a, tt, "subtitle cue visible", func() bool {
		return len(a.bili.player.subCues) == 1 && tt.HasText("这里是字幕测试文本")
	})

	// Click + 关注 and Like button.
	if err := tt.Click("+ 关注"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("10"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "follow and like updated", func() bool {
		return a.bili.player.following && a.bili.player.rel.Liked && a.bili.player.video.Stat.Like == 11
	})

	// Post comment and like existing comment.
	a.bili.player.cmDraft = "做得很棒"
	a.biliPostComment(a.bili.player.commentPanel())
	a.biliToggleCommentLike(a.bili.player.comments, 555)
	waitUntil(t, a, tt, "comment posted", func() bool {
		return len(a.bili.player.comments.items) == 2 && a.bili.player.comments.items[0].Content == "做得很棒"
	})

	// Send danmaku -> optimistically inserted into bp.danmaku!
	a.bili.player.dmDraft = "弹幕打卡"
	a.biliSendDanmaku(a.bili.player)
	waitUntil(t, a, tt, "danmaku sent and inserted", func() bool {
		return len(a.bili.player.danmaku) == 1 && a.bili.player.danmaku[0].Text == "弹幕打卡"
	})

	mu.Lock()
	defer mu.Unlock()
	if !likedVideo || !followedAuthor || sentDanmaku != "弹幕打卡" || postedComment != "做得很棒" || likedCommentID != 555 {
		t.Fatalf("missing service calls: like=%v follow=%v dm=%q cm=%q likeCm=%d", likedVideo, followedAuthor, sentDanmaku, postedComment, likedCommentID)
	}
}

func TestBiliPhase3DynamicMineSpacePGCAndLive(t *testing.T) {
	t.Parallel()
	var (
		mu          sync.Mutex
		wsClosed    bool
		sentLiveMsg string
	)
	svc := &stubBiliService{
		loggedIn: true,
		account:  bili.Account{MID: 77, Name: "小明", Level: 6, VIPType: 2},
	}
	svc.dynamicFn = func(context.Context, bili.DynamicQuery) (bili.DynamicPage, error) {
		return bili.DynamicPage{Items: []bili.Video{{BVID: "BV1dyn000001", CID: 11, Title: "动态新片", Owner: bili.Author{MID: 99, Name: "影视飓风"}}}}, nil
	}
	svc.historyFn = func(context.Context, bili.HistoryCursor) (bili.HistoryPage, error) {
		return bili.HistoryPage{Items: []bili.HistoryItem{{Video: bili.Video{BVID: "BV1his000001", CID: 12, Title: "历史回看", Duration: 5 * time.Minute}, Progress: 90 * time.Second}}}, nil
	}
	svc.favFoldersFn = func(context.Context, int64) ([]bili.FavFolder, error) {
		return []bili.FavFolder{{ID: 501, Title: "默认收藏夹", Count: 1}}, nil
	}
	svc.favResourcesFn = func(context.Context, int64, int) ([]bili.Video, bool, error) {
		return []bili.Video{{BVID: "BV1fav000001", Title: "收藏好片"}}, false, nil
	}
	svc.watchLaterFn = func(context.Context) ([]bili.Video, error) {
		return []bili.Video{{AID: 800, BVID: "BV1wl0000001", Title: "稍后再看片"}}, nil
	}
	svc.spaceProfileFn = func(_ context.Context, mid int64) (bili.SpaceProfile, error) {
		return bili.SpaceProfile{MID: mid, Name: "影视飓风", Fans: 19000000, Level: 6, Sign: "无限进步"}, nil
	}
	svc.spaceVideosFn = func(context.Context, int64, int, string, string) ([]bili.Video, bool, bool, error) {
		return []bili.Video{{BVID: "BV1spc000001", Title: "空间投稿1"}}, false, false, nil
	}
	svc.pgcIndexFn = func(context.Context, int, int) ([]bili.PGCSeason, bool, error) {
		return []bili.PGCSeason{{SeasonID: 47836, Title: "测试番剧", Badge: "大会员", IndexShow: "全2话", Score: "9.8"}}, false, nil
	}
	svc.pgcDetailFn = func(context.Context, int64, int64) (bili.PGCSeason, error) {
		return bili.PGCSeason{
			SeasonID: 47836, Title: "测试番剧", IndexShow: "全2话", Score: "9.8",
			Episodes: []bili.PGCEpisode{
				{EPID: 1001, AID: 1, CID: 2001, BVID: "BV1ep1000001", Title: "1", LongTitle: "开篇", Duration: 24 * time.Minute},
				{EPID: 1002, AID: 2, CID: 2002, BVID: "BV1ep2000002", Title: "2", LongTitle: "激战", Duration: 24 * time.Minute},
			},
		}, nil
	}
	svc.liveFollowingFn = func(context.Context, int) ([]bili.LiveRoom, bool, error) {
		return []bili.LiveRoom{{RoomID: 7777, UID: 77, Title: "关注的画师开播", LiveStatus: 1}}, false, nil
	}
	svc.liveRecFn = func(context.Context, int) ([]bili.LiveRoom, bool, error) {
		return []bili.LiveRoom{{RoomID: 8888, UID: 99, Title: "直播写代码", UName: "技术主播", AreaName: "科技", Online: 12000, LiveStatus: 1}}, false, nil
	}
	svc.liveConnectFn = func(_ context.Context, _ int64, onEvent func(bili.LiveEvent)) (func(), error) {
		go func() {
			time.Sleep(15 * time.Millisecond)
			onEvent(bili.LiveEvent{Kind: bili.LiveEventDanmaku, User: "观众A", Text: "实时弹幕到达"})
			onEvent(bili.LiveEvent{Kind: bili.LiveEventSuperChat, User: "老板B", Text: "给主播加鸡腿", PriceCNY: 30})
		}()
		return func() {
			mu.Lock()
			wsClosed = true
			mu.Unlock()
		}, nil
	}
	svc.sendLiveDMFn = func(_ context.Context, _ int64, msg string) error {
		mu.Lock()
		sentLiveMsg = msg
		mu.Unlock()
		return nil
	}

	a, tt, opened := newBiliTestApp(t, svc)
	a.switchMode(modeBili)

	// 1. Dynamic tab
	a.biliSelectRoot(biliRootDynamic)
	waitUntil(t, a, tt, "dynamic loaded", func() bool { return tt.HasText("动态新片") })

	// 2. Mine tabs: History -> Favorites -> Watch Later
	a.biliSelectRoot(biliRootMine)
	waitUntil(t, a, tt, "history loaded", func() bool { return tt.HasText("历史回看") })
	if err := tt.Click("收藏夹"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "favorites loaded", func() bool { return tt.HasText("收藏好片") })
	if err := tt.Click("稍后再看"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "watch later loaded", func() bool { return tt.HasText("稍后再看片") })

	// 3. UP Space
	a.biliOpenSpace(99, "影视飓风", "")
	waitUntil(t, a, tt, "space loaded", func() bool { return tt.HasText("无限进步") && tt.HasText("空间投稿1") })

	// 4. PGC catalog -> open season -> plays EP1 -> switch to EP2
	a.biliSelectRoot(biliRootPGC)
	waitUntil(t, a, tt, "pgc catalog loaded", func() bool { return tt.HasText("测试番剧") })
	if err := tt.Click("测试番剧"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "pgc ep1 playing", func() bool {
		return a.bili.player != nil && a.bili.player.pgc != nil && a.bili.player.pl.vp != nil && opened.len() == 1
	})
	click(t, tt, "选集 2")
	if err := tt.Click("第2话  激战"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "pgc ep2 playing", func() bool {
		return a.bili.player.pgcEpIdx == 1 && a.bili.player.pl.vp != nil && opened.len() == 2
	})

	// 5. Live lobby -> open live room -> receive WS danmaku + SC -> send chat -> Escape closes WS
	a.biliSelectRoot(biliRootLive)
	waitUntil(t, a, tt, "live lobby loaded", func() bool { return tt.HasText("直播写代码") })
	click(t, tt, "关注直播")
	waitUntil(t, a, tt, "followed room", func() bool { return tt.HasText("关注的画师开播") })
	svc.mu.Lock()
	svc.liveFollowingFn = nil
	svc.mu.Unlock()
	click(t, tt, "刷新")
	waitUntil(t, a, tt, "followed stream ended", func() bool { return tt.HasText("关注的 UP 主暂未开播") })
	if tt.HasText("直播写代码") || tt.HasText("关注的画师开播") {
		t.Fatal("refresh included a recommendation or an offline room")
	}
	click(t, tt, "直播")
	if err := tt.Click("直播写代码"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "live stream + WS events arrived", func() bool {
		return a.bili.live != nil && a.bili.live.pl.vp != nil && a.bili.live.wsOnline && tt.HasText("实时弹幕到达") && tt.HasText("给主播加鸡腿")
	})
	lp := a.bili.live
	n := len(lp.messages)
	lp.chatDraft = "主播666"
	a.biliSendLiveChat(a.bili.live)
	a.biliHandleLiveEvent(lp, bili.LiveEvent{Kind: bili.LiveEventDanmaku, User: "我", Text: "主播666"})
	waitUntil(t, a, tt, "live chat sent", func() bool { return !lp.chatSending && lp.chatDraft == "" })
	if len(lp.messages) != n+1 || !tt.HasText("主播666") {
		t.Fatalf("push before receipt: %v", lp.messages[n:])
	}

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.biliLivePlaying() || a.bili.live != nil {
		t.Fatal("expected Escape to exit live room")
	}
	mu.Lock()
	defer mu.Unlock()
	if !wsClosed || sentLiveMsg != "主播666" {
		t.Fatalf("expected WS closed and chat sent: wsClosed=%v msg=%q", wsClosed, sentLiveMsg)
	}
}

func TestBiliMovieRedirectPlaysChineseEdition(t *testing.T) {
	const epID, cid = 8709645, 44305089213
	v := bili.Video{BVID: "BV1gnCizmEBU", Title: "【波斯王子：时之刃】中文版"}
	svc := &stubBiliService{
		detailFn: func(context.Context, string) (bili.VideoDetail, error) {
			return bili.VideoDetail{Video: bili.Video{BVID: v.BVID, EPID: epID, CID: cid}}, nil
		},
		pgcDetailFn: func(_ context.Context, _, ep int64) (bili.PGCSeason, error) {
			if ep != epID {
				t.Errorf("season lookup ep%d", ep)
			}
			return bili.PGCSeason{SeasonID: 373526, Episodes: []bili.PGCEpisode{
				{EPID: 8709643, CID: 44305089102, Title: "原版"},
				{EPID: epID, CID: cid, Title: "中文版", BVID: v.BVID},
			}}, nil
		},
	}
	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	a.biliOpenVideo(v)
	bp := a.bili.player
	waitUntil(t, a, tt, "movie opened", func() bool { return bp.pl.vp != nil || bp.errMsg != "" })
	if bp.pgc == nil || bp.pgcEpIdx != 1 || bp.pb.CID != cid || bp.pb.URL != "https://cdn.example/pgc.mp4" {
		t.Fatalf("episode index %d, cid %d, error %q", bp.pgcEpIdx, bp.pb.CID, bp.errMsg)
	}
}

func TestBiliMovieRetryIgnoresArchiveCID(t *testing.T) {
	var calls atomic.Int32
	svc := &stubBiliService{
		detailFn: func(context.Context, string) (bili.VideoDetail, error) {
			return bili.VideoDetail{Video: bili.Video{EPID: 42}}, nil
		},
		pgcDetailFn: func(context.Context, int64, int64) (bili.PGCSeason, error) {
			if calls.Add(1) == 1 {
				return bili.PGCSeason{}, errors.New("剧集加载失败")
			}
			return bili.PGCSeason{Episodes: []bili.PGCEpisode{{EPID: 42, CID: 99}}}, nil
		},
	}
	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	a.biliOpenVideo(bili.Video{BVID: "BV1gnCizmEBU", CID: 11})
	bp := a.bili.player
	waitUntil(t, a, tt, "episode retry", func() bool { return tt.HasText("剧集加载失败") })
	click(t, tt, "重试")
	waitUntil(t, a, tt, "episode playing", func() bool { return bp.pl.vp != nil })
	if bp.pb.CID != 99 || calls.Load() != 2 {
		t.Fatalf("retry played cid%d after %d lookups", bp.pb.CID, calls.Load())
	}
}

func TestBiliDASHCoreMediaFallbackAndQualityRetention(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{
		loggedIn: true,
		account:  bili.Account{MID: 77, Name: "Margma", VIPType: 2},
		pgcDetailFn: func(context.Context, int64, int64) (bili.PGCSeason, error) {
			return bili.PGCSeason{
				SeasonID: 28747, Title: "凡人修仙传",
				Episodes: []bili.PGCEpisode{
					{EPID: 733316, AID: 1, CID: 1022370693, BVID: "BV1fr0000001", Title: "1", LongTitle: "风起天南", Duration: 20 * time.Minute},
					{EPID: 733317, AID: 2, CID: 1022370694, BVID: "BV1fr0000002", Title: "正片", LongTitle: "特别篇", Duration: 20 * time.Minute},
				},
			}, nil
		},
		pgcPlayURLFn: func(context.Context, int64, int64, int) (bili.Playback, error) {
			return bili.Playback{
				BVID: "ep733316", CID: 1022370693, Quality: 120, QualityLabel: "4K",
				AcceptQualities: []bili.QualityOption{
					{QN: 125, Label: "真彩 HDR"},
					{QN: 120, Label: "超清 4K"},
					{QN: 80, Label: "高清 1080P"},
				},
				URL:      "https://cdn.example/4k.m4s",
				Duration: 20 * time.Minute,
				DASH: &bili.DASHStream{
					Video: bili.DASHMedia{ID: 120, URLs: []string{"https://cdn.example/4k.m4s"}, InitRange: "0-99", IndexRange: "100-199", Codecs: "hev1.1.6.L153.90"},
				},
				FallbackDASH: []*bili.DASHStream{
					{Video: bili.DASHMedia{ID: 80, URLs: []string{"https://cdn.example/1080p.m4s"}, InitRange: "0-99", IndexRange: "100-199", Codecs: "avc1.640032"}},
				},
				MediaHeaders: map[string]string{"Referer": "https://www.bilibili.com/"},
			}, nil
		},
	}

	a, tt, opened := newBiliTestApp(t, svc)
	var attempts int
	a.openBiliStream = func(_ context.Context, rawURL string, opts media.StreamOptions, _ bool) (players, error) {
		attempts++
		if attempts == 1 {
			return players{}, errors.New("media: The operation couldn't be completed. (CoreMediaErrorDomain error -12927.)")
		}
		fp := &fakeHGVideoPlayer{url: rawURL, opts: opts, dur: 20 * time.Minute, volume: 1, speed: 1}
		opened.add(fp)
		return players{vp: fp}, nil
	}

	a.switchMode(modeBili)
	a.biliOpenPGC(28747, 733316, "凡人修仙传", "")
	waitUntil(t, a, tt, "PGC auto-recovered from -12927 via FallbackDASH", func() bool {
		return a.bili.player != nil && a.bili.player.pl.vp != nil && a.bili.player.errMsg == ""
	})
	if a.bili.player.pb.Quality != 80 || a.bili.player.pb.QualityLabel != "1080P" {
		t.Fatalf("expected fallback quality 80/1080P, got %d/%q", a.bili.player.pb.Quality, a.bili.player.pb.QualityLabel)
	}
	if len(a.bili.player.pb.AcceptQualities) != 3 {
		t.Fatalf("expected 3 AcceptQualities preserved, got %d", len(a.bili.player.pb.AcceptQualities))
	}
	if got := pgcEpisodeLabel(bili.PGCEpisode{Title: "正片", LongTitle: "特别篇"}); got != "正片  特别篇" {
		t.Fatalf("pgcEpisodeLabel(non-numeric) = %q, want %q", got, "正片  特别篇")
	}

	// Verify AcceptQualities are preserved even when ALL streams fail (so quality menu works!).
	a.openBiliStream = func(context.Context, string, media.StreamOptions, bool) (players, error) {
		return players{}, errors.New("media: all failed")
	}
	a.biliPlayPGCEpisode(1)
	waitUntil(t, a, tt, "stream error surfaced with preserved AcceptQualities", func() bool {
		return a.bili.player != nil && a.bili.player.errMsg != "" && !a.bili.player.loading
	})
	if len(a.bili.player.pb.AcceptQualities) != 3 {
		t.Fatalf("expected AcceptQualities preserved on stream failure, got %d", len(a.bili.player.pb.AcceptQualities))
	}
}

// In a narrow 网页全屏 the player's bar gives up what it has no room for and
// stays inside the window, its 切换侧栏 kept, as 红果's.
func TestBiliPlayerNarrowTheaterBar(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{
		recommendFn: func(context.Context, int) ([]bili.Video, error) {
			return []bili.Video{{AID: 100, BVID: "BV1narrow001", CID: 1001, Title: "窄窗口视频", Duration: 3 * time.Minute}}, nil
		},
		detailFn: func(_ context.Context, bvid string) (bili.VideoDetail, error) {
			return bili.VideoDetail{Video: bili.Video{AID: 100, BVID: bvid, CID: 1001, Title: "窄窗口视频", Duration: 3 * time.Minute},
				Pages: []bili.Page{{CID: 1001, Index: 1, Part: "一", Duration: 3 * time.Minute}, {CID: 1002, Index: 2, Part: "二", Duration: 3 * time.Minute}}}, nil
		},
	}
	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	tt.Frame()
	waitUntil(t, a, tt, "home loaded", func() bool { return a.bili.homeList(0).loaded })
	if err := tt.Click("窄窗口视频"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "player ready", func() bool { return a.bili.player != nil && a.bili.player.pl.vp != nil && a.bili.player.detailLoaded })
	a.bili.player.paused, a.bili.player.drawerOpen, a.theater = true, false, true

	const w = 400
	tt.SetSize(w, 700)
	tt.Frame()
	tt.Frame()
	tt.Move(60, 400)
	tt.Frame()
	for _, name := range []string{"切换侧栏", "全屏", "音量"} {
		ai, ok := tt.Access(name)
		if !ok {
			t.Fatalf("%s gone from a %d px bar", name, w)
		}
		if ai.Bounds.X+ai.Bounds.W > w {
			t.Fatalf("%s at %+v, past the window's %d px", name, ai.Bounds, w)
		}
	}
}

func newBiliPlayingApp(t *testing.T, svc *stubBiliService) (*app, *ui.Tester) {
	t.Helper()
	svc.recommendFn = func(context.Context, int) ([]bili.Video, error) {
		return []bili.Video{{AID: 300, BVID: "BV1cm0000001", CID: 3001, Title: "评论区测试片", Duration: time.Minute, Owner: bili.Author{MID: 9, Name: "讲师甲"}}}, nil
	}
	svc.detailFn = func(_ context.Context, bvid string) (bili.VideoDetail, error) {
		v := bili.Video{AID: 300, BVID: bvid, CID: 3001, Title: "评论区测试片", Duration: time.Minute, Owner: bili.Author{MID: 9, Name: "讲师甲"}}
		return bili.VideoDetail{Video: v, Pages: []bili.Page{{CID: 3001, Index: 1, Part: "正片", Duration: time.Minute}}}, nil
	}
	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	tt.Frame()
	waitUntil(t, a, tt, "home loaded", func() bool { return a.bili.homeList(0).loaded })
	if err := tt.Click("评论区测试片"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "player loaded", func() bool {
		bp := a.bili.player
		return bp != nil && bp.detailLoaded && bp.comments != nil && bp.comments.loaded
	})
	return a, tt
}

func TestBiliCommentersOpenTheirSpace(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{}
	svc.commentsFn = func(context.Context, int64, string, int) (bili.CommentPage, error) {
		return bili.CommentPage{Items: []bili.Comment{{
			RPID: 800, MID: 77, Author: "观众A", Content: "说得对 @讲师甲",
			Segments:       []bili.CommentSegment{{Text: "说得对 "}, {Kind: bili.SegmentMention, Text: "@讲师甲", MID: 9}},
			PreviewReplies: []bili.Comment{{RPID: 801, MID: 78, Author: "观众B", ReplyTo: "观众A", ReplyToMID: 77, Content: "同意"}},
			ReplyCount:     1,
		}}}, nil
	}
	a, tt := newBiliPlayingApp(t, svc)
	a.bili.player.drawerTab = biliDrawerTabComments
	tt.Frame()

	open := func(label string, mid int64) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		top := a.bili.top()
		if top == nil || top.kind != biliPageSpace || top.space.mid != mid {
			t.Fatalf("after clicking %q top page = %+v, want space of %d", label, top, mid)
		}
		a.biliPop()
		waitUntil(t, a, tt, "the video plays again under its comments", func() bool {
			return a.bili.player != nil && a.bili.player.pl.vp != nil && tt.HasText("说得对 @讲师甲")
		})
	}
	open("查看 观众A 的主页", 77) // the avatar, then the name: both carry the label
	open("@讲师甲", 9)
	open("查看 观众B 的主页", 78)
	if !tt.HasText("同意") {
		t.Fatalf("comment drawer lost its replies: %q", tt.Texts())
	}
}

func TestBiliDialogButtonsTakeClicks(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{}
	svc.favFoldersFn = func(context.Context, int64) ([]bili.FavFolder, error) {
		return []bili.FavFolder{{ID: 501, Title: "默认收藏夹", Count: 1}}, nil
	}
	a, tt := newBiliPlayingApp(t, svc)
	b := a.bili
	b.signedIn = true
	b.account = bili.Account{MID: 1, Name: "Margma", Level: 5}
	tt.Frame()

	if err := tt.Click("Margma"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !b.accountOpen {
		t.Fatal("account card did not open")
	}
	if err := tt.Click("关闭"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if b.accountOpen {
		t.Fatal("the account card's close button did not close it")
	}

	a.biliOpenFavDialog(b.player)
	waitUntil(t, a, tt, "folders loaded", func() bool { return tt.HasText("默认收藏夹") })
	if err := tt.Click("默认收藏夹"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !b.player.favSelected[501] {
		t.Fatal("clicking a folder in the favorites dialog did not select it")
	}
	if err := tt.Click("关闭"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if b.player.favOpen {
		t.Fatal("the favorites dialog's close button did not close it")
	}
}

type landscapePlayer struct{ *fakeHGVideoPlayer }

func (landscapePlayer) Size() (int, int) { return 1920, 1080 }

// In 网页全屏, which draws no top bar, a press on the stage's top edge goes
// to moving the window, not to pausing; one lower down still pauses. The
// bullet comments of a 16:9 video stay out of the black bars above and below
// it in the tall stage.
func TestBiliTheaterStageMovesWindowAndKeepsCommentsOnPicture(t *testing.T) {
	svc := &stubBiliService{}
	var texts []bili.Danmaku
	for i := range 40 {
		texts = append(texts, bili.Danmaku{ID: int64(i + 1), At: time.Duration(i) * 50 * time.Millisecond, Mode: 1, Color: 0xFFFFFF, Text: fmt.Sprintf("画面上的第%d条弹幕", i)})
	}
	svc.danmakuFn = func(context.Context, int64, time.Duration) ([]bili.Danmaku, error) { return texts, nil }
	a, tt := newBiliPlayingApp(t, svc)
	open := a.openBiliStream
	a.openBiliStream = func(ctx context.Context, u string, o media.StreamOptions, f bool) (players, error) {
		p, err := open(ctx, u, o, f)
		p.vp = landscapePlayer{p.vp.(*fakeHGVideoPlayer)}
		return p, err
	}
	a.biliLoadStream(a.bili.player, a.bili.player.currentCID(), 2*time.Second)
	waitUntil(t, a, tt, "landscape stream and danmaku", func() bool {
		bp := a.bili.player
		_, ok := bp.pl.vp.(landscapePlayer)
		return ok && bp.dmLoaded
	})
	bp := a.bili.player
	bp.drawerOpen, a.theater = false, true
	tt.SetSize(800, 800)
	tt.Frame()
	tt.Advance(controlsHideAfter + time.Second) // the title strip hides with the controls
	tt.Frame()

	img := tt.Image()
	bright := func(y0, y1 int) int {
		n := 0
		for y := y0; y < y1; y++ {
			for x := 0; x < img.Rect.Dx(); x++ {
				i := img.PixOffset(x, y)
				if img.Pix[i] > 200 && img.Pix[i+1] > 200 && img.Pix[i+2] > 200 {
					n++
				}
			}
		}
		return n
	}
	sc := float64(img.Rect.Dy()) / 800
	bar := int(float64(800-800*9/16) / 2 * sc) // a 16:9 picture 800 wide in an 800 tall stage
	if n := bright(0, bar-2); n > 0 {
		t.Fatalf("%d bright pixels of comments in the black bar above the picture", n)
	}
	if bright(bar, img.Rect.Dy()-bar) == 0 {
		t.Fatal("no comments on the picture")
	}

	paused := bp.paused
	tt.ClickAt(400, 10)
	tt.Frame()
	if bp.paused != paused {
		t.Fatal("a press on the stage's top edge in 网页全屏 paused instead of moving the window")
	}
	tt.ClickAt(400, 400)
	tt.Frame()
	if bp.paused == paused {
		t.Fatal("a click on the picture did not pause")
	}
	// The bar names what takes the black bars away while there are some.
	tt.Frame()
	if _, ok := tt.Access("去黑边：窗口贴合视频比例"); !ok {
		t.Fatalf("no 去黑边 in the bar of a stage with black bars: %q", tt.Texts())
	}
}

// The watch page names the video once, reads 简介 before the actions under
// the player, and lists bullet comments under the side panel's 弹幕 tab.
func TestBiliWatchPageDescFirstAndDanmakuTab(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{}
	svc.danmakuFn = func(context.Context, int64, time.Duration) ([]bili.Danmaku, error) {
		return []bili.Danmaku{{At: 12 * time.Second, Text: "前排打卡"}}, nil
	}
	a, tt := newBiliPlayingApp(t, svc)
	a.bili.player.video.Desc = "这一期讲评论区"
	tt.Frame()

	titles := 0
	for _, s := range tt.Texts() {
		if s == "评论区测试片" {
			titles++
		}
	}
	if titles != 1 {
		t.Fatalf("title shown %d times, want once: %q", titles, tt.Texts())
	}
	desc, ok := tt.Access("简介")
	later, ok2 := tt.Access("稍后再看")
	if !ok || !ok2 || desc.Bounds.Y >= later.Bounds.Y {
		t.Fatalf("简介 at %+v (%v) should sit above the actions at %+v (%v)", desc.Bounds, ok, later.Bounds, ok2)
	}

	if err := tt.Click("弹幕"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "danmaku tab lists bullets", func() bool { return tt.HasText("前排打卡") })
}

// 网页全屏 keeps the window's own buttons over the player's top edge: the
// title strip starts clear of macOS's traffic lights, and the side panel
// starts below Windows' buttons, its close button in reach.
func TestBiliTheaterClearsWindowButtons(t *testing.T) {
	t.Parallel()
	a, tt := newBiliPlayingApp(t, &stubBiliService{})
	bp := a.bili.player
	bp.paused, bp.drawerOpen, a.theater = true, false, true
	tt.SetSize(1275, 800)

	tt.SetTitleBar(ui.TitleBar{Height: 56, Left: 80, Bottom: 34}) // macOS
	tt.Frame()
	tt.Move(400, 300)
	tt.Frame()
	title, ok := tt.Access("评论区测试片")
	if !ok {
		t.Fatalf("title strip not shown: %q", tt.Texts())
	}
	if title.Bounds.X < 80 {
		t.Fatalf("title at x=%v, under the traffic lights that reach 80", title.Bounds.X)
	}

	bar := ui.TitleBar{Height: 56, Right: 138, Bottom: 56} // Windows
	tt.SetTitleBar(bar)
	bp.drawerOpen = true
	tt.Frame()
	tt.Frame()
	closeBtn, ok := tt.Access("收起侧栏")
	if !ok {
		t.Fatalf("side panel not shown: %q", tt.Texts())
	}
	if closeBtn.Bounds.Y < bar.Bottom && closeBtn.Bounds.X+closeBtn.Bounds.W > 1275-bar.Right {
		t.Fatalf("side panel's close button at %+v, under the window buttons (%+v)", closeBtn.Bounds, bar)
	}
	if err := tt.Click("收起侧栏"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if bp.drawerOpen {
		t.Fatal("close button did not close the side panel")
	}
}

// A comment's picture opens in the app's viewer, not the browser.
func TestBiliCommentPictureOpensInApp(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{}
	svc.commentsFn = func(context.Context, int64, string, int) (bili.CommentPage, error) {
		return bili.CommentPage{Items: []bili.Comment{{
			RPID: 900, MID: 77, Author: "晒图的", Content: "看我拍的",
			Pictures: []bili.CommentPicture{{URL: "https://i0.hdslb.com/bfs/new_dyn/a.jpg", Width: 800, Height: 600}, {URL: "https://i0.hdslb.com/bfs/new_dyn/b.jpg"}},
		}}}, nil
	}
	a, tt := newBiliPlayingApp(t, svc)
	a.bili.player.drawerTab = biliDrawerTabComments
	tt.Frame()
	if err := tt.Click("查看评论图片"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if u := tt.OpenedURLs(); len(u) > 0 {
		t.Fatalf("picture opened in the browser: %q", u)
	}
	if !a.picViewer.open || !tt.HasText("1 / 2") {
		t.Fatalf("viewer not shown (open %v): %q", a.picViewer.open, tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.picViewer.open || a.bili.top() == nil {
		t.Fatalf("Escape should close only the viewer: open %v, top %+v", a.picViewer.open, a.bili.top())
	}
}

// The watch page's player takes the height the window has, as YouTube's:
// a tall window leaves no empty band under 简介 and the actions, and a short
// one still shows them whole.
func TestBiliWatchPlayerFillsHeight(t *testing.T) {
	t.Parallel()
	a, tt := newBiliPlayingApp(t, &stubBiliService{})
	open := a.openBiliStream
	a.openBiliStream = func(ctx context.Context, u string, o media.StreamOptions, f bool) (players, error) {
		p, err := open(ctx, u, o, f)
		p.vp = landscapePlayer{p.vp.(*fakeHGVideoPlayer)}
		return p, err
	}
	bp := a.bili.player
	bp.video.Desc = "这一期讲评论区"
	a.biliLoadStream(bp, bp.currentCID(), 0)
	waitUntil(t, a, tt, "landscape stream", func() bool { _, ok := a.bili.player.pl.vp.(landscapePlayer); return ok })
	for _, sz := range [][2]int{{1730, 1200}, {1275, 720}} {
		tt.SetSize(sz[0], sz[1])
		tt.Frame()
		tt.Frame()
		if _, ok := tt.Access("简介"); !ok {
			t.Fatalf("%v: 简介 not shown", sz)
		}
		acts, ok := tt.Access("稍后再看")
		if !ok {
			t.Fatalf("%v: actions not shown", sz)
		}
		if bottom := acts.Bounds.Y + acts.Bounds.H; bottom > float32(sz[1]) || bottom < float32(sz[1])-80 {
			t.Fatalf("%v: actions end at %v, want within 80 of the window's foot", sz, bottom)
		}
	}
}

// 排行榜 lays its videos in a multi-column compact grid where the window has room,
// and collapses to one column when very narrow (#517).
func TestBiliRankTwoColumns(t *testing.T) {
	t.Parallel()
	const cover = "https://i0.hdslb.com/bfs/archive/rank.jpg"
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 672, 378))); err != nil {
		t.Fatal(err)
	}
	svc := &stubBiliService{rankingFn: func(context.Context, int) ([]bili.Video, error) {
		return []bili.Video{{AID: 1, BVID: "BV1rk0000001", Title: "榜一的视频", Cover: cover}, {AID: 2, BVID: "BV1rk0000002", Title: "榜二的视频"}}, nil
	}}
	svc.fetchImageFn = func(string) ([]byte, error) { return buf.Bytes(), nil }
	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	a.biliSelectRoot(biliRootRank)
	tt.Frame()
	waitUntil(t, a, tt, "rank loaded", func() bool { return a.bili.rankList(0).loaded })
	for _, c := range []struct {
		w       int
		sideway bool
	}{{1620, true}, {500, false}} {
		tt.SetSize(c.w, 800)
		tt.Frame()
		tt.Frame()
		waitUntil(t, a, tt, "rank cover decoded", func() bool {
			for key, p := range a.bili.img.m {
				if strings.HasPrefix(key, cover) && p.bmp != nil {
					if w, _ := p.bmp.Size(); w != coverEdge || key != bili.ResizeImageURL(cover, 672, 378) {
						t.Fatalf("rank cover %s decoded at %d px", key, w)
					}
					return true
				}
			}
			return false
		})
		one, ok1 := tt.Access("榜一的视频")
		two, ok2 := tt.Access("榜二的视频")
		if !ok1 || !ok2 {
			t.Fatalf("%d: rank cards missing: %q", c.w, tt.Texts())
		}
		if got := one.Bounds.Y == two.Bounds.Y; got != c.sideway {
			t.Fatalf("%d px: #1 at %+v, #2 at %+v, want side by side %v", c.w, one.Bounds, two.Bounds, c.sideway)
		}
	}
}

// A long comment offers 展开 only when its lines laid out run past the fold:
// one a character count takes for long that fits shows whole with none, and
// one that runs past opens to its full height on 展开, then offers 收起.
func TestBiliCommentFoldsOnlyWhenCut(t *testing.T) {
	t.Parallel()
	fits := "求求大家多多三连！本期抽1人送一台iPhone Duo！并且冬季到了，大家可以来看看影视飓风排骨羽绒服和立领棉服，轻薄又保暖！\nhttps://b23.tv/mall-u2BR-2s2cD\nhttps://b23.tv/mall-u2BR-2rhnS"
	runsPast := "第一行\n第二行\n第三行\n第四行\n第五行\n第六行\n第七行藏在折叠后面"
	if !biliCommentLong(fits) || !biliCommentLong(runsPast) {
		t.Fatal("both should be worth measuring")
	}
	for _, c := range []struct {
		text string
		cut  bool
	}{{fits, false}, {runsPast, true}} {
		svc := &stubBiliService{}
		svc.commentsFn = func(context.Context, int64, string, int) (bili.CommentPage, error) {
			return bili.CommentPage{Items: []bili.Comment{{RPID: 5, MID: 9, Author: "徐大虾咯", Content: c.text}}}, nil
		}
		a, tt := newBiliPlayingApp(t, svc)
		a.bili.player.drawerTab = biliDrawerTabComments
		tt.SetSize(1275, 836)
		tt.Frame()
		tt.Frame()
		if got := tt.HasText("展开"); got != c.cut {
			t.Fatalf("%q: 展开 shown %v, want %v", c.text, got, c.cut)
		}
		if !c.cut {
			continue
		}
		before, _ := tt.Access(c.text)
		if err := tt.Click("展开"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		after, _ := tt.Access(c.text)
		if after.Bounds.H <= before.Bounds.H || !tt.HasText("收起") {
			t.Fatalf("展开 did not open it: %v -> %v, 收起 %v", before.Bounds.H, after.Bounds.H, tt.HasText("收起"))
		}
	}
}

// 观看历史 lays its videos two across, as 排行榜, and a click resumes one
// where the user left it.
func TestBiliHistoryTwoColumnsResumes(t *testing.T) {
	t.Parallel()
	items := []bili.HistoryItem{
		{Video: bili.Video{AID: 1, BVID: "BV1hs0000001", CID: 11, Title: "看到一半的视频", Duration: 10 * time.Minute}, Progress: 4 * time.Minute, Business: "archive"},
		{Video: bili.Video{AID: 2, BVID: "BV1hs0000002", CID: 12, Title: "看完了的视频", Duration: 5 * time.Minute}, Progress: -1, Business: "archive"},
	}
	svc := &stubBiliService{loggedIn: true, account: bili.Account{MID: 1, Name: "我"},
		historyFn: func(context.Context, bili.HistoryCursor) (bili.HistoryPage, error) {
			return bili.HistoryPage{Items: items}, nil
		}}
	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	tt.SetSize(1620, 900)
	a.biliSelectRoot(biliRootMine)
	tt.Frame()
	waitUntil(t, a, tt, "history loaded", func() bool { return a.bili.mine != nil && a.bili.mine.history.loaded })
	tt.Frame()
	half, ok1 := tt.Access("看到一半的视频")
	done, ok2 := tt.Access("看完了的视频")
	if !ok1 || !ok2 || half.Bounds.Y != done.Bounds.Y {
		t.Fatalf("not side by side: %+v (%v), %+v (%v)", half.Bounds, ok1, done.Bounds, ok2)
	}
	if !tt.HasText("看到 04:00") || !tt.HasText("已看完") {
		t.Fatalf("progress not shown: %q", tt.Texts())
	}
	if err := tt.Click("看到一半的视频"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if bp := a.bili.player; bp == nil || bp.video.BVID != "BV1hs0000001" || bp.resume != 4*time.Minute {
		t.Fatalf("did not resume at 4:00: %+v", bp)
	}
}

// A web address in a comment opens where it points: a b23.tv short link
// read through to a Bilibili video plays it in the app, a link to a video or
// an uploader opens it in the app, and a link elsewhere goes to the browser.
func TestBiliCommentLinksOpenInApp(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{}
	svc.commentsFn = func(context.Context, int64, string, int) (bili.CommentPage, error) {
		return bili.CommentPage{Items: []bili.Comment{
			{RPID: 1, MID: 9, Author: "甲", Content: "看这个https://b23.tv/AbCd12即可"},
			{RPID: 2, MID: 9, Author: "乙", Content: "主页 https://space.bilibili.com/777 关注一下"},
			{RPID: 3, MID: 9, Author: "丙", Content: "活动页 https://example.com/promo?id=1。"},
		}}, nil
	}
	svc.resolveFn = func(_ context.Context, u string) (string, error) {
		if u != "https://b23.tv/AbCd12" {
			t.Errorf("resolved %q", u)
		}
		return "https://www.bilibili.com/video/BV1Lk0000009?share_source=copy", nil
	}
	svc.detailFn = func(_ context.Context, bvid string) (bili.VideoDetail, error) {
		v := bili.Video{AID: 300, BVID: bvid, CID: 3001, Title: "视频 " + bvid, Duration: time.Minute}
		return bili.VideoDetail{Video: v, Pages: []bili.Page{{CID: 3001, Index: 1, Duration: time.Minute}}}, nil
	}
	a, tt := newBiliPlayingApp(t, svc)
	var opened []string
	a.openExternalURL = func(u string) error { opened = append(opened, u); return nil }
	a.bili.player.drawerTab = biliDrawerTabComments
	tt.Frame()

	if err := tt.Click("https://example.com/promo?id=1"); err != nil {
		t.Fatalf("external link not clickable (trailing 。 kept out): %v %q", err, tt.Texts())
	}
	if len(opened) != 1 || opened[0] != "https://example.com/promo?id=1" {
		t.Fatalf("browser got %q", opened)
	}

	if err := tt.Click("https://space.bilibili.com/777"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if top := a.bili.top(); top == nil || top.kind != biliPageSpace || top.space.mid != 777 {
		t.Fatalf("space link opened %+v", top)
	}
	a.biliPop()
	tt.Frame()

	if err := tt.Click("https://b23.tv/AbCd12"); err != nil {
		t.Fatalf("short link not clickable apart from the text after it: %v %q", err, tt.Texts())
	}
	waitUntil(t, a, tt, "short link plays its video", func() bool {
		bp := a.bili.player
		return bp != nil && bp.video.BVID == "BV1Lk0000009"
	})
	if len(opened) != 1 {
		t.Fatalf("a Bilibili link went to the browser: %q", opened)
	}
}

// A link in the video's 简介 opens where it points, and only that: the 简介
// does not unfold for the click.
func TestBiliDescLinkOpensOnly(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{}
	a, tt := newBiliPlayingApp(t, svc)
	var opened []string
	a.openExternalURL = func(u string) error { opened = append(opened, u); return nil }
	a.bili.player.video.Desc = "本期用到的工具 https://example.com/tool 欢迎三连"
	tt.Frame()
	if err := tt.Click("https://example.com/tool"); err != nil {
		t.Fatalf("简介 link not clickable: %v", err)
	}
	tt.Frame()
	if len(opened) != 1 || opened[0] != "https://example.com/tool" {
		t.Fatalf("browser got %q", opened)
	}
	if a.bili.player.descOpen {
		t.Fatal("clicking the link also unfolded the 简介")
	}
}

// A long 简介 opened scrolls under the stage rather than growing past the
// window: the page below the video stays its height, the stage keeps its
// room, and 收起 at its end folds it.
func TestBiliLongDescScrollsUnderStage(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{}
	a, tt := newBiliPlayingApp(t, svc)
	var b strings.Builder
	for i := range 60 {
		fmt.Fprintf(&b, "第 %d 行歌词\n", i+1)
	}
	a.bili.player.video.Desc = b.String() + "简介最后一行"
	tt.Frame()
	if err := tt.Click("展开"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	bp := a.bili.player
	if !bp.descOpen {
		t.Fatal("展开 did not unfold the 简介")
	}
	if bp.footScroll.MaxY <= 0 {
		t.Fatal("the unfolded 简介 grew the page instead of scrolling under the stage")
	}
	if r, ok := tt.Find("简介"); !ok || r.Y < 360 || r.Y > 760 {
		t.Fatalf("the 简介 at %+v: the stage above it was crushed, or it left the window", r)
	}
	bp.footScroll.Y = bp.footScroll.MaxY
	tt.Frame()
	if err := tt.Click("收起"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if bp.descOpen {
		t.Fatal("收起 did not fold the 简介")
	}
}

// A word Bilibili links to its search opens the search over the video, which
// stays to come back to; a bare BV ID in a comment plays that video.
func TestBiliCommentSearchWordAndBVID(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{}
	svc.commentsFn = func(context.Context, int64, string, int) (bili.CommentPage, error) {
		return bili.CommentPage{Items: []bili.Comment{
			{RPID: 1, MID: 9, Author: "甲", Content: "原神真好玩", Segments: []bili.CommentSegment{{Kind: bili.SegmentSearch, Text: "原神"}, {Text: "真好玩"}}},
			{RPID: 2, MID: 9, Author: "乙", Content: "上一期是BV1Lk0000009别错过"},
		}}, nil
	}
	svc.detailFn = func(_ context.Context, bvid string) (bili.VideoDetail, error) {
		v := bili.Video{AID: 300, BVID: bvid, CID: 3001, Title: "视频 " + bvid, Duration: time.Minute}
		return bili.VideoDetail{Video: v, Pages: []bili.Page{{CID: 3001, Index: 1, Duration: time.Minute}}}, nil
	}
	a, tt := newBiliPlayingApp(t, svc)
	a.bili.player.drawerTab = biliDrawerTabComments
	tt.Frame()

	if err := tt.Click("原神"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	b := a.bili
	if top := b.top(); top == nil || top.kind != biliPageSearch || top.query != "原神" {
		t.Fatalf("search word opened %+v", top)
	}
	if len(b.stack) < 2 || b.stack[len(b.stack)-2].kind != biliPagePlayer {
		t.Fatal("the video was closed for the search")
	}
	a.biliPop()
	tt.Frame()

	if err := tt.Click("BV1Lk0000009"); err != nil {
		t.Fatalf("bare BV ID not a link: %v", err)
	}
	waitUntil(t, a, tt, "BV link plays it", func() bool { bp := a.bili.player; return bp != nil && bp.video.BVID == "BV1Lk0000009" })
}

// A video's tags show under it; clicking one searches for it over the
// video, which stays to come back to.
func TestBiliVideoTagSearches(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{}
	a, tt := newBiliPlayingApp(t, svc)
	svc.detailFn = func(_ context.Context, bvid string) (bili.VideoDetail, error) {
		v := bili.Video{AID: 300, BVID: bvid, CID: 3001, Title: "评论区测试片", Duration: time.Minute}
		return bili.VideoDetail{Video: v, Pages: []bili.Page{{CID: 3001, Index: 1, Duration: time.Minute}}, Tags: []string{"原神", "游戏攻略"}}, nil
	}
	a.biliLoadDetail(a.bili.player)
	waitUntil(t, a, tt, "tags shown", func() bool { return tt.HasText("游戏攻略") })

	if err := tt.Click("标签 游戏攻略"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	b := a.bili
	if top := b.top(); top == nil || top.kind != biliPageSearch || top.query != "游戏攻略" {
		t.Fatalf("tag opened %+v", top)
	}
	if len(b.stack) < 2 || b.stack[len(b.stack)-2].kind != biliPagePlayer {
		t.Fatal("the video was closed for the tag search")
	}
}

func TestBiliDrawerShowsUploaderFansForGuest(t *testing.T) {
	t.Parallel()
	up := bili.Author{MID: 9, Name: "讲师甲"}
	svc := &stubBiliService{
		recommendFn: func(context.Context, int) ([]bili.Video, error) {
			return []bili.Video{{AID: 100, BVID: "BV1fans00001", CID: 1001, Title: "粉丝数视频", Duration: time.Minute, Owner: up}}, nil
		},
		detailFn: func(_ context.Context, bvid string) (bili.VideoDetail, error) {
			return bili.VideoDetail{Video: bili.Video{AID: 100, BVID: bvid, CID: 1001, Title: "粉丝数视频", Duration: time.Minute, Owner: up}}, nil
		},
		spaceProfileFn: func(_ context.Context, mid int64) (bili.SpaceProfile, error) {
			return bili.SpaceProfile{MID: mid, Name: up.Name, Fans: 19000000}, nil
		},
	}
	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	tt.Frame()
	waitUntil(t, a, tt, "home loaded", func() bool { return a.bili.homeList(0).loaded })
	if a.bili.signedIn {
		t.Fatal("test expects a guest")
	}
	if err := tt.Click("粉丝数视频"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "uploader fans shown", func() bool { return tt.HasText("粉丝 1900.0万") })
}

// #215: the 简介 under a B 站 video copies, and 展开 opens the rest.
func TestBiliDescCopies(t *testing.T) {
	t.Parallel()
	a, tt := newBiliPlayingApp(t, &stubBiliService{})
	var b strings.Builder
	for i := range 8 {
		fmt.Fprintf(&b, "第 %d 行简介\n", i+1)
	}
	desc := b.String() + "最后一行"
	a.bili.player.video.Desc = desc
	tt.Frame()
	tt.Frame()
	if err := tt.Click("展开"); err != nil {
		t.Fatalf("展开: %v; texts %q", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.RightClick(desc); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("Select All"); err != nil {
		t.Fatalf("Select All: %v; menu %q", err, tt.Menu())
	}
	tt.Key(ui.Cmd, ui.KeyC)
	if got := tt.Clipboard(); got != desc {
		t.Fatalf("Select All, ⌘C on the 简介: copied %q", got)
	}
}

type lockedLog struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// A stream address that fails goes into app.log with its host and how long
// it held the player, so 复制诊断信息 names the CDN host behind a video that
// would not start (#271); the next candidate still plays.
func TestBiliLogsStreamAddressThatFailed(t *testing.T) {
	var logged lockedLog
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	svc := &stubBiliService{
		playURLFn: func(_ context.Context, bvid string, cid int64, _ int) (bili.Playback, error) {
			return bili.Playback{
				BVID: bvid, CID: cid, Quality: 80, Duration: 3 * time.Minute,
				DASH: &bili.DASHStream{Video: bili.DASHMedia{ID: 80, URLs: []string{"https://dead.mcdn.example:4483/v80.m4s"}, InitRange: "0-9", IndexRange: "10-19", Codecs: "avc1.640032"}},
				FallbackDASH: []*bili.DASHStream{
					{Video: bili.DASHMedia{ID: 64, URLs: []string{"https://upos-sz-mirrorcos.bilivideo.com/v64.m4s"}, InitRange: "0-9", IndexRange: "10-19", Codecs: "avc1.64001F"}},
				},
			}, nil
		},
	}
	a, tt, _ := newBiliTestApp(t, svc)
	open := a.openBiliStream
	a.openBiliStream = func(ctx context.Context, u string, o media.StreamOptions, native bool) (players, error) {
		if strings.Contains(u, "dead.mcdn.example") {
			return players{}, fmt.Errorf("media: load DASH video index: %w", context.DeadlineExceeded)
		}
		return open(ctx, u, o, native)
	}
	a.switchMode(modeBili)
	a.biliOpenVideo(bili.Video{AID: 1, BVID: "BV1dead00001", CID: 11, Title: "起不来的视频"})
	waitUntil(t, a, tt, "the second candidate plays", func() bool { return a.bili.player.pl.vp != nil })
	if q := a.bili.player.pb.Quality; q != 64 {
		t.Fatalf("playing quality %d, want the fallback's 64", q)
	}
	got := logged.String()
	if !strings.Contains(got, "bilibili: open BV1dead00001 at dead.mcdn.example:4483 failed after ") || !strings.Contains(got, "load DASH video index") {
		t.Fatalf("app.log does not name the failed host:\n%s", got)
	}
	if strings.Contains(got, "upos-sz-mirrorcos") {
		t.Fatalf("app.log names the address that played:\n%s", got)
	}
}

// A failed hot search waits for a root re-click instead of restarting every
// frame.
func TestBiliHotSearchFailureWaitsForRetry(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	calls := 0
	svc := &stubBiliService{
		hotSearchFn: func(context.Context) ([]bili.HotWord, error) {
			mu.Lock()
			calls++
			mu.Unlock()
			return nil, errors.New("network down")
		},
	}
	hotCalls := func() int {
		mu.Lock()
		defer mu.Unlock()
		return calls
	}
	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	pump := func() {
		for range 20 {
			select {
			case fn := <-a.posted:
				fn()
			case <-time.After(10 * time.Millisecond):
			}
			tt.Frame()
		}
	}

	pump()
	if got := hotCalls(); got != 1 {
		t.Fatalf("hot search calls after a failure = %d, want 1", got)
	}
	a.biliSelectRoot(a.bili.root)
	pump()
	if got := hotCalls(); got != 2 {
		t.Fatalf("hot search calls after a root re-click = %d, want 2", got)
	}
}

// A Bilibili UGC season (BV 合集) with single-P episodes must auto-advance when
// a video finishes, respond to prev/next episode stepping (W/S/↑/↓ and control
// bar buttons), cross multi-P boundaries cleanly, and align non-P1 / same-BVID
// episode CIDs without looping (#283).
func TestBiliUGCSeasonAutoNextAndStep(t *testing.T) {
	t.Parallel()

	seasonEps := []bili.SeasonEpisode{
		{AID: 1001, BVID: "BV1pS4y1H7e9", CID: 754041705, Title: "合集第一集", Duration: 2 * time.Minute},
		{AID: 1002, BVID: "BV1mo4y1y7x4", CID: 352123834, Title: "合集第二集", Duration: 3 * time.Minute},
	}
	season := &bili.Season{ID: 2353995, Title: "BV测试合集", Episodes: seasonEps}
	details := map[string]bili.VideoDetail{
		"BV1pS4y1H7e9": {
			Video:  bili.Video{AID: 1001, BVID: "BV1pS4y1H7e9", CID: 754041705, Title: "合集第一集", Duration: 2 * time.Minute},
			Pages:  []bili.Page{{CID: 754041705, Index: 1, Part: "P1", Duration: 2 * time.Minute}},
			Season: season,
		},
		"BV1mo4y1y7x4": {
			Video:  bili.Video{AID: 1002, BVID: "BV1mo4y1y7x4", CID: 352123834, Title: "合集第二集", Duration: 3 * time.Minute},
			Pages:  []bili.Page{{CID: 352123834, Index: 1, Part: "P1", Duration: 3 * time.Minute}},
			Season: season,
		},
	}

	newSeasonApp := func(t *testing.T, dm map[string]bili.VideoDetail) (*app, *ui.Tester) {
		t.Helper()
		svc := &stubBiliService{
			detailFn: func(_ context.Context, bvid string) (bili.VideoDetail, error) {
				if d, ok := dm[bvid]; ok {
					return d, nil
				}
				return bili.VideoDetail{Video: bili.Video{BVID: bvid}}, nil
			},
		}
		a, tt, _ := newBiliTestApp(t, svc)
		a.switchMode(modeBili)
		return a, tt
	}

	t.Run("auto-next on end and stop at last episode", func(t *testing.T) {
		a, tt := newSeasonApp(t, details)
		a.autoNext = true
		a.biliAutoNext = true // B 站 has its own 连播 (#949)
		a.biliOpenVideo(details["BV1pS4y1H7e9"].Video)
		waitUntil(t, a, tt, "ep1 detail loaded", func() bool {
			return a.bili.player != nil && a.bili.player.detailLoaded && a.bili.player.video.BVID == "BV1pS4y1H7e9" && a.bili.player.pl.vp != nil && !a.bili.player.loading
		})

		bp1 := a.bili.player
		dur := 2 * time.Minute
		bp1.pl = players{vp: &fakeHGVideoPlayer{playing: true, pos: dur - 100*time.Millisecond, dur: dur}}
		a.biliTick(bp1, dur-100*time.Millisecond, dur)
		waitUntil(t, a, tt, "auto-advanced to ep2", func() bool {
			return a.bili.player != nil && a.bili.player.video.BVID == "BV1mo4y1y7x4" && a.bili.player.detailLoaded && a.bili.player.pl.vp != nil && !a.bili.player.loading
		})
		if got := a.bili.player.currentCID(); got != 352123834 {
			t.Fatalf("after auto-next CID = %d, want 352123834", got)
		}

		// Last episode in the season stops/pauses instead of looping.
		bp2 := a.bili.player
		dur2 := 3 * time.Minute
		bp2.pl = players{vp: &fakeHGVideoPlayer{playing: true, pos: dur2 - 100*time.Millisecond, dur: dur2}}
		a.biliTick(bp2, dur2-100*time.Millisecond, dur2)
		for len(a.posted) > 0 {
			(<-a.posted)()
		}
		if a.bili.player != bp2 || !bp2.paused || bp2.video.BVID != "BV1mo4y1y7x4" {
			t.Fatalf("last season episode should pause on BV1mo4y1y7x4, got bvid=%s paused=%v", a.bili.player.video.BVID, a.bili.player.paused)
		}
	})

	t.Run("step shortcuts and control bar nav buttons", func(t *testing.T) {
		a, tt := newSeasonApp(t, details)
		a.biliOpenVideo(details["BV1pS4y1H7e9"].Video)
		waitUntil(t, a, tt, "ep1 detail loaded", func() bool {
			return a.bili.player != nil && a.bili.player.detailLoaded
		})
		a.bili.player.paused = true
		tt.Frame()

		// Control bar exposes 上一集 / 下一集 for single-P UGC season videos.
		if _, ok := tt.Access("上一集"); !ok {
			t.Fatal("control bar missing 上一集 button for UGC season")
		}
		if _, ok := tt.Access("下一集"); !ok {
			t.Fatal("control bar missing 下一集 button for UGC season")
		}

		// First episode: stepping backward is a safe no-op.
		a.biliStepPart(-1)
		if a.bili.player.video.BVID != "BV1pS4y1H7e9" {
			t.Fatalf("step -1 at first episode switched to %s", a.bili.player.video.BVID)
		}

		// Clicking 下一集 advances to episode 2.
		if err := tt.Click("下一集"); err != nil {
			t.Fatalf("click 下一集: %v", err)
		}
		waitUntil(t, a, tt, "ep2 detail loaded", func() bool {
			return a.bili.player != nil && a.bili.player.video.BVID == "BV1mo4y1y7x4" && a.bili.player.detailLoaded
		})

		// Last episode: stepping forward is a safe no-op.
		a.biliStepPart(1)
		if a.bili.player.video.BVID != "BV1mo4y1y7x4" {
			t.Fatalf("step +1 at last episode switched to %s", a.bili.player.video.BVID)
		}

		// Stepping backward via ↑ shortcut returns to episode 1 (verifies W/S/↑/↓ wiring).
		tt.Key(0, ui.KeyUp)
		waitUntil(t, a, tt, "returned to ep1 via KeyUp", func() bool {
			return a.bili.player != nil && a.bili.player.video.BVID == "BV1pS4y1H7e9" && a.bili.player.detailLoaded
		})

		// Stepping forward via ↓ shortcut advances to episode 2.
		tt.Key(0, ui.KeyDown)
		waitUntil(t, a, tt, "advanced to ep2 via KeyDown", func() bool {
			return a.bili.player != nil && a.bili.player.video.BVID == "BV1mo4y1y7x4" && a.bili.player.detailLoaded
		})

		// Stepping backward via biliStepPart returns to episode 1.
		a.biliStepPart(-1)
		waitUntil(t, a, tt, "returned to ep1", func() bool {
			return a.bili.player != nil && a.bili.player.video.BVID == "BV1pS4y1H7e9" && a.bili.player.detailLoaded
		})

		// Single-episode season must not show prev/next nav buttons.
		a.bili.player.detail.Season = &bili.Season{ID: 1, Title: "单集", Episodes: seasonEps[:1]}
		a.bili.player.paused = true
		tt.Frame()
		if _, ok := tt.Access("下一集"); ok {
			t.Fatal("single-episode season unexpectedly rendered 下一集 button")
		}
	})

	t.Run("multi-P pages inside UGC season and non-P1 episode CID", func(t *testing.T) {
		multiSeason := &bili.Season{
			ID:    99,
			Title: "多分P合集",
			Episodes: []bili.SeasonEpisode{
				{AID: 2001, BVID: "BV1multi0001", CID: 101, Title: "第一BV"},
				{AID: 2002, BVID: "BV1multi0002", CID: 202, Title: "第二BV(指向P2)"},
			},
		}
		multiDetails := map[string]bili.VideoDetail{
			"BV1multi0001": {
				Video: bili.Video{AID: 2001, BVID: "BV1multi0001", CID: 101, Title: "第一BV", Duration: time.Minute},
				Pages: []bili.Page{
					{CID: 101, Index: 1, Part: "P1", Duration: time.Minute},
					{CID: 102, Index: 2, Part: "P2", Duration: time.Minute},
				},
				Season: multiSeason,
			},
			"BV1multi0002": {
				Video: bili.Video{AID: 2002, BVID: "BV1multi0002", CID: 201, Title: "第二BV", Duration: time.Minute},
				Pages: []bili.Page{
					{CID: 201, Index: 1, Part: "P1", Duration: time.Minute},
					{CID: 202, Index: 2, Part: "P2", Duration: time.Minute},
				},
				Season: multiSeason,
			},
		}
		a, tt := newSeasonApp(t, multiDetails)
		a.biliOpenVideo(multiDetails["BV1multi0001"].Video)
		waitUntil(t, a, tt, "multi BV1 loaded", func() bool {
			return a.bili.player != nil && a.bili.player.detailLoaded
		})

		// Steps pages first (P1 -> P2 within BV1).
		a.biliStepPart(1)
		if a.bili.player.video.BVID != "BV1multi0001" || a.bili.player.partIdx != 1 {
			t.Fatalf("after P1 step +1: bvid=%s partIdx=%d, want BV1multi0001/1", a.bili.player.video.BVID, a.bili.player.partIdx)
		}

		// Crossing past last page of BV1 advances to BV2 and aligns partIdx to ep.CID (202 -> P2).
		a.biliStepPart(1)
		waitUntil(t, a, tt, "multi BV2 loaded", func() bool {
			return a.bili.player != nil && a.bili.player.video.BVID == "BV1multi0002" && a.bili.player.detailLoaded
		})
		if a.bili.player.partIdx != 1 || a.bili.player.currentCID() != 202 {
			t.Fatalf("BV2 non-P1 episode CID alignment: partIdx=%d cid=%d, want 1/202", a.bili.player.partIdx, a.bili.player.currentCID())
		}

		// Stepping backward from BV2 P2 goes to BV2 P1 first, then crosses back to BV1.
		a.biliStepPart(-1)
		if a.bili.player.video.BVID != "BV1multi0002" || a.bili.player.partIdx != 0 {
			t.Fatalf("after BV2 P2 step -1: bvid=%s partIdx=%d, want BV1multi0002/0", a.bili.player.video.BVID, a.bili.player.partIdx)
		}
		a.biliStepPart(-1)
		waitUntil(t, a, tt, "back to BV1", func() bool {
			return a.bili.player != nil && a.bili.player.video.BVID == "BV1multi0001" && a.bili.player.detailLoaded
		})

		// Auto-next from the last page (P2) of BV1 crosses into BV2.
		a.autoNext = true
		a.biliAutoNext = true // B 站 has its own 连播 (#949)
		a.biliPlayPart(1)
		waitUntil(t, a, tt, "BV1 P2 stream opened", func() bool {
			return a.bili.player.partIdx == 1 && a.bili.player.pl.vp != nil && !a.bili.player.loading
		})
		bpMulti := a.bili.player
		bpMulti.pl = players{vp: &fakeHGVideoPlayer{playing: true, pos: time.Minute - 100*time.Millisecond, dur: time.Minute}}
		a.biliTick(bpMulti, time.Minute-100*time.Millisecond, time.Minute)
		waitUntil(t, a, tt, "auto-next from BV1 P2 to BV2", func() bool {
			return a.bili.player != nil && a.bili.player.video.BVID == "BV1multi0002" && a.bili.player.detailLoaded
		})
		if a.bili.player.partIdx != 1 || a.bili.player.currentCID() != 202 {
			t.Fatalf("auto-next BV2 CID alignment: partIdx=%d cid=%d, want 1/202", a.bili.player.partIdx, a.bili.player.currentCID())
		}
	})

	t.Run("same-BVID multi-CID season switches part without looping", func(t *testing.T) {
		sameSeason := &bili.Season{
			ID:    100,
			Title: "同BV合集",
			Episodes: []bili.SeasonEpisode{
				{AID: 3001, BVID: "BV1same00001", CID: 301, Title: "同BV-1"},
				{AID: 3001, BVID: "BV1same00001", CID: 302, Title: "同BV-2"},
			},
		}
		sameDetails := map[string]bili.VideoDetail{
			"BV1same00001": {
				Video: bili.Video{AID: 3001, BVID: "BV1same00001", CID: 301, Title: "同BV", Duration: time.Minute},
				Pages: []bili.Page{
					{CID: 301, Index: 1, Part: "P1", Duration: time.Minute},
					{CID: 302, Index: 2, Part: "P2", Duration: time.Minute},
				},
				Season: sameSeason,
			},
		}
		a, tt := newSeasonApp(t, sameDetails)
		a.biliOpenVideo(sameDetails["BV1same00001"].Video)
		waitUntil(t, a, tt, "same-BV episodes visible after empty comments", func() bool {
			return tt.HasText("同BV-1")
		})
		bp := a.bili.player

		a.biliStepPart(1)
		if a.bili.player != bp || bp.partIdx != 1 || bp.currentCID() != 302 {
			t.Fatalf("same-BVID step +1: samePlayer=%v partIdx=%d cid=%d, want true/1/302", a.bili.player == bp, bp.partIdx, bp.currentCID())
		}
		// Sidebar highlights only the active season CID (not both) and clicking
		// another same-BVID season row switches part in-place without reloading.
		tt.Frame()
		playingCount := 0
		for _, txt := range tt.Texts() {
			if txt == "正在播放" {
				playingCount++
			}
		}
		// One for P2 in 视频选集 + one for 同BV-2 in 合集 = 2 (never 3).
		if playingCount != 2 {
			t.Fatalf("same-BVID multi-CID active markers = %d, want 2 (1 page + 1 season row); texts=%q", playingCount, tt.Texts())
		}
		if err := tt.Click("同BV-1"); err != nil {
			t.Fatalf("click sidebar 同BV-1: %v", err)
		}
		if a.bili.player != bp || bp.partIdx != 0 || bp.currentCID() != 301 {
			t.Fatalf("clicking same-BVID sidebar row: samePlayer=%v partIdx=%d cid=%d, want true/0/301", a.bili.player == bp, bp.partIdx, bp.currentCID())
		}
		a.biliStepPart(1)
		// At the last entry, stepping forward must not loop back to P1 or reopen.
		a.biliStepPart(1)
		if a.bili.player != bp || bp.partIdx != 1 || bp.currentCID() != 302 {
			t.Fatalf("same-BVID step +1 at end looped: samePlayer=%v partIdx=%d cid=%d", a.bili.player == bp, bp.partIdx, bp.currentCID())
		}
	})
}

// Entering OS window full screen (without player theater) in MyBili must stay
// full screen when opening videos/PGC/live or navigating away, while player
// theater stays intact across video switches and still exits when leaving the
// player (#281).
func TestBiliFullScreenPreservedAcrossNavigation(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{}

	t.Run("os fullscreen stays on open and navigation", func(t *testing.T) {
		a, tt, _ := newBiliTestApp(t, svc)
		a.switchMode(modeBili)
		a.winFS = true
		a.theater = false

		// Opening a UGC video in OS fullscreen keeps window fullscreen and stays
		// in the normal two-column shell (dock visible, not theater row).
		a.biliOpenVideo(bili.Video{AID: 1, BVID: "BV1fs000001", Title: "全屏测试视频"})
		if !a.fullScreen() || a.theater {
			t.Fatalf("after biliOpenVideo: fullScreen=%v theater=%v, want true/false", a.fullScreen(), a.theater)
		}
		tt.Frame()
		if _, ok := tt.Access("bili-theater-row"); ok {
			t.Fatal("OS fullscreen without theater unexpectedly rendered bili-theater-row")
		}
		if _, ok := tt.Find("首页"); !ok {
			t.Fatal("OS fullscreen without theater should keep normal MyBili dock visible")
		}

		// Opening a PGC season keeps OS fullscreen.
		a.biliOpenPGC(100, 200, "全屏测试番剧", "")
		if !a.fullScreen() || a.theater {
			t.Fatalf("after biliOpenPGC: fullScreen=%v theater=%v, want true/false", a.fullScreen(), a.theater)
		}

		// Opening a live room keeps OS fullscreen.
		a.biliOpenLive(bili.LiveRoom{RoomID: 777, Title: "全屏测试直播"})
		if !a.fullScreen() || a.theater {
			t.Fatalf("after biliOpenLive: fullScreen=%v theater=%v, want true/false", a.fullScreen(), a.theater)
		}

		// Leaving the live room via pop keeps OS fullscreen.
		a.biliPop()
		if !a.fullScreen() || a.theater {
			t.Fatalf("after biliPop from live: fullScreen=%v theater=%v, want true/false", a.fullScreen(), a.theater)
		}

		// Opening UP space hides the player (keeping it for resume) without leaving OS fullscreen.
		a.biliOpenVideo(bili.Video{AID: 2, BVID: "BV1fs000002", Title: "视频二"})
		a.biliOpenSpace(42, "测试UP", "")
		if !a.fullScreen() || a.theater {
			t.Fatalf("after biliOpenSpace: fullScreen=%v theater=%v, want true/false", a.fullScreen(), a.theater)
		}
		if a.bili.player == nil {
			t.Fatal("biliOpenSpace dropped hidden player; expected keep-for-resume")
		}

		// Search word hides player without leaving OS fullscreen.
		a.biliSearchWord("Go")
		if !a.fullScreen() || a.theater {
			t.Fatalf("after biliSearchWord: fullScreen=%v theater=%v, want true/false", a.fullScreen(), a.theater)
		}

		// Popping back and leaving via root/mine/submitSearch keeps OS fullscreen.
		a.biliOpenVideo(bili.Video{AID: 3, BVID: "BV1fs000003", Title: "视频三"})
		a.biliPop()
		if !a.fullScreen() || a.theater {
			t.Fatalf("after biliPop from video: fullScreen=%v theater=%v, want true/false", a.fullScreen(), a.theater)
		}

		a.biliOpenVideo(bili.Video{AID: 4, BVID: "BV1fs000004", Title: "视频四"})
		a.biliSelectRoot(biliRootPopular)
		if !a.fullScreen() || a.theater {
			t.Fatalf("after biliSelectRoot: fullScreen=%v theater=%v, want true/false", a.fullScreen(), a.theater)
		}

		a.biliOpenVideo(bili.Video{AID: 5, BVID: "BV1fs000005", Title: "视频五"})
		a.biliOpenMineTab(biliMineTabHistory)
		if !a.fullScreen() || a.theater {
			t.Fatalf("after biliOpenMineTab: fullScreen=%v theater=%v, want true/false", a.fullScreen(), a.theater)
		}

		a.biliOpenVideo(bili.Video{AID: 6, BVID: "BV1fs000006", Title: "视频六"})
		a.biliSearch("测试")
		if !a.fullScreen() || a.theater {
			t.Fatalf("after biliSearch: fullScreen=%v theater=%v, want true/false", a.fullScreen(), a.theater)
		}
	})

	t.Run("player theater stays across switches and exits on leave", func(t *testing.T) {
		a, _, _ := newBiliTestApp(t, svc)
		a.switchMode(modeBili)

		// Opening a related video while in player fullscreen/theater keeps theater
		// and releases the previous player (bumping its generations).
		a.biliOpenVideo(bili.Video{AID: 10, BVID: "BV1th000001", Title: "原视频"})
		oldBP := a.bili.player
		oldDetailGen := oldBP.detailGen
		a.setFullScreen(true)

		a.biliOpenVideo(bili.Video{AID: 11, BVID: "BV1th000002", Title: "相关视频"})
		if !a.theater || !a.fullScreen() {
			t.Fatalf("after switching video in theater: theater=%v fullScreen=%v, want true/true", a.theater, a.fullScreen())
		}
		if a.bili.player == nil || a.bili.player == oldBP {
			t.Fatal("switching video did not replace previous player")
		}
		if oldBP.detailGen <= oldDetailGen {
			t.Fatalf("previous player detailGen=%d, want > %d", oldBP.detailGen, oldDetailGen)
		}

		// Switching from video to live and back to PGC in theater keeps theater and clears old state.
		a.biliOpenLive(bili.LiveRoom{RoomID: 888, Title: "剧场直播"})
		if !a.theater || !a.fullScreen() {
			t.Fatalf("after biliOpenLive in theater: theater=%v fullScreen=%v, want true/true", a.theater, a.fullScreen())
		}
		if a.bili.player != nil {
			t.Fatal("biliOpenLive did not clear previous video player")
		}
		a.biliOpenPGC(101, 201, "剧场番剧", "")
		if !a.theater || !a.fullScreen() {
			t.Fatalf("after biliOpenPGC in theater: theater=%v fullScreen=%v, want true/true", a.theater, a.fullScreen())
		}
		if a.bili.live != nil {
			t.Fatal("biliOpenPGC did not clear previous live player")
		}

		// Leaving the player via pop, space, root, mine, or search exits theater and fullscreen.
		for _, tc := range []struct {
			name  string
			leave func()
		}{
			{"pop", func() { a.biliPop() }},
			{"space", func() { a.biliOpenSpace(99, "UP", "") }},
			{"root", func() { a.biliSelectRoot(biliRootHome) }},
			{"mine", func() { a.biliOpenMineTab(biliMineTabHistory) }},
			{"searchWord", func() { a.biliSearchWord("关键字") }},
			{"search", func() { a.biliSearch("提交搜索") }},
		} {
			a.biliOpenVideo(bili.Video{AID: 12, BVID: "BV1th000003", Title: "待离开"})
			a.setFullScreen(true)
			tc.leave()
			if a.theater || a.fullScreen() {
				t.Fatalf("after %s in theater: theater=%v fullScreen=%v, want false/false", tc.name, a.theater, a.fullScreen())
			}
		}
	})
}

// #285: 全屏 puts the B 站 player's side panel away, as it hides the dock,
// and leaving it brings the panel back as it was: open again when it was
// open, still closed when the user had closed it.
func TestBiliFullScreenHidesTheSidePanel(t *testing.T) {
	t.Parallel()
	a, tt := newBiliPlayingApp(t, &stubBiliService{})
	bp := a.bili.player
	tt.Frame()
	if !bp.drawerOpen {
		t.Fatal("the side panel should start open at 1100 px")
	}
	full := func(on bool, what string) {
		t.Helper()
		if on {
			a.toggleFullScreen() // the bar's 全屏
		} else {
			a.setFullScreen(false) // Escape; the test has no window to toggle back
		}
		tt.Frame()
		if a.theater != on {
			t.Fatalf("%s: 全屏 %v", what, a.theater)
		}
	}
	full(true, "into 全屏")
	if bp.drawerOpen {
		t.Fatal("全屏 left the side panel open")
	}
	if _, ok := tt.Find("历史"); ok {
		t.Fatal("全屏 left the dock showing")
	}
	full(false, "out of 全屏")
	if !bp.drawerOpen {
		t.Fatal("leaving 全屏 left the side panel closed")
	}

	bp.drawerOpen = false // 收起栏
	tt.Frame()
	full(true, "into 全屏 again")
	full(false, "out again")
	if bp.drawerOpen {
		t.Fatal("leaving 全屏 opened the side panel the user had closed")
	}
}

// F5 loads the MyBili list showing anew (#351); over a video it leaves the
// video playing.
func TestBiliF5RefreshesList(t *testing.T) {
	t.Parallel()
	var pressed atomic.Bool // the grid loads no more on its own until F5
	svc := &stubBiliService{
		recommendFn: func(_ context.Context, freshIdx int) ([]bili.Video, error) {
			if freshIdx > 1 && !pressed.Load() {
				return nil, nil
			}
			return []bili.Video{{AID: int64(freshIdx), BVID: fmt.Sprintf("BV1f5batch%02d", freshIdx), CID: 1, Title: fmt.Sprintf("第 %d 批推荐", freshIdx)}}, nil
		},
	}
	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	tt.Frame()
	waitUntil(t, a, tt, "home loaded", func() bool { return a.bili != nil && a.bili.homeList(0).loaded })
	if !tt.HasText("第 1 批推荐") {
		t.Fatalf("first batch missing: %q", tt.Texts())
	}

	pressed.Store(true)
	tt.Key(0, ui.KeyF5)
	tt.Frame()
	waitUntil(t, a, tt, "F5 loaded a new batch", func() bool { return tt.HasText("第 2 批推荐") })
	if tt.HasText("第 1 批推荐") {
		t.Fatalf("F5 kept the old batch: %q", tt.Texts())
	}

	a.biliSearch("https://www.bilibili.com/video/BV1nVs16tESg/")
	tt.Frame()
	p := a.bili.player
	tt.Key(0, ui.KeyF5)
	tt.Frame()
	if !a.biliPlaying() || a.bili.player != p {
		t.Fatalf("F5 over a video replaced it: playing=%v", a.biliPlaying())
	}
}

// A right click on the picture does what 设置 chose (#361): at once without
// a double-click action, after a pause with one, and a double click its
// own action alone; with neither, nothing.
func TestBiliRightClickActions(t *testing.T) {
	t.Parallel()
	a, tt := newBiliPlayingApp(t, &stubBiliService{})
	tt.SetSize(1400, 860)
	tt.Frame()
	bp := a.bili.player
	full, ok := tt.Find("全屏")
	if !ok {
		t.Fatalf("no 全屏 button: %q", tt.Texts())
	}
	x, y := full.X-200, full.Y-150 // on the picture, above the bar
	rightClick := func() {
		tt.RightClickAt(x, y)
		tt.Frame()
	}

	bp.drawerOpen = false
	rightClick()
	if bp.drawerOpen || !a.biliPlaying() {
		t.Fatal("a right click acted with no action set")
	}

	a.biliRight = [2]biliRightAction{biliRightComments, biliRightNone}
	rightClick()
	if !bp.drawerOpen || bp.drawerTab != biliDrawerTabComments {
		t.Fatalf("开关评论区 left the panel open=%v tab=%d", bp.drawerOpen, bp.drawerTab)
	}
	tt.Advance(time.Second) // not a double click with the next
	rightClick()
	if bp.drawerOpen {
		t.Fatal("开关评论区 again left the comments open")
	}

	// With a double-click action the single waits, and a double click
	// does that action alone.
	a.biliRight = [2]biliRightAction{biliRightBack, biliRightComments}
	tt.Advance(time.Second)
	rightClick()
	rightClick()
	if !bp.drawerOpen {
		t.Fatal("the double click did not open the comments")
	}
	time.Sleep(biliRightDoubleWait + 100*time.Millisecond)
	tt.Frame()
	if !a.biliPlaying() {
		t.Fatal("the double click's first click went back as well")
	}
	tt.Advance(time.Second)
	rightClick()
	if !a.biliPlaying() {
		t.Fatal("the single acted before the double click's time was up")
	}
	waitUntil(t, a, tt, "返回上一页 after its wait", func() bool { return !a.biliPlaying() && a.bili.top() == nil })
}

// 首页's covers stay decoded while a video plays over it: back from the
// video they show at once, none fetched or decoded again (#349).
func TestBiliHomeCoversOutliveAVideo(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 672, 378))); err != nil {
		t.Fatal(err)
	}
	var fetches atomic.Int32
	var home []bili.Video
	for i := range 30 {
		home = append(home, bili.Video{AID: int64(i + 1), BVID: fmt.Sprintf("BV1cover%04d", i), CID: int64(100 + i), Title: fmt.Sprintf("封面视频 %d", i), Cover: fmt.Sprintf("https://i0.hdslb.com/bfs/archive/cover%d.jpg", i)})
	}
	svc := &stubBiliService{
		recommendFn: func(_ context.Context, page int) ([]bili.Video, error) {
			if page > 1 {
				return nil, nil
			}
			return home, nil
		},
		fetchImageFn: func(string) ([]byte, error) { fetches.Add(1); return buf.Bytes(), nil },
	}
	a, tt, _ := newBiliTestApp(t, svc)
	tt.SetSize(2400, 1800) // the whole grid on screen
	a.switchMode(modeBili)
	tt.Frame()
	waitUntil(t, a, tt, "home covers loaded", func() bool {
		n := 0
		for k, p := range a.bili.img.m {
			if !strings.Contains(k, "@672w") {
				continue
			}
			if p.bmp == nil {
				return false
			}
			n++
		}
		return n >= 12 // more than the default budget's worth
	})
	before := fetches.Load()

	a.biliOpenVideo(home[0])
	for range 5 {
		tt.Frame()
	}
	kept := 0
	a.biliPop()
	tt.Frame()
	for k, p := range a.bili.img.m {
		if strings.Contains(k, "@672w") {
			kept++
		}
		if strings.Contains(k, "@672w") && p.bmp == nil {
			t.Fatalf("cover %s not kept over the video", k)
		}
	}
	if n := fetches.Load() - before; n > 1 || kept < 12 { // the video's own cover, at its size
		t.Fatalf("%d pictures fetched again, %d covers kept", n, kept)
	}
}

// #408: a user-chosen low Bilibili quality (e.g. 480P/360P) must stay sticky
// when opening subsequent videos instead of jumping back to 4K/1080P60.
func TestBiliChosenQualityPersistsAcrossVideos(t *testing.T) {
	t.Parallel()
	var (
		mu       sync.Mutex
		reqCalls []struct {
			bvid string
			qn   int
		}
	)
	svc := &stubBiliService{
		playURLFn: func(_ context.Context, bvid string, cid int64, qn int) (bili.Playback, error) {
			mu.Lock()
			reqCalls = append(reqCalls, struct {
				bvid string
				qn   int
			}{bvid: bvid, qn: qn})
			mu.Unlock()
			gotQN := qn
			if gotQN == 0 {
				gotQN = 116
			}
			return bili.Playback{
				BVID:         bvid,
				CID:          cid,
				Quality:      gotQN,
				QualityLabel: bili.QualityLabel(gotQN),
				URL:          fmt.Sprintf("https://cdn.example/%s-%d.m4s", bvid, gotQN),
				Duration:     3 * time.Minute,
				DASH: &bili.DASHStream{
					Video: bili.DASHMedia{ID: gotQN, URLs: []string{fmt.Sprintf("https://cdn.example/%s-%d.m4s", bvid, gotQN)}, InitRange: "0-9", IndexRange: "10-19", Codecs: "avc1.64001f"},
				},
			}, nil
		},
	}
	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)

	a.biliOpenVideo(bili.Video{AID: 1, BVID: "BV1first0001", CID: 101, Title: "第一个视频"})
	waitUntil(t, a, tt, "first video opened", func() bool {
		return a.bili.player != nil && a.bili.player.pl.vp != nil && a.bili.player.pb.Quality == 116
	})

	// User explicitly switches down to 480P (qn=32).
	a.biliSetQuality(32, "480P")
	waitUntil(t, a, tt, "first video switched to 480P", func() bool {
		return a.bili.player != nil && a.bili.player.pl.vp != nil && a.bili.player.pb.Quality == 32
	})

	// Opening a second video must keep qn=32 instead of jumping back to 116/120.
	a.biliOpenVideo(bili.Video{AID: 2, BVID: "BV1second002", CID: 202, Title: "第二个视频"})
	waitUntil(t, a, tt, "second video opened at sticky 480P", func() bool {
		return a.bili.player != nil && a.bili.player.video.BVID == "BV1second002" && a.bili.player.pl.vp != nil
	})
	if got := a.bili.player.pb.Quality; got != 32 {
		t.Fatalf("second video quality = %d, want sticky 32 (480P)", got)
	}
	mu.Lock()
	defer mu.Unlock()
	last := reqCalls[len(reqCalls)-1]
	if last.bvid != "BV1second002" || last.qn != 32 {
		t.Fatalf("second video PlayURL call = %+v, want {BV1second002 32}", last)
	}
}

// #408: when a high-bitrate DASH rendition times out loading its index,
// biliLoadStream skips same-tier alternate codecs and automatically degrades
// to a lower-bitrate rendition (including re-requesting a lower AcceptQualities
// tier when FallbackDASH has no lower tier).
func TestBiliDASHTimeoutDegradesToLowerBitrate(t *testing.T) {
	t.Parallel()

	// Case 1: 4K AVC times out -> skips 4K HEVC (same tier) -> succeeds on 720P.
	t.Run("skips-same-tier-codec-on-timeout", func(t *testing.T) {
		svc := &stubBiliService{
			playURLFn: func(_ context.Context, bvid string, cid int64, _ int) (bili.Playback, error) {
				return bili.Playback{
					BVID: bvid, CID: cid, Quality: 120, Duration: 5 * time.Minute,
					DASH: &bili.DASHStream{Video: bili.DASHMedia{ID: 120, URLs: []string{"https://cdn.example/4k-avc.m4s"}, InitRange: "0-9", IndexRange: "10-19", Codecs: "avc1.640033"}},
					FallbackDASH: []*bili.DASHStream{
						{Video: bili.DASHMedia{ID: 120, URLs: []string{"https://cdn.example/4k-hevc.m4s"}, InitRange: "0-9", IndexRange: "10-19", Codecs: "hev1.1.6.L153.90"}},
						{Video: bili.DASHMedia{ID: 64, URLs: []string{"https://cdn.example/720p.m4s"}, InitRange: "0-9", IndexRange: "10-19", Codecs: "avc1.64001f"}},
					},
				}, nil
			},
		}
		a, tt, _ := newBiliTestApp(t, svc)
		open := a.openBiliStream
		var tried []string
		a.openBiliStream = func(ctx context.Context, u string, opts media.StreamOptions, native bool) (players, error) {
			tried = append(tried, u)
			if strings.Contains(u, "4k-") {
				return players{}, fmt.Errorf("media: load DASH video index: %w", context.DeadlineExceeded)
			}
			return open(ctx, u, opts, native)
		}
		a.switchMode(modeBili)
		a.biliOpenVideo(bili.Video{AID: 1, BVID: "BV1slow4k001", CID: 11, Title: "慢网4K"})
		waitUntil(t, a, tt, "degraded to 720P", func() bool {
			return a.bili.player != nil && a.bili.player.pl.vp != nil
		})
		if got := a.bili.player.pb.Quality; got != 64 {
			t.Fatalf("quality = %d, want 64", got)
		}
		for _, u := range tried {
			if strings.Contains(u, "4k-hevc") {
				t.Fatalf("should have skipped same-tier 4k-hevc after 4k timeout, tried=%v", tried)
			}
		}
	})

	// Case 2: primary 1080P60 times out with no lower FallbackDASH -> re-queries
	// PlayURL at lower AcceptQualities tier (64/720P) and succeeds.
	t.Run("requeries-lower-accept-quality-on-timeout", func(t *testing.T) {
		var requestedQNs []int
		svc := &stubBiliService{
			playURLFn: func(_ context.Context, bvid string, cid int64, qn int) (bili.Playback, error) {
				requestedQNs = append(requestedQNs, qn)
				accept := []bili.QualityOption{
					{QN: 116, Label: "1080P60"},
					{QN: 64, Label: "720P"},
					{QN: 32, Label: "480P"},
				}
				if qn == 64 {
					return bili.Playback{
						BVID: bvid, CID: cid, Quality: 64, QualityLabel: "720P",
						AcceptQualities: accept,
						Duration:        5 * time.Minute,
						DASH:            &bili.DASHStream{Video: bili.DASHMedia{ID: 64, URLs: []string{"https://cdn.example/720p.m4s"}, InitRange: "0-9", IndexRange: "10-19", Codecs: "avc1.64001f"}},
					}, nil
				}
				return bili.Playback{
					BVID: bvid, CID: cid, Quality: 116, QualityLabel: "1080P60",
					AcceptQualities: accept,
					Duration:        5 * time.Minute,
					DASH:            &bili.DASHStream{Video: bili.DASHMedia{ID: 116, URLs: []string{"https://cdn.example/1080p60.m4s"}, InitRange: "0-9", IndexRange: "10-19", Codecs: "avc1.640032"}},
				}, nil
			},
		}
		a, tt, _ := newBiliTestApp(t, svc)
		open := a.openBiliStream
		a.openBiliStream = func(ctx context.Context, u string, opts media.StreamOptions, native bool) (players, error) {
			if strings.Contains(u, "1080p60") {
				return players{}, fmt.Errorf("media: load DASH video index: %w", context.DeadlineExceeded)
			}
			return open(ctx, u, opts, native)
		}
		a.switchMode(modeBili)
		a.biliOpenVideo(bili.Video{AID: 2, BVID: "BV1slow60002", CID: 22, Title: "慢网60帧"})
		waitUntil(t, a, tt, "re-queried and played 720P", func() bool {
			return a.bili.player != nil && a.bili.player.pl.vp != nil && a.bili.player.errMsg == ""
		})
		if got := a.bili.player.pb.Quality; got != 64 {
			t.Fatalf("quality = %d, want 64", got)
		}
		if len(requestedQNs) != 2 || requestedQNs[0] != 0 || requestedQNs[1] != 64 {
			t.Fatalf("PlayURL qn sequence = %v, want [0 64]", requestedQNs)
		}
	})
}
