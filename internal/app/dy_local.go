package app

import (
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io/fs"
	"log"
	mrand "math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"douyin/internal/dy"
	"douyin/internal/tiktok"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// 本地 (#273) is the videos of folders on this computer, flicked through as
// 抖音's are, and shown as cards. What each file played, 喜欢, 收藏 and the
// 分类 the user put it in is kept in local-videos.json beside the settings,
// by its path; the list puts the least played first, those played as often
// in a new order each time. A video the user does not want goes to the
// system's trash, never deleted for good.

// A local video's dy.Video has its path as ID after localIDPrefix, and its
// file as PlayURL. It has no author: nothing of it goes to Douyin.
const localIDPrefix = "local:"

func isLocalVideo(v dy.Video) bool { return strings.HasPrefix(v.ID, localIDPrefix) }

func localVideoPath(v dy.Video) string { return strings.TrimPrefix(v.ID, localIDPrefix) }

// localSidecars is what a local video's file has beside it, as a download
// saves them: its bullet comments in time order (<name>.xml, else
// <name>.ass), and a subtitle track for each <name>[.lang].srt, its cues at
// the same index.
type localSidecars struct {
	danmaku []dy.Danmaku
	tracks  []dy.SubtitleTrack
	cues    [][]tiktok.SubtitleCue
}

// localSidecars is s's sidecars once read, nil meanwhile: the first ask
// reads them in the background, once for the slot.
func (a *app) localSidecars(s *slot) *localSidecars {
	if s.sidecars != nil || s.sidecarsLoading || !isLocalVideo(s.v) {
		return s.sidecars
	}
	s.sidecarsLoading = true
	path := localVideoPath(s.v)
	go func() {
		sc := readLocalSidecars(path)
		a.post(func() { s.sidecars, s.sidecarsLoading = sc, false })
	}()
	return nil
}

func readLocalSidecars(path string) *localSidecars {
	sc := &localSidecars{}
	for _, e := range loadLocalDanmakuSidecar(path) {
		sc.danmaku = append(sc.danmaku, dy.Danmaku{At: e.At, Text: e.Text})
	}
	slices.SortStableFunc(sc.danmaku, func(x, y dy.Danmaku) int { return cmp.Compare(x.At, y.At) })
	for _, f := range loadLocalSubtitleSidecars(path) {
		cues := make([]tiktok.SubtitleCue, len(f.Cues))
		for i, c := range f.Cues {
			cues[i] = tiktok.SubtitleCue{Start: c.From, End: c.To, Text: c.Text}
		}
		sc.tracks = append(sc.tracks, dy.SubtitleTrack{Lang: f.Lang, Label: f.Label, URL: localSubtitleScheme + f.Path})
		sc.cues = append(sc.cues, cues)
	}
	return sc
}

// localSubtitleScheme marks a local video's subtitle track as one of its
// sidecars, read with it rather than fetched.
const localSubtitleScheme = "local://"

// cuesOf is the cues of the track at url.
func (sc *localSidecars) cuesOf(url string) []tiktok.SubtitleCue {
	for i, tr := range sc.tracks {
		if tr.URL == url {
			return sc.cues[i]
		}
	}
	return nil
}

// localVideoExts are the files 本地 lists. A file still downloading, as
// .part or .crdownload, has its own extension and is left out.
var localVideoExts = map[string]bool{
	".mp4": true, ".mov": true, ".m4v": true, ".mkv": true,
	".webm": true, ".avi": true, ".flv": true, ".ts": true,
}

// localStat is what is kept of one file. A file with nothing to keep has
// no entry.
type localStat struct {
	Plays      int      `json:"plays,omitempty"`
	Liked      bool     `json:"liked,omitempty"`
	Saved      bool     `json:"saved,omitempty"`
	Categories []string `json:"categories,omitempty"` // of localStore.Categories, in its order
}

func (s localStat) empty() bool {
	return s.Plays == 0 && !s.Liked && !s.Saved && len(s.Categories) == 0
}

// localStore is local-videos.json.
type localStore struct {
	Folders    []string             `json:"folders,omitempty"`
	Categories []string             `json:"categories,omitempty"` // the user's own, in the order they show
	Videos     map[string]localStat `json:"videos,omitempty"`     // by the file's path
}

// localShelf is which of the videos 本地 shows: all, or those liked or saved.
type localShelf uint8

const (
	localAll localShelf = iota
	localLiked
	localSaved
)

var localShelfNames = [...]string{"全部", "喜欢", "收藏"}

// localFilter is what 本地 lists, its cards and the flicking through them:
// a shelf, or with category set, the videos put in it.
type localFilter struct {
	shelf    localShelf
	category string
}

func (f localFilter) keeps(st localStat) bool {
	switch {
	case f.category != "":
		return slices.Contains(st.Categories, f.category)
	case f.shelf == localLiked:
		return st.Liked
	case f.shelf == localSaved:
		return st.Saved
	}
	return true
}

// localVideos is 本地's state.
type localVideos struct {
	file    string // local-videos.json; "" keeps nothing
	store   localStore
	page    *page // 本地 in the dock
	filter  localFilter
	counted *slot // whose play was counted last: another plays before it counts again
	picking bool  // the folder dialog is open
	files   localFileServer

	trash    func(path string) error // to the system's trash; nil for mygo.Shell.TrashItem
	confirm  *slot                   // the video asked to go to the trash, until confirmed
	trashing bool                    // a file on its way there

	catOpen    bool      // the rail's 分类 menu
	catName    string    // the new category typed there
	catBox     ui.Handle // its field
	manageOpen bool      // 管理分类
	drafts     []string  // its fields, a category's new name by its place
	newName    string    // its field for a new one
}

// modalOpen reports whether a dialog of 本地 is over the window, which the
// player's keys stay out of.
func (l *localVideos) modalOpen() bool { return l.confirm != nil || l.manageOpen }

// loadLocalVideos reads local-videos.json and makes 本地's page.
func (a *app) loadLocalVideos() {
	l := &a.lv
	if a.settingsFile != "" {
		l.file = filepath.Join(filepath.Dir(a.settingsFile), "local-videos.json")
		if raw, err := os.ReadFile(l.file); err == nil {
			if err := json.Unmarshal(raw, &l.store); err != nil {
				log.Printf("local: read %s: %v", l.file, err)
				l.store = localStore{}
			}
		}
	}
	p := &page{title: "本地", grid: true, covers: portraitCovers}
	p.restart = a.localPager
	p.next = p.restart()
	l.page = p
}

func (l *localVideos) save() {
	if l.file == "" {
		return
	}
	raw, err := json.Marshal(l.store)
	if err == nil {
		err = writeFileAtomic(filepath.Dir(l.file), l.file, raw)
	}
	if err != nil {
		log.Printf("local: save: %v", err)
	}
}

func (l *localVideos) put(path string, st localStat) {
	if st.empty() {
		delete(l.store.Videos, path)
	} else {
		if l.store.Videos == nil {
			l.store.Videos = map[string]localStat{}
		}
		l.store.Videos[path] = st
	}
	l.save()
}

// localPager lists the folders' videos as they are now, once: the folders
// are read and the list ordered off the frame, from what is kept as the
// list starts.
func (a *app) localPager() dy.Pager[dy.Video] {
	l := &a.lv
	folders, stats, filter := slices.Clone(l.store.Folders), cloneLocalStats(l.store.Videos), l.filter
	rng := mrand.New(mrand.NewPCG(mrand.Uint64(), mrand.Uint64()))
	served := false
	return func() ([]dy.Video, error) {
		if served || len(folders) == 0 {
			return nil, nil
		}
		served = true
		files, err := scanLocal(folders)
		if err != nil {
			log.Printf("local: %v", err)
			if len(files) == 0 {
				return nil, err
			}
		}
		files = orderLocal(files, stats, filter, rng)
		vs := make([]dy.Video, len(files))
		for i, f := range files {
			vs[i] = f.video(stats[f.path], l.files.playURL(f.path))
		}
		return vs, nil
	}
}

func cloneLocalStats(m map[string]localStat) map[string]localStat {
	out := make(map[string]localStat, len(m))
	for k, v := range m {
		v.Categories = slices.Clone(v.Categories)
		out[k] = v
	}
	return out
}

// localFile is a video found in a folder.
type localFile struct {
	path string
	mod  time.Time
	size int64
}

func (f localFile) video(st localStat, playURL string) dy.Video {
	name := filepath.Base(f.path)
	return dy.Video{
		ID: localIDPrefix + f.path, Desc: strings.TrimSuffix(name, filepath.Ext(name)),
		PlayURL: playURL, Size: f.size, Created: f.mod, Liked: st.Liked, Saved: st.Saved,
	}
}

// scanLocal finds the videos in folders and those under them, each once
// where folders nest. Hidden files and folders are left out, and the
// recycle bin and system folders of a drive's root.
func scanLocal(folders []string) ([]localFile, error) {
	seen := map[string]bool{}
	var files []localFile
	var errs []error
	for _, root := range folders {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if p == root {
					return err
				}
				return nil // a folder it cannot read: the rest still lists
			}
			name := d.Name()
			if p != root && (strings.HasPrefix(name, ".") || d.IsDir() && (strings.HasPrefix(name, "$") || name == "System Volume Information")) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() || !localVideoExts[strings.ToLower(filepath.Ext(name))] || seen[p] {
				return nil
			}
			info, err := os.Stat(p) // through a link, to the file
			if err != nil || !info.Mode().IsRegular() {
				return nil
			}
			seen[p] = true
			files = append(files, localFile{path: p, mod: info.ModTime(), size: info.Size()})
			return nil
		})
		if err != nil {
			errs = append(errs, err)
		}
	}
	return files, errors.Join(errs...)
}

// orderLocal is the videos filter keeps, the least played first, those
// played as often shuffled by rng.
func orderLocal(files []localFile, stats map[string]localStat, filter localFilter, rng *mrand.Rand) []localFile {
	kept := make([]localFile, 0, len(files))
	for _, f := range files {
		if filter.keeps(stats[f.path]) {
			kept = append(kept, f)
		}
	}
	rng.Shuffle(len(kept), func(i, j int) { kept[i], kept[j] = kept[j], kept[i] })
	slices.SortStableFunc(kept, func(x, y localFile) int { return cmp.Compare(stats[x.path].Plays, stats[y.path].Plays) })
	return kept
}

// watchLocal counts s played once it played watchedAfter, as 抖音's are
// counted watched, and again once another played or it looped.
func (a *app) watchLocal(s *slot, at time.Duration, looped bool) {
	l := &a.lv
	if looped && l.counted == s {
		l.counted = nil
	}
	if at < watchedAfter || l.counted == s {
		return
	}
	l.counted = s
	path := localVideoPath(s.v)
	st := l.store.Videos[path]
	st.Plays++
	l.put(path, st)
}

// toggleLocal likes s's video, or saves it, or takes that back.
func (a *app) toggleLocal(s *slot, save bool) {
	path := localVideoPath(s.v)
	st := a.lv.store.Videos[path]
	if save {
		st.Saved = !st.Saved
		s.v.Saved = st.Saved
		a.sayTurned(true, st.Saved)
	} else {
		st.Liked = !st.Liked
		s.v.Liked = st.Liked
		a.sayTurned(false, st.Liked)
	}
	a.lv.put(path, st)
}

// localKeys are the 抖音 keys that work over a local video: the rest ask
// Douyin about it.
var localKeys = map[keyActionID]bool{actLike: true, actCollect: true, actAutoNext: true, actLocalCategory: true, actLocalTrash: true, actVideoMute: true}

// cleanCategory is name as a category is named, or "" where it cannot
// be one: empty, or another's name.
func (l *localVideos) cleanCategory(name, except string) string {
	name = strings.TrimSpace(name)
	if name == "" || name != except && slices.Contains(l.store.Categories, name) {
		return ""
	}
	return name
}

// addLocalCategory makes a category; false where name cannot be one.
func (a *app) addLocalCategory(name string) bool {
	l := &a.lv
	if name = l.cleanCategory(name, ""); name == "" {
		return false
	}
	l.store.Categories = append(l.store.Categories, name)
	l.save()
	return true
}

// renameLocalCategory names category old name, in every video put in it
// and in what 本地 shows.
func (a *app) renameLocalCategory(old, name string) bool {
	l := &a.lv
	i := slices.Index(l.store.Categories, old)
	if name = l.cleanCategory(name, old); i < 0 || name == "" {
		return false
	}
	l.store.Categories[i] = name
	for path, st := range l.store.Videos {
		if j := slices.Index(st.Categories, old); j >= 0 {
			st.Categories = slices.Clone(st.Categories)
			st.Categories[j] = name
			l.store.Videos[path] = st
		}
	}
	if l.filter.category == old {
		l.filter.category = name // the same videos
	}
	l.save()
	return true
}

// deleteLocalCategory takes category name away, and every video out of it.
func (a *app) deleteLocalCategory(name string) {
	l := &a.lv
	l.store.Categories = slices.DeleteFunc(slices.Clone(l.store.Categories), func(c string) bool { return c == name })
	for path, st := range l.store.Videos {
		if slices.Contains(st.Categories, name) {
			st.Categories = slices.DeleteFunc(slices.Clone(st.Categories), func(c string) bool { return c == name })
			if st.empty() {
				delete(l.store.Videos, path)
			} else {
				l.store.Videos[path] = st
			}
		}
	}
	l.save()
	if l.filter.category == name {
		a.setLocalFilter(localFilter{})
	}
}

// toggleLocalCategory puts s's video in category name, or takes it out.
func (a *app) toggleLocalCategory(s *slot, name string) {
	l := &a.lv
	path := localVideoPath(s.v)
	st := l.store.Videos[path]
	if slices.Contains(st.Categories, name) {
		st.Categories = slices.DeleteFunc(slices.Clone(st.Categories), func(c string) bool { return c == name })
	} else { // in the order the categories show
		st.Categories = slices.DeleteFunc(slices.Clone(l.store.Categories), func(c string) bool {
			return c != name && !slices.Contains(st.Categories, c)
		})
	}
	l.put(path, st)
}

// askTrashLocal asks to move s's file to the trash; asked already, pressed
// again, it moves it.
func (a *app) askTrashLocal(s *slot) {
	l := &a.lv
	if l.confirm == s {
		a.trashLocal(s)
		return
	}
	if !l.trashing {
		l.confirm = s
	}
}

// trashLocal moves s's file to the system's trash, through mygo, which on
// Windows refuses a file the recycle bin cannot take rather than delete it
// for good. Its player lets go of the file first: Windows does not move a
// file open. Moved, the video leaves the list and the next one plays.
func (a *app) trashLocal(s *slot) {
	l := &a.lv
	l.confirm = nil
	if l.trashing {
		return
	}
	p, path := l.page, localVideoPath(s.v)
	trash := l.trash
	if trash == nil {
		trash = mygo.Shell.TrashItem
	}
	l.trashing = true
	a.release(s)
	go func() {
		err := trash(path)
		for try := 0; err != nil && runtime.GOOS == "windows" && try < 3; try++ { // the decoder may hold it a moment on
			time.Sleep(250 * time.Millisecond)
			err = trash(path)
		}
		a.post(func() {
			l.trashing = false
			if err != nil {
				log.Printf("local: trash %s: %v", path, err)
				a.toast = fmt.Sprintf("没能移入回收站：%s", err)
				if runtime.GOOS == "darwin" {
					a.toast = fmt.Sprintf("没能移入废纸篓：%s", err)
				}
				a.fill()
				return
			}
			if i := slices.Index(p.list, s); i >= 0 {
				p.list = slices.Delete(p.list, i, i+1)
				if i < p.idx || p.idx >= len(p.list) && p.idx > 0 {
					p.idx--
				}
				if len(p.list) == 0 {
					p.playing = false
				}
			}
			if l.counted == s {
				l.counted = nil
			}
			if _, ok := l.store.Videos[path]; ok {
				delete(l.store.Videos, path)
				l.save()
			}
			a.toast = onOff(runtime.GOOS == "darwin", "已移入废纸篓", "已移入回收站")
			a.fill()
		})
	}()
}

func (a *app) setLocalFilter(f localFilter) {
	if a.lv.filter == f {
		return
	}
	a.lv.filter = f
	a.refresh(a.lv.page)
}

// pickLocalFolders asks for folders to add to 本地.
func (a *app) pickLocalFolders() {
	if a.lv.picking {
		return
	}
	a.lv.picking = true
	opts := mygo.OpenDialogOptions{Parent: a.win, Title: tl("选择本地视频文件夹"), ButtonLabel: tl("添加"), Directory: true, Multiple: true}
	go func() {
		paths, _ := mygo.Dialog.Open(opts)
		a.post(func() {
			a.lv.picking = false
			a.addLocalFolders(paths)
		})
	}()
}

func (a *app) addLocalFolders(paths []string) {
	l := &a.lv
	added := false
	for _, p := range paths {
		if abs, err := filepath.Abs(p); err == nil && !slices.Contains(l.store.Folders, abs) {
			l.store.Folders = append(l.store.Folders, abs)
			added = true
		}
	}
	if added {
		l.save()
		a.reloadLocal()
	}
}

func (a *app) removeLocalFolder(dir string) {
	l := &a.lv
	l.store.Folders = slices.DeleteFunc(slices.Clone(l.store.Folders), func(f string) bool { return f == dir })
	l.save()
	a.reloadLocal()
}

// reloadLocal reads the folders again: at once where 本地 shows, else once
// it does.
func (a *app) reloadLocal() {
	p := a.lv.page
	if len(a.pages) > 0 && a.cur() == p {
		a.refresh(p)
	} else {
		a.empty(p)
	}
}

// localHeader is atop 本地's cards: what they show, flicking through them,
// and adding folders.
func (a *app) localHeader(c *ui.Context) {
	l := &a.lv
	p := l.page
	ui.Row(c.Key("local-head")).Height(40+barGutter).Padding(0, barGutter+16, barGutter, 24).Gap(16).AlignItems(ui.Center).Children(func() {
		ui.ScrollHorizontal(c.Key("local-tabs")).Grow(1).Shrink(1).MinWidth(0).Gap(22).AlignItems(ui.Center).Children(func() {
			for i, name := range localShelfNames {
				f := localFilter{shelf: localShelf(i)}
				if localTab(c, "local-shelf-"+name, name, l.filter == f) {
					a.setLocalFilter(f)
				}
			}
			if len(l.store.Categories) > 0 {
				ui.Box(c).Width(1).Height(16).Background(pal.hairline)
			}
			for _, name := range l.store.Categories {
				f := localFilter{category: name}
				if localTab(c, "local-cat-"+name, name, l.filter == f) {
					a.setLocalFilter(f)
				}
			}
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if ui.Button(c.Key("local-manage"), tl("管理分类")).Clicked() {
				l.manageOpen = true
			}
			if len(p.list) > 0 && ui.Button(c.Key("local-play"), tl("开始刷播")).Clicked() {
				a.play(p, 0)
			}
			if ui.Button(c.Key("local-add"), tl("添加文件夹")).Disabled(l.picking).Clicked() {
				a.pickLocalFolders()
			}
			if len(l.store.Folders) > 0 && ui.Button(c.Key("local-folders"), tl("管理文件夹")).Clicked() {
				a.openModeSettings(modeDouyin)
			}
		})
	})
}

// localTab is a tab of localHeader, as 精选's.
func localTab(c *ui.Context, key, label string, on bool) bool {
	b := ui.ButtonBase(c.Key(key)).Column().Gap(5).AlignItems(ui.Center).FocusRing(false).Label(tl(label))
	b.Children(func() {
		color := pal.muted
		switch {
		case on:
			color = pal.strong
		case b.Hovered():
			color = pal.text
		}
		ui.Text(c, tl(label)).FontSize(15).FontWeight(onOff(on, 700, 500)).TextColor(color).SingleLine()
		bar := ui.Box(c).Width(16).Height(3).Radius(2)
		if on {
			bar.Background(pal.accent)
		}
	})
	return b.Clicked()
}

// localGrid is 本地's cards, or how to fill it while it has none.
func (a *app) localGrid(c *ui.Context, p *page) {
	l := &a.lv
	if len(p.list) == 0 {
		text := "这些文件夹里没有视频"
		switch {
		case len(l.store.Folders) == 0:
			text = "把电脑里的视频文件夹加进来，像刷抖音一样刷本地视频"
		case p.fetching || !p.done:
			text = "正在读取文件夹…"
		case p.msg != "":
			text = p.msg
		case l.filter.category != "":
			text = fmt.Sprintf("这个分类里还没有视频，刷视频时按 %s 加进来", a.bound(actLocalCategory).name)
		case l.filter.shelf == localLiked:
			text = "还没有喜欢的本地视频"
		case l.filter.shelf == localSaved:
			text = "还没有收藏的本地视频"
		}
		ui.Column(c.Key("local-empty")).Grow(1).Center().Gap(14).Padding(0, barGutter, 80, 0).Children(func() {
			ui.Icon(c, iconFolder).Size(40, 40).TextColor(pal.faint)
			ui.Text(c, tl(text)).FontSize(14).TextColor(pal.muted)
			if len(l.store.Folders) == 0 && ui.Button(c.Key("local-empty-add"), tl("添加文件夹")).Disabled(l.picking).Clicked() {
				a.pickLocalFolders()
			}
		})
		return
	}
	w, _ := a.roomSize(c)
	inner := w - a.pageLeft() - 24 - barGutter - 16
	cols := max(2, int((inner+16)/(180+16)))
	rows := (len(p.list) + cols - 1) / cols
	p.gridList.KeepOffset = true
	a.registerBackToTopList(&p.gridList)
	ui.List(c.Key("local-grid"), &p.gridList, rows+1, func(row int) {
		if row == rows {
			ui.Row(c.Key("local-foot")).Padding(24, 0, 32, 0).Justify(ui.Center).Children(func() {
				ui.Text(c, tl(fmt.Sprintf("共 %d 个视频", len(p.list)))).FontSize(12.5).TextColor(pal.faint)
			})
			return
		}
		ui.Row(c).Padding(0, barGutter, 26, 24).Gap(16).AlignItems(ui.Start).Children(func() {
			for j := range cols {
				if i := row*cols + j; i < len(p.list) {
					a.localCard(c.Key(fmt.Sprint(i)), p, i, p.list[i]).Grow(1).Basis(0).MinWidth(0)
				} else {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
				}
			}
		})
	}).Grow(1).Padding(4, 0, 0, 0)
}

// localCardTints color a card by its folder: a file has no cover to show.
var localCardTints = [...][2]ui.Color{
	{ui.Hex("#3a4a6b"), ui.Hex("#1d2538")},
	{ui.Hex("#5b3a6b"), ui.Hex("#2b1d38")},
	{ui.Hex("#6b4a3a"), ui.Hex("#382419")},
	{ui.Hex("#2f5d55"), ui.Hex("#17302c")},
	{ui.Hex("#6b3a48"), ui.Hex("#381d25")},
	{ui.Hex("#4f5a2f"), ui.Hex("#292f17")},
}

func localTint(dir string) [2]ui.Color {
	h := fnv.New32a()
	h.Write([]byte(dir))
	return localCardTints[h.Sum32()%uint32(len(localCardTints))]
}

// localCard is a video of 本地's grid: its name over its folder's color,
// how often it played, and whether it is liked or saved. A click flicks
// through the list from it.
func (a *app) localCard(c *ui.Context, p *page, i int, s *slot) ui.Element {
	path := localVideoPath(s.v)
	dir := filepath.Base(filepath.Dir(path))
	st := a.lv.store.Videos[path]
	b := ui.ButtonBase(c).Column().AlignItems(ui.Stretch).Justify(ui.Start).Gap(8).FocusRing(false).Label(tl(s.v.Desc))
	b.Children(func() {
		tint := localTint(filepath.Dir(path))
		ui.Box(c).AspectRatio(portraitCovers.ratio()).Radius(10).Clip().Gradient(tint[0], tint[1], 160).Children(func() {
			ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Children(func() {
				ui.Icon(c, iconPlay).Size(30, 30).TextColor(white).Opacity(onOff[float32](b.Hovered(), 0.95, 0.6))
			})
			ui.Text(c, tl(strings.ToUpper(strings.TrimPrefix(filepath.Ext(path), ".")))).Absolute().Top(8).Left(10).
				FontSize(11).FontWeight(700).TextColor(ui.RGBA(255, 255, 255, 0.7))
			ui.Row(c).Absolute().Left(0).Right(0).Bottom(0).Padding(18, 10, 7, 10).Gap(6).AlignItems(ui.Center).
				Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.55), 180).Children(func() {
				ui.Text(c, tl(fmt.Sprintf("播放 %d 次", st.Plays))).FontSize(12).FontWeight(500).TextColor(white).Grow(1)
				if st.Liked {
					ui.Icon(c, iconHeartFill).Size(13, 13).TextColor(vid.accent)
				}
				if st.Saved {
					ui.Icon(c, iconStar).Size(13, 13).TextColor(starColor)
				}
			})
		})
		ui.Text(c, tl(s.v.Desc)).FontSize(14).TextColor(onOff(b.Hovered(), pal.strong, pal.text)).MaxLines(2)
		if len(st.Categories) > 0 {
			dir += " · " + strings.Join(st.Categories, "、")
		}
		ui.Text(c, tl(dir)).FontSize(12).TextColor(pal.faint).SingleLine()
	})
	if b.Clicked() {
		a.play(p, i)
	}
	return b
}

// localCaption is over a local video in place of 抖音's: its name, its
// folder and how often it played.
func (a *app) localCaption(c *ui.Context, s *slot, stageH, alpha float32, active bool) bool {
	if alpha <= 0.01 && !active {
		return false
	}
	path := localVideoPath(s.v)
	col := ui.Column(c.Key("caption")).Absolute().Left(0).Right(0).Bottom(0).Padding(64, 96, 44+18+6, 18).Gap(6).
		Opacity(alpha).Translate(0, (1-alpha)*8).Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.55), 180)
	if !active {
		col.PassThrough()
	}
	shadow := ui.RGBA(0, 0, 0, 0.4)
	st := a.lv.store.Videos[path]
	hovered := false
	col.Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconFolder).Size(15, 15).TextColor(white)
			ui.Text(c, tl(filepath.Base(filepath.Dir(path)))).FontSize(16).FontWeight(700).TextColor(white).TextShadow(0, 1, 2, shadow).SingleLine().Shrink(1).MinWidth(0)
			ui.Text(c, tl(fmt.Sprintf("· 播放 %d 次", st.Plays))).FontSize(12.5).TextColor(ui.RGBA(255, 255, 255, 0.6))
		})
		if len(st.Categories) > 0 {
			ui.Row(c).Gap(6).Children(func() {
				for _, name := range st.Categories {
					ui.Row(c.Key("cat:" + name)).Height(22).PaddingX(8).Radius(6).AlignItems(ui.Center).Background(ui.RGBA(255, 255, 255, 0.16)).Children(func() {
						ui.Text(c, tl(name)).FontSize(12).FontWeight(500).TextColor(white).SingleLine()
					})
				}
			})
		}
		a.captionDesc(c, a.cur(), s, s.v.Desc, true, stageH, &hovered)
	})
	return hovered || col.Hovered()
}

// localRail is the rail beside a local video: 喜欢, 收藏 and 分类 kept here,
// moving its file to the trash, and back to the cards.
func (a *app) localRail(c *ui.Context, s *slot, icon, gap, alpha float32, active bool) bool {
	l := &a.lv
	col := ui.Column(c.Key("rail")).Absolute().Right(14).Bottom(64).Gap(gap).AlignItems(ui.Center).Opacity(alpha)
	if !active {
		col.PassThrough()
	}
	col.Children(func() {
		if railAction(c, "like", iconHeartFill, icon, onOff(s.v.Liked, "取消喜欢", "喜欢"), "喜欢", onOff(s.v.Liked, vid.accent, white)).Clicked() {
			a.toggleLocal(s, false)
		}
		if railAction(c, "collects", iconStar, icon, onOff(s.v.Saved, "取消收藏", "收藏"), "收藏", onOff(s.v.Saved, starColor, white)).Clicked() {
			a.toggleLocal(s, true)
		}
		in := len(l.store.Videos[localVideoPath(s.v)].Categories) > 0
		cat := railAction(c, "local-category", iconTag, icon, "设置分类", "分类", onOff(in || l.catOpen, vid.accent, white))
		if cat.Clicked() {
			l.catOpen = !l.catOpen
		}
		a.localCategoryMenu(c, cat, s)
		if railAction(c, "local-trash", iconTrash, icon, onOff(runtime.GOOS == "darwin", "移入废纸篓", "移入回收站"), "删除", white).Clicked() {
			a.askTrashLocal(s)
		}
		if railAction(c, "local-overview", iconGrid, icon, "全部视频", "总览", white).Clicked() {
			a.back()
		}
	})
	return col.Hovered()
}

var (
	iconTag   = strokeIcon(`<path d="M12.6 2.6A2 2 0 0 0 11.2 2H4a2 2 0 0 0-2 2v7.2a2 2 0 0 0 .6 1.4l8.7 8.7a2.4 2.4 0 0 0 3.4 0l6.6-6.6a2.4 2.4 0 0 0 0-3.4z"/><circle cx="7.5" cy="7.5" r="1.2"/>`)
	iconTrash = strokeIcon(`<path d="M3 6h18"/><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6"/><path d="M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"/>`)
)

// localCategoryMenu is beside the rail's 分类: each category, ticked where
// s's video is in it, the first nine also by their digit; and a field to
// make one with the video in it. It stays open from one video to the next,
// so that a list is sorted flicking through it.
func (a *app) localCategoryMenu(c *ui.Context, anchor ui.Element, s *slot) {
	l := &a.lv
	if !l.catOpen {
		return
	}
	in := l.store.Videos[localVideoPath(s.v)].Categories
	if !c.Focused(l.catBox) {
		for i, name := range l.store.Categories[:min(9, len(l.store.Categories))] {
			c.OnShortcut(0, ui.Key1+ui.Key(i), func() { a.toggleLocalCategory(s, name) })
		}
	}
	ui.PopoverBase(c.Key("local-categories"), anchor, &l.catOpen, func(panel ui.Element) {
		panel.AttachTo(anchor, ui.AnchorCenter, ui.AnchorRight).Margin(0, 34, 0, 0).
			Width(260).Padding(12).Gap(6).Radius(12).Background(vid.popover).
			Border(1, vid.hairline).Shadow(0, 8, 24, -4, ui.RGBA(0, 0, 0, 0.35)).
			Role(ui.RoleDialog).Label(tl("设置分类"))
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, tl("放进分类")).Grow(1).FontSize(14).FontWeight(600).TextColor(vid.text)
			if menuItem(c, iconSettings, "管理").Clicked() {
				l.catOpen, l.manageOpen = false, true
			}
		})
		if len(l.store.Categories) == 0 {
			ui.Text(c, tl("还没有分类，在下面新建一个")).FontSize(12.5).TextColor(vid.muted)
		}
		for i, name := range l.store.Categories {
			checked := slices.Contains(in, name)
			row := ui.CheckboxBase(c.Key("local-cat:"+name), &checked).Label(tl(name)).Height(34).PaddingX(8).Gap(8).Radius(7).AlignItems(ui.Center)
			row.Background(onOff(row.Hovered() || row.FocusVisible(), vid.press, vid.raised)).Children(func() {
				ui.Text(c, tl(onOff(i < 9, fmt.Sprint(i+1), ""))).FontSize(11.5).FontWeight(600).TextColor(vid.muted).Width(12)
				ui.Text(c, tl(name)).FontSize(13).TextColor(vid.text).SingleLine().Grow(1).Shrink(1).MinWidth(0)
				ink := onOff(checked, vid.accent, vid.muted)
				ui.Box(c).Size(17, 17).Radius(4).Center().Border(1, ink).Background(onOff(checked, ink, ui.Transparent)).Children(func() {
					if checked {
						ui.Icon(c, iconCheck).Size(12, 12).TextColor(white)
					}
				})
			})
			if row.Changed() {
				a.toggleLocalCategory(s, name)
			}
		}
		ui.Row(c).Height(32).PaddingX(8).Radius(7).AlignItems(ui.Center).Background(vid.raised).Children(func() {
			in := ui.TextInputBase(c.Key("local-cat-new"), &l.catName).Bind(&l.catBox).Grow(1).FontSize(13).
				Placeholder(tl("新建分类，回车放进去")).Label(tl("新建分类"))
			if in.Submitted() {
				if name := l.cleanCategory(l.catName, ""); name != "" && a.addLocalCategory(name) {
					a.toggleLocalCategory(s, name)
					l.catName = ""
					anchor.Focus() // the digits and ↑/↓ go on sorting
				} else {
					a.toast = "分类名不能为空，也不能和已有的重复"
				}
			}
		})
	})
}

// localDialogs are 本地's: asking before a file goes to the trash, and
// 管理分类.
func (a *app) localDialogs(c *ui.Context) {
	l := &a.lv
	w, h := c.Size()
	if s := l.confirm; s != nil {
		open := true
		title := onOff(runtime.GOOS == "darwin", "把这个视频移入废纸篓？", "把这个视频移入回收站？")
		ui.DialogBase(c.Key("local-trash"), &open, func(back, panel ui.Element) {
			back.Background(ui.RGBA(0, 0, 0, 0.5))
			panel.Width(min(440, w-32)).Radius(16).Padding(20).Gap(10).Background(pal.popover).Label(tl(title))
			ui.Text(c, tl(title)).FontSize(17).FontWeight(700).TextColor(pal.strong)
			ui.Text(c, tl(filepath.Base(localVideoPath(s.v)))).FontSize(13.5).TextColor(pal.text).MaxLines(3)
			ui.Text(c, tl(onOff(runtime.GOOS == "darwin", "可以在废纸篓里恢复。再按一次删除快捷键也会移入。", "可以在回收站里恢复。再按一次删除快捷键也会移入。"))).FontSize(12.5).TextColor(pal.muted)
			ui.Row(c).Gap(8).Justify(ui.End).Margin(8, 0, 0, 0).Children(func() {
				if ui.Button(c.Key("local-trash-cancel"), tl("取消")).Clicked() {
					l.confirm = nil
				}
				if ui.Button(c.Key("local-trash-ok"), tl(onOff(runtime.GOOS == "darwin", "移入废纸篓", "移入回收站"))).Clicked() {
					a.trashLocal(s)
				}
			})
			for _, k := range a.bound(actLocalTrash).combos {
				c.OnShortcut(k.mods, k.key, func() { a.trashLocal(s) })
			}
		})
		if !open {
			l.confirm = nil
		}
	}
	if !l.manageOpen {
		l.drafts = nil
		return
	}
	if len(l.drafts) != len(l.store.Categories) {
		l.drafts = slices.Clone(l.store.Categories)
	}
	counts := map[string]int{}
	for _, st := range l.store.Videos {
		for _, name := range st.Categories {
			counts[name]++
		}
	}
	ui.DialogBase(c.Key("local-manage"), &l.manageOpen, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.5))
		panel.Width(min(480, w-32)).MaxHeight(h - 32).Radius(16).Padding(20).Gap(10).Background(pal.popover).Label(tl("管理分类"))
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl("管理分类")).FontSize(17).FontWeight(700).TextColor(pal.strong).Grow(1)
			if iconButton(c.Key("local-manage-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
				l.manageOpen = false
			}
		})
		if len(l.store.Categories) == 0 {
			ui.Text(c, tl("还没有分类")).FontSize(13).TextColor(pal.muted)
		}
		field := func(key string, text *string, placeholder string) ui.Element {
			return ui.TextInput(c.Key(key), text).Grow(1).Height(32).Placeholder(tl(placeholder)).Label(tl(placeholder))
		}
		cats, drafts := l.store.Categories, l.drafts
		ui.Scroll(c.Key("local-manage-list")).Shrink(1).MinHeight(0).Gap(8).Children(func() {
			for i, name := range cats {
				ui.Row(c.Key(fmt.Sprint("cat", i))).Gap(8).AlignItems(ui.Center).Children(func() {
					in := field("local-rename", &drafts[i], "分类名称")
					ui.Text(c, tl(fmt.Sprintf("%d 个视频", counts[name]))).FontSize(12).TextColor(pal.faint).Width(64)
					rename := ui.Button(c.Key("local-rename-ok"), tl("改名")).Disabled(drafts[i] == name).Clicked()
					if (rename || in.Submitted()) && drafts[i] != name && !a.renameLocalCategory(name, drafts[i]) {
						a.toast = "分类名不能为空，也不能和已有的重复"
						drafts[i] = name
					}
					if ui.Button(c.Key("local-delete"), tl("删除")).Label(tl("删除分类「" + name + "」")).Clicked() {
						a.deleteLocalCategory(name)
						l.drafts = nil
					}
				})
			}
		})
		ui.Row(c.Key("local-new")).Gap(8).AlignItems(ui.Center).Margin(6, 0, 0, 0).Children(func() {
			in := field("local-new-name", &l.newName, "新分类名称")
			if ui.Button(c.Key("local-new-ok"), tl("新建")).Clicked() || in.Submitted() {
				if a.addLocalCategory(l.newName) {
					l.newName, l.drafts = "", nil
				} else {
					a.toast = "分类名不能为空，也不能和已有的重复"
				}
			}
		})
	})
}

// localFileServer serves 本地's files to AVFoundation on macOS over
// 127.0.0.1, as the proxy takes them: it remuxes the .mkv, .webm and .flv
// AVPlayer cannot open, from http alone. Each path is reachable at a token
// made of it and a secret of this run. Elsewhere the players open a path.
type localFileServer struct {
	once   sync.Once
	addr   string
	secret [32]byte
	mu     sync.Mutex
	paths  map[string]string // by token
}

func (f *localFileServer) playURL(path string) string {
	if runtime.GOOS != "darwin" {
		return path
	}
	f.once.Do(f.start)
	if f.addr == "" {
		return (&url.URL{Scheme: "file", Path: path}).String()
	}
	sum := sha256.Sum256(append(f.secret[:], path...))
	token := hex.EncodeToString(sum[:16])
	f.mu.Lock()
	f.paths[token] = path
	f.mu.Unlock()
	return "http://" + f.addr + "/" + token + "/" + url.PathEscape(filepath.Base(path))
}

func (f *localFileServer) start() {
	if _, err := rand.Read(f.secret[:]); err != nil {
		log.Printf("local: %v", err)
		return
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Printf("local: %v", err)
		return
	}
	f.paths, f.addr = map[string]string{}, ln.Addr().String()
	go func() { _ = http.Serve(ln, f) }()
}

func (f *localFileServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	f.mu.Lock()
	path, ok := f.paths[token]
	f.mu.Unlock()
	if !ok || r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	file, err := os.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, filepath.Base(path), info.ModTime(), file)
}
