// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/beilunyang/openhongguo/sdk"
	"github.com/beilunyang/openhongguo/sdk/model"
)

const (
	// DefaultAudioToneID is Fanqie's upgraded multi-role AI reading voice (多角色 · 升级版).
	DefaultAudioToneID int64 = 80

	// ClassicMultiAudioToneID is Fanqie's classic multi-role AI reading voice (多角色 · 经典版).
	ClassicMultiAudioToneID int64 = 51

	// toneInfoVersionName/Code are what toneinfo is asked as: Fanqie lists
	// the newer multi-role tones (97 多角色 · 升级版, 90 多角色 · 配乐版) only
	// to app versions that know them, while playinfo plays them for any.
	toneInfoVersionName = "7.4.7.32"
	toneInfoVersionCode = "74732"
)

// multiRoleDefaultToneIDs is the order the default voice takes among a
// book's multi-role tones: the upgraded one of either generation, then the
// classic, then with music.
var multiRoleDefaultToneIDs = []int64{DefaultAudioToneID, 97, ClassicMultiAudioToneID, 90}

// AudioTone describes one official Fanqie AI reading voice option.
type AudioTone struct {
	ID           int64  `json:"id"`
	Title        string `json:"title"`
	Description  string `json:"description,omitempty"`
	Badge        string `json:"badge,omitempty"`
	IsMultiTone  bool   `json:"is_multi_tone,omitempty"`
	ParentToneID int64  `json:"parent_tone_id,omitempty"`
	Gender       int    `json:"tone_gender,omitempty"`
}

// DisplayName returns the user-facing tone label, prefixing Badge when present
// and not already included in Title.
func (t AudioTone) DisplayName() string {
	title := strings.TrimSpace(t.Title)
	badge := strings.TrimSpace(t.Badge)
	if badge != "" && title != "" && !strings.Contains(title, badge) {
		return badge + " · " + title
	}
	if title != "" {
		return title
	}
	if badge != "" {
		return badge
	}
	return fmt.Sprintf("音色 %d", t.ID)
}

// AudiobookTone describes a human-narrated audiobook edition linked to a novel.
type AudiobookTone struct {
	ABookID string `json:"abook_id"`
	Title   string `json:"title"`
	IconURL string `json:"icon_url,omitempty"`
}

// AudioToneInfo holds the book-level AI reading tone catalog returned by
// /reading/bookapi/audio/toneinfo/.
type AudioToneInfo struct {
	BookID             string          `json:"book_id"`
	FirstChapterItemID string          `json:"first_chapter_item_id,omitempty"`
	TTSStatus          string          `json:"tts_status,omitempty"`
	TTSTones           []AudioTone     `json:"tts_tones,omitempty"`
	AudioTones         []AudiobookTone `json:"audio_tones,omitempty"`
}

func (info *AudioToneInfo) clone() *AudioToneInfo {
	if info == nil {
		return nil
	}
	cp := *info
	if info.TTSTones != nil {
		cp.TTSTones = append([]AudioTone(nil), info.TTSTones...)
	}
	if info.AudioTones != nil {
		cp.AudioTones = append([]AudiobookTone(nil), info.AudioTones...)
	}
	return &cp
}

// AudioPlayInfo holds one chapter's resolved Fanqie AI reading stream URL,
// unwrapped CENC key (when encrypted), and stream metadata.
type AudioPlayInfo struct {
	BookID        string        `json:"book_id"`
	ItemID        string        `json:"item_id"`
	ToneID        int64         `json:"tone_id"`
	ToneTitle     string        `json:"tone_title,omitempty"`
	MainURL       string        `json:"main_url"`
	BackupURL     string        `json:"backup_url,omitempty"`
	Encrypted     bool          `json:"encrypted,omitempty"`
	EncryptionKey string        `json:"encryption_key,omitempty"`
	DecryptKey    []byte        `json:"decrypt_key,omitempty"`
	Duration      time.Duration `json:"duration,omitempty"`
	Bitrate       int           `json:"bitrate,omitempty"`
	Size          int64         `json:"size,omitempty"`
	Codec         string        `json:"codec,omitempty"`
	SampleRate    int           `json:"sample_rate,omitempty"`
	Loudness      float64       `json:"loudness,omitempty"`
	Peak          float64       `json:"peak,omitempty"`
	VID           string        `json:"vid,omitempty"`
	CanStreamTTS  bool          `json:"can_stream_tts,omitempty"`
	ExpiresAt     time.Time     `json:"expires_at,omitempty"`
}

// AudioTimePoint maps a chapter paragraph index to its audio playback offset in
// milliseconds.
type AudioTimePoint struct {
	Para           int    `json:"para"`
	ContainerIndex int    `json:"container_index"`
	StartTimeMS    int64  `json:"start_time_ms"`
	ItemID         string `json:"item_id,omitempty"`
}

// AudioTimePointSet holds the sorted paragraph-to-audio alignment points for
// one chapter.
type AudioTimePointSet struct {
	BookID      string           `json:"book_id"`
	ItemID      string           `json:"item_id"`
	ToneID      int64            `json:"tone_id"`
	AudioBookID string           `json:"audio_book_id,omitempty"`
	Points      []AudioTimePoint `json:"points,omitempty"`
}

var officialDefaultAudioTones = []AudioTone{
	{
		ID:           DefaultAudioToneID,
		Title:        "升级版",
		Description:  "自然流畅",
		Badge:        "多角色",
		IsMultiTone:  true,
		ParentToneID: ClassicMultiAudioToneID,
		Gender:       0,
	},
	{
		ID:           ClassicMultiAudioToneID,
		Title:        "经典版",
		Description:  "很多人听",
		Badge:        "多角色",
		IsMultiTone:  true,
		ParentToneID: ClassicMultiAudioToneID,
		Gender:       0,
	},
	{
		ID:           74,
		Title:        "成熟大叔音升级版",
		ParentToneID: 4,
		Gender:       1,
	},
	{
		ID:           64,
		Title:        "成熟大叔音",
		ParentToneID: 4,
		Gender:       1,
	},
	{
		ID:           1,
		Title:        "甜美少女音",
		ParentToneID: 1,
		Gender:       2,
	},
	{
		ID:           100,
		Title:        "俏皮御姐音",
		ParentToneID: 6,
		Gender:       2,
	},
	{
		ID:           5,
		Title:        "开朗青年音",
		ParentToneID: 2,
		Gender:       1,
	},
	{
		ID:           2,
		Title:        "清亮青叔音",
		ParentToneID: 2,
		Gender:       1,
	},
	{
		ID:           6,
		Title:        "温柔淑女音",
		ParentToneID: 6,
		Gender:       2,
	},
	{
		ID:           29,
		Title:        "儒雅大叔音",
		ParentToneID: 2,
		Gender:       1,
	},
}

// DefaultAudioTones returns a fresh copy of the 10 official Fanqie AI reading
// tones documented from com.dragon.read.
func DefaultAudioTones() []AudioTone {
	out := make([]AudioTone, len(officialDefaultAudioTones))
	copy(out, officialDefaultAudioTones)
	return out
}

// AudioToneLabel returns the display name for toneID, checking tones first and
// then DefaultAudioTones() before falling back to "音色 <id>".
func AudioToneLabel(tones []AudioTone, toneID int64) string {
	for _, t := range tones {
		if t.ID == toneID {
			return t.DisplayName()
		}
	}
	for _, t := range officialDefaultAudioTones {
		if t.ID == toneID {
			return t.DisplayName()
		}
	}
	return fmt.Sprintf("音色 %d", toneID)
}

// ResolveAudioTone picks the best available tone from tones for preferred:
// exact match -> multi-role default (80 -> 97 -> 51 -> 90 -> any multi-role)
// when preferred is unset or 80 ->
// parent-tone fallback via DefaultAudioTones() -> first available tone.
func ResolveAudioTone(tones []AudioTone, preferred int64) (AudioTone, bool) {
	if len(tones) == 0 {
		return AudioTone{}, false
	}
	findByID := func(id int64) (AudioTone, bool) {
		for _, t := range tones {
			if t.ID == id {
				return t, true
			}
		}
		return AudioTone{}, false
	}

	if preferred > 0 {
		if t, ok := findByID(preferred); ok {
			return t, true
		}
	}
	if preferred <= 0 || preferred == DefaultAudioToneID {
		for _, id := range multiRoleDefaultToneIDs {
			if t, ok := findByID(id); ok {
				return t, true
			}
		}
		for _, t := range tones {
			if t.IsMultiTone {
				return t, true
			}
		}
	}
	if preferred > 0 {
		var parentID int64
		for _, known := range officialDefaultAudioTones {
			if known.ID == preferred {
				parentID = known.ParentToneID
				break
			}
		}
		if parentID > 0 {
			if t, ok := findByID(parentID); ok {
				return t, true
			}
			for _, t := range tones {
				if t.ParentToneID == parentID {
					return t, true
				}
			}
		}
	}
	return tones[0], true
}

// UnwrapAudioKey unwraps Fanqie's 37-byte PlayAuth spade_a key material into a
// 16-byte AES-128-CTR content key.
func UnwrapAudioKey(spadeA string) ([]byte, error) {
	spadeA = strings.TrimSpace(spadeA)
	if spadeA == "" {
		return nil, errors.New("fq: empty audio encryption key")
	}
	ck, err := sdk.ContentKey(&model.Playback{Protected: true, KeyMaterial: spadeA})
	if err != nil {
		return nil, fmt.Errorf("fq: unwrap audio key: %w", err)
	}
	raw, err := hex.DecodeString(strings.TrimSpace(ck.Hex))
	if err != nil {
		return nil, fmt.Errorf("fq: decode unwrapped audio key: %w", err)
	}
	if len(raw) != 16 {
		return nil, fmt.Errorf("fq: unwrapped audio key length %d, want 16", len(raw))
	}
	return raw, nil
}

// --- wire types & parsers ---

type flexFloat64 float64

func (f *flexFloat64) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*f = 0
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			*f = 0
			return nil
		}
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return err
		}
		*f = flexFloat64(v)
		return nil
	}
	var v float64
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*f = flexFloat64(v)
	return nil
}

type appAudioToneInfoRaw struct {
	RelateNovelBookID flexString `json:"relate_novel_bookid"`
	TTSTones          []struct {
		ID           flexInt64 `json:"id"`
		Title        string    `json:"title"`
		Description  string    `json:"description"`
		Badge        string    `json:"badge"`
		IsMultiTone  flexBool  `json:"is_multi_tone"`
		ParentToneID flexInt64 `json:"parent_tone_id"`
		ToneGender   flexInt   `json:"tone_gender"`
	} `json:"tts_tones"`
	AudioTones []struct {
		ABookID flexString `json:"abook_id"`
		Title   string     `json:"title"`
		IconURL string     `json:"icon_url"`
	} `json:"audio_tones"`
	BookInfos []struct {
		BookID             flexString `json:"book_id"`
		FirstChapterItemID flexString `json:"first_chapter_item_id"`
		TTSStatus          flexString `json:"tts_status"`
	} `json:"book_infos"`
}

func parseAppAudioToneInfo(bookID string, data json.RawMessage) (*AudioToneInfo, error) {
	var raw appAudioToneInfoRaw
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("fq: parse audio/toneinfo: %w", err)
	}
	resolvedBookID := firstNonEmpty(strings.TrimSpace(bookID), strings.TrimSpace(raw.RelateNovelBookID.String()))
	out := &AudioToneInfo{
		BookID: resolvedBookID,
	}
	if len(raw.BookInfos) > 0 {
		chosen := raw.BookInfos[0]
		for _, bi := range raw.BookInfos {
			if strings.TrimSpace(bi.BookID.String()) == resolvedBookID && resolvedBookID != "" {
				chosen = bi
				break
			}
		}
		if out.BookID == "" {
			out.BookID = strings.TrimSpace(chosen.BookID.String())
		}
		out.FirstChapterItemID = strings.TrimSpace(chosen.FirstChapterItemID.String())
		out.TTSStatus = strings.TrimSpace(chosen.TTSStatus.String())
	}
	if len(raw.TTSTones) > 0 {
		out.TTSTones = make([]AudioTone, 0, len(raw.TTSTones))
		for _, t := range raw.TTSTones {
			id := t.ID.Int64()
			if id <= 0 {
				continue
			}
			out.TTSTones = append(out.TTSTones, AudioTone{
				ID:           id,
				Title:        strings.TrimSpace(t.Title),
				Description:  strings.TrimSpace(t.Description),
				Badge:        strings.TrimSpace(t.Badge),
				IsMultiTone:  t.IsMultiTone.Bool(),
				ParentToneID: t.ParentToneID.Int64(),
				Gender:       t.ToneGender.Int(),
			})
		}
	}
	if len(raw.AudioTones) > 0 {
		out.AudioTones = make([]AudiobookTone, 0, len(raw.AudioTones))
		for _, a := range raw.AudioTones {
			abookID := strings.TrimSpace(a.ABookID.String())
			title := strings.TrimSpace(a.Title)
			if abookID == "" && title == "" {
				continue
			}
			out.AudioTones = append(out.AudioTones, AudiobookTone{
				ABookID: abookID,
				Title:   title,
				IconURL: strings.TrimSpace(a.IconURL),
			})
		}
	}
	return out, nil
}

type appAudioPlayItemRaw struct {
	MainURL       string          `json:"main_url"`
	BackupURL     string          `json:"backup_url"`
	IsEncrypt     flexBool        `json:"is_encrypt"`
	EncryptionKey string          `json:"encryption_key"`
	ItemID        flexString      `json:"item_id"`
	TaskID        string          `json:"task_id"`
	VID           string          `json:"vid"`
	CanStreamTTS  flexBool        `json:"can_stream_tts"`
	Quality       flexInt         `json:"quality"`
	Indate        flexInt64       `json:"indate"`
	VideoModel    json.RawMessage `json:"video_model"`
}

type appAudioVolumeRaw struct {
	Loudness *flexFloat64 `json:"loudness"`
	Peak     *flexFloat64 `json:"peak"`
}

type appAudioVideoTrackRaw struct {
	MainURL          string             `json:"main_url"`
	BackupURL1       string             `json:"backup_url_1"`
	Bitrate          flexInt            `json:"bitrate"`
	CodecType        string             `json:"codec_type"`
	Size             flexInt64          `json:"size"`
	Encrypt          flexBool           `json:"encrypt"`
	EncryptionMethod string             `json:"encryption_method"`
	SpadeA           string             `json:"spade_a"`
	KID              string             `json:"kid"`
	AudioSampleRate  flexInt            `json:"audio_sample_rate"`
	Volume           *appAudioVolumeRaw `json:"volume"`
}

type appAudioVideoModelRaw struct {
	VideoDuration flexFloat64                      `json:"video_duration"`
	URLExpire     flexInt64                        `json:"url_expire"`
	Volume        *appAudioVolumeRaw               `json:"volume"`
	VideoList     map[string]appAudioVideoTrackRaw `json:"video_list"`
}

func parseAppAudioVideoModel(raw json.RawMessage) (*appAudioVideoModelRaw, error) {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return nil, nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return nil, err
		}
		b = bytes.TrimSpace([]byte(s))
		if len(b) == 0 {
			return nil, nil
		}
	}
	var vm appAudioVideoModelRaw
	if err := json.Unmarshal(b, &vm); err != nil {
		return nil, err
	}
	return &vm, nil
}

func decodeBase64URL(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		return s
	}
	if dec, err := base64.StdEncoding.DecodeString(s); err == nil {
		return strings.TrimSpace(string(dec))
	}
	if dec, err := base64.RawStdEncoding.DecodeString(s); err == nil {
		return strings.TrimSpace(string(dec))
	}
	return ""
}

func parseAppAudioPlayInfo(bookID string, requestedItemIDs []string, toneID int64, data json.RawMessage, now time.Time) ([]AudioPlayInfo, error) {
	b := bytes.TrimSpace(data)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return nil, nil
	}
	var rawItems []appAudioPlayItemRaw
	if err := json.Unmarshal(b, &rawItems); err != nil {
		return nil, fmt.Errorf("fq: parse audio/playinfo: %w", err)
	}
	out := make([]AudioPlayInfo, 0, len(rawItems))
	for i, raw := range rawItems {
		vm, err := parseAppAudioVideoModel(raw.VideoModel)
		if err != nil {
			return nil, fmt.Errorf("fq: parse audio/playinfo video_model: %w", err)
		}
		var v1 *appAudioVideoTrackRaw
		if vm != nil && len(vm.VideoList) > 0 {
			if t, ok := vm.VideoList["video_1"]; ok {
				v1 = &t
			} else {
				keys := make([]string, 0, len(vm.VideoList))
				for k := range vm.VideoList {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				t := vm.VideoList[keys[0]]
				v1 = &t
			}
		}

		mainURL := strings.TrimSpace(raw.MainURL)
		if mainURL == "" && v1 != nil {
			mainURL = decodeBase64URL(v1.MainURL)
		}
		backupURL := strings.TrimSpace(raw.BackupURL)
		if backupURL == "" && v1 != nil {
			backupURL = decodeBase64URL(v1.BackupURL1)
		}
		if mainURL == "" && backupURL != "" {
			mainURL, backupURL = backupURL, ""
		}
		if mainURL == "" {
			// An empty url with can_stream_tts is how Fanqie says this tone was
			// never rendered for the chapter; its app streams it sentence by
			// sentence instead.
			return nil, fmt.Errorf("%w: audio/playinfo item %d has no url", ErrNoChapterAudio, i)
		}

		var v1SpadeA string
		var v1Encrypt bool
		if v1 != nil {
			v1SpadeA = strings.TrimSpace(v1.SpadeA)
			v1Encrypt = v1.Encrypt.Bool()
		}
		spadeA := firstNonEmpty(strings.TrimSpace(raw.EncryptionKey), v1SpadeA)
		encrypted := raw.IsEncrypt.Bool() || v1Encrypt || spadeA != ""

		var decryptKey []byte
		if encrypted {
			key, err := UnwrapAudioKey(spadeA)
			if err != nil {
				return nil, err
			}
			decryptKey = key
		}

		fallbackItemID := ""
		if i < len(requestedItemIDs) {
			fallbackItemID = requestedItemIDs[i]
		} else if len(requestedItemIDs) == 1 {
			fallbackItemID = requestedItemIDs[0]
		}

		item := AudioPlayInfo{
			BookID:        strings.TrimSpace(bookID),
			ItemID:        firstNonEmpty(strings.TrimSpace(raw.ItemID.String()), fallbackItemID),
			ToneID:        toneID,
			MainURL:       mainURL,
			BackupURL:     backupURL,
			Encrypted:     encrypted,
			EncryptionKey: spadeA,
			DecryptKey:    decryptKey,
			VID:           strings.TrimSpace(raw.VID),
			CanStreamTTS:  raw.CanStreamTTS.Bool(),
		}

		if vm != nil {
			if vm.VideoDuration > 0 {
				item.Duration = time.Duration(math.Round(float64(vm.VideoDuration) * float64(time.Second)))
			}
			if expire := vm.URLExpire.Int64(); expire > 0 {
				item.ExpiresAt = time.Unix(expire, 0).UTC()
			}
			if vm.Volume != nil {
				if vm.Volume.Loudness != nil {
					item.Loudness = float64(*vm.Volume.Loudness)
				}
				if vm.Volume.Peak != nil {
					item.Peak = float64(*vm.Volume.Peak)
				}
			}
		}
		if item.ExpiresAt.IsZero() {
			if indate := raw.Indate.Int64(); indate > 0 {
				item.ExpiresAt = now.UTC().Add(time.Duration(indate) * time.Second)
			}
		}
		if v1 != nil {
			item.Bitrate = v1.Bitrate.Int()
			item.Size = v1.Size.Int64()
			item.Codec = strings.TrimSpace(v1.CodecType)
			item.SampleRate = v1.AudioSampleRate.Int()
			if v1.Volume != nil {
				if v1.Volume.Loudness != nil {
					item.Loudness = float64(*v1.Volume.Loudness)
				}
				if v1.Volume.Peak != nil {
					item.Peak = float64(*v1.Volume.Peak)
				}
			}
		}

		out = append(out, item)
	}
	return out, nil
}

type appAudioTimePointRaw struct {
	Para           flexInt    `json:"para"`
	ContainerIndex flexInt    `json:"container_index"`
	StartTime      flexInt64  `json:"start_time"`
	ItemID         flexString `json:"item_id"`
}

type appAudioParaMatchDataRaw struct {
	TextParaMatchData map[string][]appAudioTimePointRaw `json:"text_para_match_data"`
}

type appAudioTimePointEnvelopeRaw struct {
	ParaMatchData     *appAudioParaMatchDataRaw         `json:"para_match_data"`
	TextParaMatchData map[string][]appAudioTimePointRaw `json:"text_para_match_data"`
	Data              *struct {
		ParaMatchData     *appAudioParaMatchDataRaw         `json:"para_match_data"`
		TextParaMatchData map[string][]appAudioTimePointRaw `json:"text_para_match_data"`
	} `json:"data"`
}

func parseAppAudioTimePoints(bookID, itemID string, toneID int64, data json.RawMessage) (*AudioTimePointSet, error) {
	var env appAudioTimePointEnvelopeRaw
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("fq: parse audio/timepoint: %w", err)
	}
	var textMap map[string][]appAudioTimePointRaw
	switch {
	case env.ParaMatchData != nil && len(env.ParaMatchData.TextParaMatchData) > 0:
		textMap = env.ParaMatchData.TextParaMatchData
	case env.Data != nil && env.Data.ParaMatchData != nil && len(env.Data.ParaMatchData.TextParaMatchData) > 0:
		textMap = env.Data.ParaMatchData.TextParaMatchData
	case len(env.TextParaMatchData) > 0:
		textMap = env.TextParaMatchData
	case env.Data != nil && len(env.Data.TextParaMatchData) > 0:
		textMap = env.Data.TextParaMatchData
	}

	bookID = strings.TrimSpace(bookID)
	out := &AudioTimePointSet{
		BookID: bookID,
		ItemID: strings.TrimSpace(itemID),
		ToneID: toneID,
	}
	if len(textMap) == 0 {
		return out, nil
	}

	var rawPoints []appAudioTimePointRaw
	if pts, ok := textMap[bookID]; ok && len(pts) > 0 {
		out.AudioBookID = bookID
		rawPoints = pts
	} else {
		keys := make([]string, 0, len(textMap))
		for k := range textMap {
			if strings.TrimSpace(k) == "" {
				continue
			}
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if len(textMap[k]) > 0 {
				out.AudioBookID = strings.TrimSpace(k)
				rawPoints = textMap[k]
				break
			}
		}
		if out.AudioBookID == "" {
			if _, ok := textMap[bookID]; ok {
				out.AudioBookID = bookID
			} else if len(keys) > 0 {
				out.AudioBookID = strings.TrimSpace(keys[0])
			}
		}
	}

	if len(rawPoints) == 0 {
		return out, nil
	}
	points := make([]AudioTimePoint, 0, len(rawPoints))
	for _, rp := range rawPoints {
		para := rp.Para.Int()
		if para < 0 || para >= TitleParaIndex {
			continue
		}
		points = append(points, AudioTimePoint{
			Para:           para,
			ContainerIndex: rp.ContainerIndex.Int(),
			StartTimeMS:    rp.StartTime.Int64(),
			ItemID:         strings.TrimSpace(rp.ItemID.String()),
		})
	}
	sort.SliceStable(points, func(i, j int) bool {
		if points[i].StartTimeMS != points[j].StartTimeMS {
			return points[i].StartTimeMS < points[j].StartTimeMS
		}
		return points[i].Para < points[j].Para
	})
	out.Points = points
	return out, nil
}

// --- appClient audio endpoints ---

func (c *appClient) getWithDeviceRetry(ctx context.Context, path string, pairs [][2]string) (json.RawMessage, error) {
	data, err := c.get(ctx, path, pairs)
	if errors.Is(err, errEmptyResponse) || isAppDeviceRejected(err) {
		c.resetDevice()
		data, err = c.get(ctx, path, pairs)
	}
	return data, err
}

// AudioToneInfo fetches the book-level AI reading tone panel from
// /reading/bookapi/audio/toneinfo/.
func (c *appClient) AudioToneInfo(ctx context.Context, bookID string) (*AudioToneInfo, error) {
	bookID = strings.TrimSpace(bookID)
	data, err := c.getWithDeviceRetry(ctx, "/reading/bookapi/audio/toneinfo/", [][2]string{
		{"book_id", bookID},
		{"version_code", toneInfoVersionCode},
		{"version_name", toneInfoVersionName},
		{"manifest_version_code", toneInfoVersionCode},
		{"update_version_code", toneInfoVersionCode},
	})
	if err != nil {
		return nil, err
	}
	return parseAppAudioToneInfo(bookID, data)
}

// AudioPlayInfo fetches chapter-level AI reading playback info from
// /reading/reader/audio/playinfo/.
func (c *appClient) AudioPlayInfo(ctx context.Context, bookID string, itemIDs []string, toneID int64, reqType string) ([]AudioPlayInfo, error) {
	bookID = strings.TrimSpace(bookID)
	cleaned := make([]string, 0, len(itemIDs))
	for _, raw := range itemIDs {
		if id := strings.TrimSpace(raw); id != "" {
			cleaned = append(cleaned, id)
		}
	}
	if len(cleaned) == 0 {
		return nil, ErrInvalidID
	}
	if toneID <= 0 {
		toneID = DefaultAudioToneID
	}
	reqType = strings.TrimSpace(reqType)
	if reqType == "" {
		reqType = "play"
	}
	data, err := c.getWithDeviceRetry(ctx, "/reading/reader/audio/playinfo/", [][2]string{
		{"book_id", bookID},
		{"item_ids", strings.Join(cleaned, ",")},
		{"tone_id", strconv.FormatInt(toneID, 10)},
		{"req_type", reqType},
	})
	if err != nil {
		return nil, err
	}
	return parseAppAudioPlayInfo(bookID, cleaned, toneID, data, c.now())
}

// AudioTimePoints fetches paragraph-to-audio alignment timestamps from
// /reading/reader/audio/timepoint/.
func (c *appClient) AudioTimePoints(ctx context.Context, bookID, itemID string, toneID int64) (*AudioTimePointSet, error) {
	bookID = strings.TrimSpace(bookID)
	itemID = strings.TrimSpace(itemID)
	if toneID <= 0 {
		toneID = DefaultAudioToneID
	}
	data, err := c.getWithDeviceRetry(ctx, "/reading/reader/audio/timepoint/", [][2]string{
		{"book_id", bookID},
		{"item_id", itemID},
		{"tone_id", strconv.FormatInt(toneID, 10)},
		{"req_type", "para_match_text"},
	})
	if err != nil {
		return nil, err
	}
	return parseAppAudioTimePoints(bookID, itemID, toneID, data)
}
