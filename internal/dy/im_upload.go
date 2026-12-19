package dy

import (
	"bytes"
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// One draft belongs to one recipient. A retry of an unacknowledged send
// reuses both the uploaded resource and the original client message ID.
type DMAttachment struct {
	Name                string
	Size                int64
	Preview             []byte
	path                string
	info                os.FileInfo
	kind                uint64
	clientID, recipient string
	content             json.RawMessage
	sent                Message
}

func (s DMSticker) Attachment() *DMAttachment {
	body, msg := s.message()
	return &DMAttachment{Name: msg.Text, kind: 5, content: body, sent: msg, clientID: newIMID()}
}

// Keep only a fingerprint so an account change during an upload cannot
// redirect the final message to another login.
func imSession(l login) string {
	for _, part := range strings.Split(l.cookie, ";") {
		if id, ok := strings.CutPrefix(strings.TrimSpace(part), "sessionid="); ok && id != "" {
			return sha256Hex([]byte(id))
		}
	}
	return ""
}

func (ch Chat) sameLogin(l login) bool {
	return ch.ownerSession != "" && ch.ownerSession == imSession(l)
}

func (ch Chat) FilePermission() error {
	if ch.Group {
		if ch.fileBlocked {
			return errors.New("当前群聊无法发送文件")
		}
	} else if ch.Peer.FollowStatus != 2 && (ch.ownerUID == "" || ch.Peer.UID != ch.ownerUID) {
		return errors.New("只有双向关注的朋友可以发送文件")
	}
	return nil
}

// A path is reopened only after confirmation. Clipboard images live in memory.
func DMFile(path string, clipboard []byte) (*DMAttachment, error) {
	a := &DMAttachment{path: path, clientID: newIMID()}
	if path == "" {
		a.Name, a.Size, a.Preview = "clipboard.png", int64(len(clipboard)), clipboard
	} else {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, errors.New("无法读取文件")
		}
		a.Name, a.Size, a.info = info.Name(), info.Size(), info
	}
	if a.Size <= 0 {
		return nil, errors.New("不能发送空文件")
	}
	switch strings.ToLower(filepath.Ext(a.Name)) {
	case ".jpg", ".jpeg", ".png", ".gif":
		a.kind = 27
		a.sent.Text = "[图片]"
	case ".mp4":
		a.kind = 30
		a.sent.Text = "[视频]"
	default:
		if a.Size > 10<<20 {
			return nil, errors.New("普通文件不能超过 10 MB")
		}
		a.kind = 150
		a.sent.Text = "[文件] " + a.Name
	}
	return a, nil
}
func (a *DMAttachment) IsImage() bool { return a.kind == 27 }
func (a *DMAttachment) IsVideo() bool { return a.kind == 30 }

// LocalPicture supplies the sent bubble before the server returns rendition URLs.
func (a *DMAttachment) LocalPicture() *DMPicture {
	if !a.IsImage() && !a.IsVideo() {
		return nil
	}
	p := &DMPicture{ID: a.clientID, Video: a.IsVideo(), inline: a.Preview}
	if a.IsImage() && a.path != "" {
		path, original := a.path, a.info
		p.local = func() ([]byte, error) {
			f, err := openDMFile(path, original)
			if err != nil {
				return nil, err
			}
			defer f.Close()
			return io.ReadAll(io.LimitReader(f, original.Size()))
		}
	}
	return p
}

func (c *Client) SendAttachment(ch Chat, a *DMAttachment, progress func(int)) (Message, error) {
	if a == nil || a.clientID == "" || ch.ID == "" || ch.ShortID == 0 || (a.recipient != "" && a.recipient != ch.ID) {
		return Message{}, errors.New("当前会话暂不支持回复")
	}
	session := c.cookies()
	if !ch.sameLogin(session) {
		return Message{}, ErrNeedLogin
	}
	a.recipient = ch.ID
	if a.kind != 5 {
		if err := ch.FilePermission(); err != nil {
			return Message{}, err
		}
		if len(a.content) == 0 {
			body, err := c.uploadDM(session, ch.ownerUID, a, progress)
			if err != nil {
				return Message{}, err
			}
			a.content = body
		}
	}
	return c.sendIM(ch, a.kind, a.content, a.sent, a.clientID)
}

const imUploadConfigPath = "/aweme/v1/web/im/upload/config/v2"

type vodSpace struct {
	Name    string `json:"space_name"`
	Access  string `json:"access_key_id"`
	Secret  string `json:"secret_access_key"`
	Session string `json:"session_token"`
}
type vodResult struct {
	Uri        string
	VideoMeta  struct{ Width, Height flexID }
	Encryption struct {
		Uri, SecretKey, SourceMd5 string
		Extra                     struct {
			Width    flexID `json:"img_width"`
			Height   flexID `json:"img_height"`
			Size     flexID `json:"img_size"`
			Thumb    string `json:"thumb_uri"`
			ThumbMD5 string `json:"thumb_md5"`
			ThumbKey string `json:"thumb_secret"`
		}
	}
}

func openDMFile(path string, original os.FileInfo) (*os.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("无法读取文件")
	}
	info, err := f.Stat()
	if err != nil || !os.SameFile(original, info) || info.Size() != original.Size() || !info.ModTime().Equal(original.ModTime()) {
		f.Close()
		return nil, errors.New("文件已更改，请重新选择")
	}
	return f, nil
}

func (c *Client) uploadDM(session login, uid string, a *DMAttachment, progress func(int)) ([]byte, error) {
	if uid == "" {
		return nil, ErrNeedLogin
	}
	var src io.Reader = bytes.NewReader(a.Preview)
	if a.path != "" {
		f, err := openDMFile(a.path, a.info)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		src = f
	}
	var cfg struct {
		status
		Image  vodSpace `json:"public_image_config"`
		Inner  vodSpace `json:"inner_image_config"`
		Object vodSpace `json:"public_file_config"`
	}
	raw, err := c.callWithLogin(session, "GET", imUploadConfigPath, "", "")
	if errors.Is(err, ErrVerify) || errors.Is(err, ErrVerifyPassport) {
		return nil, err
	}
	if err != nil || json.Unmarshal(raw, &cfg) != nil {
		return nil, errors.New("抖音未返回附件上传授权")
	}
	if cfg.Code == 8 {
		return nil, ErrNeedLogin
	}
	if cfg.Code != 0 {
		return nil, errors.New("抖音未返回附件上传授权")
	}
	space, typ := cfg.Image, "image"
	var cover string
	hash := md5.New()
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(a.Name), "."))
	policy := map[string]string{"policy-set": "check,thumb,medium,large"}
	config := map[string]string{"copies": "cipher_v2"}
	switch a.kind {
	case 150:
		space, typ = cfg.Object, "object"
		src = io.TeeReader(src, hash)
	case 30:
		if len(a.Preview) == 0 {
			return nil, errors.New("无法读取视频封面")
		}
		inner := space
		inner.Name = cfg.Inner.Name
		thumb, err := c.vodUpload(uid, inner, "image", bytes.NewReader(a.Preview), int64(len(a.Preview)), []any{}, nil)
		if err != nil {
			return nil, err
		}
		if thumb.Uri == "" {
			return nil, errors.New("视频封面上传失败")
		}
		cover = thumb.Uri
		typ = "video"
		config["aes_chunk_size"] = "524288"
		policy["policy-set"] = "medium"
	case 27:
		if ext == "gif" {
			policy = map[string]string{"policy-set": "still", "still-width": "480", "still-height": "480"}
		}
	}
	functions := []any{}
	if typ != "object" {
		functions = append(functions, map[string]any{"name": "Encryption", "input": map[string]any{"Config": config, "PolicyParams": policy}})
	}
	res, err := c.vodUpload(uid, space, typ, src, a.Size, functions, progress)
	if err != nil {
		return nil, err
	}
	enc := res.Encryption
	extra := enc.Extra
	incomplete := errors.New("附件上传结果不完整")
	if enc.Uri == "" || enc.SecretKey == "" {
		return nil, incomplete
	}
	if typ == "object" {
		return json.Marshal(map[string]any{"aweType": 15001, "name": a.Name, "format": ext, "data_size": a.Size, "md5": fmt.Sprintf("%x", hash.Sum(nil)), "uri": enc.Uri, "skey": enc.SecretKey})
	}
	if enc.SourceMd5 == "" {
		return nil, incomplete
	}
	number := func(n flexID) int64 { v, _ := strconv.ParseInt(string(n), 10, 64); return v }
	if typ == "video" {
		if extra.Thumb == "" || extra.ThumbKey == "" || extra.ThumbMD5 == "" {
			return nil, incomplete
		}
		return json.Marshal(map[string]any{"video": map[string]string{"tkey": enc.Uri, "skey": enc.SecretKey, "md5": enc.SourceMd5}, "poster": map[string]string{"oid": extra.Thumb, "skey": extra.ThumbKey, "md5": extra.ThumbMD5}, "width": number(res.VideoMeta.Width), "height": number(res.VideoMeta.Height), "check_pics": []string{cover}})
	}
	awe := 2702
	if ext == "gif" {
		awe = 2703
	}
	return json.Marshal(map[string]any{"aweType": awe, "resource_url": map[string]any{"oid": enc.Uri, "skey": enc.SecretKey, "md5": enc.SourceMd5, "data_size": number(extra.Size)}, "cover_width": number(extra.Width), "cover_height": number(extra.Height), "md5": enc.SourceMd5, "from_gallery": 1, "check_pics": []string{}})
}

// Keep upload credentials and server diagnostics out of UI errors.
func vodRequest(client *http.Client, req *http.Request, out any) error {
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("附件上传请求失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("附件上传失败（HTTP %d）", resp.StatusCode)
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(out) != nil {
		return errors.New("附件上传响应无效")
	}
	return nil
}

func (c *Client) vodUpload(uid string, space vodSpace, typ string, src io.Reader, size int64, functions []any, progress func(int)) (vodResult, error) {
	var empty vodResult
	if space.Name == "" || space.Access == "" || space.Secret == "" || space.Session == "" {
		return empty, errors.New("抖音未返回附件上传授权")
	}
	client := &http.Client{Transport: c.http.Transport, Timeout: 90 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	gateway := func(action string, body map[string]any, out any) error {
		query := map[string]string{"Action": action, "Version": "2020-11-19", "SpaceName": space.Name}
		method := http.MethodGet
		var data []byte
		if body == nil {
			query["FileType"], query["FileSize"], query["IsInner"], query["NeedFallback"], query["s"] = typ, strconv.FormatInt(size, 10), "1", "true", randomNonce()
			if typ == "object" {
				query["OpenGcmEnc"] = "true"
			}
		} else {
			method = http.MethodPost
			data, _ = json.Marshal(body)
		}
		req, err := signedUploadRequest("https://vod.bytedanceapi.com", "vod", method, query, data, commentUploadAuth{AccessKey: space.Access, SecretKey: space.Secret, SessionToken: space.Session}, c.now())
		if err != nil {
			return err
		}
		return vodRequest(client, req, out)
	}
	var apply struct {
		Result struct {
			SDKParam struct {
				Mode flexID `json:"server_gcm_encryption_mode"`
			}
			InnerUploadAddress struct {
				AdvanceOption struct{ EncryptionKey string }
				UploadNodes   []struct {
					UploadHost, SessionKey string
					UploadHeader           map[string]string
					StoreInfos             []struct{ Auth, StoreUri, UploadID string }
				}
			}
		}
	}
	if err := gateway("ApplyUploadInner", nil, &apply); err != nil {
		return empty, err
	}
	addr := apply.Result.InnerUploadAddress
	invalid := errors.New("抖音未返回可用的上传地址")
	if len(addr.UploadNodes) == 0 || len(addr.UploadNodes[0].StoreInfos) == 0 {
		return empty, invalid
	}
	node := addr.UploadNodes[0]
	store := node.StoreInfos[0]
	if node.SessionKey == "" || node.UploadHost == "" || strings.ContainsAny(node.UploadHost, "/@?#") || store.Auth == "" || store.StoreUri == "" {
		return empty, invalid
	}
	dest := url.URL{Scheme: "https", Host: node.UploadHost, Path: "/upload/v1/" + store.StoreUri}
	commit := map[string]any{"SessionKey": node.SessionKey, "Functions": functions}
	headers := http.Header{}
	for k, v := range node.UploadHeader {
		headers.Set(k, v)
	}
	headers.Set("Authorization", store.Auth)
	headers.Set("X-Storage-U", uid)
	if typ == "object" {
		mode, key := string(apply.Result.SDKParam.Mode), addr.AdvanceOption.EncryptionKey
		if mode == "" || mode == "0" || key == "" {
			return empty, errors.New("抖音未返回文件加密参数")
		}
		headers.Set("X-Upload-Server-Gcm-Encryption-Mode", mode)
		headers.Set("X-Upload-Server-Gcm-Encryption-Key", key)
		commit["EncryptionMode"], commit["EncryptionKey"] = mode, key
	}
	if err := sendVodParts(client, dest, headers, store.UploadID, src, size, progress); err != nil {
		return empty, err
	}
	var response struct{ Result struct{ Results []vodResult } }
	if err := gateway("CommitUploadInner", commit, &response); err != nil {
		return empty, err
	}
	if len(response.Result.Results) == 0 {
		return empty, errors.New("附件上传未完成")
	}
	return response.Result.Results[0], nil
}

func sendVodParts(client *http.Client, dest url.URL, headers http.Header, id string, src io.Reader, size int64, progress func(int)) error {
	chunk := int64(5 << 20)
	if size > 200<<20 {
		chunk = 10 << 20
	}
	multi := size > chunk
	failed := errors.New("附件数据上传失败")
	post := func(query string, data []byte, crc string) error {
		dest.RawQuery = query
		req, err := http.NewRequest(http.MethodPost, dest.String(), bytes.NewReader(data))
		if err != nil {
			return failed
		}
		req.Header = headers.Clone()
		finish := strings.HasPrefix(query, "uploadmode=part&phase=finish&")
		if multi && !finish {
			req.Header.Del("X-Upload-Server-Gcm-Encryption-Mode")
			req.Header.Del("X-Upload-Server-Gcm-Encryption-Key")
		}
		req.Header.Set("Content-Type", "application/octet-stream")
		if crc != "" {
			req.Header.Set("Content-CRC32", crc)
		}
		var reply struct {
			Code int
			Data struct {
				UploadID string
				Key      string
				CRC32    flexID
			}
		}
		if err := vodRequest(client, req, &reply); err != nil {
			return err
		}
		if reply.Code != 2000 || finish && reply.Data.Key == "" {
			return failed
		}
		if crc != "" && reply.Data.CRC32 != "" && !strings.EqualFold(string(reply.Data.CRC32), crc) {
			return failed
		}
		if id == "" {
			id = reply.Data.UploadID
		}
		return nil
	}
	if multi && id == "" {
		if err := post("uploadmode=part&phase=init", nil, ""); err != nil {
			return err
		}
		if id == "" {
			return failed
		}
	}
	var parts []string
	buf := make([]byte, min(size, chunk))
	for done := int64(0); done < size; {
		part := buf[:min(int64(len(buf)), size-done)]
		if _, err := io.ReadFull(src, part); err != nil {
			return errors.New("无法读取文件")
		}
		crc := fmt.Sprintf("%08x", crc32.ChecksumIEEE(part))
		q := ""
		if multi {
			n := strconv.Itoa(len(parts) + 1)
			q = "uploadid=" + url.QueryEscape(id) + "&part_number=" + n + "&phase=transfer"
			parts = append(parts, n+":"+crc)
		}
		if err := post(q, part, crc); err != nil {
			return err
		}
		done += int64(len(part))
		if progress != nil {
			progress(int(95 * done / size))
		}
	}
	if multi {
		return post("uploadmode=part&phase=finish&uploadid="+url.QueryEscape(id), []byte(strings.Join(parts, ",")), "")
	}
	return nil
}
