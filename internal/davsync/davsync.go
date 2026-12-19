// Package davsync keeps MyDouyin's backups in a WebDAV folder, as 坚果云,
// Nextcloud, Alist or a NAS serve it: the client the desktop and the phone
// and TV share, and the sealed accounts file they trade (#779).
package davsync

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// ProbeName is the file 测试连接 puts and takes away.
const ProbeName = "mydouyin-test.json"

// ErrNoBackup is a folder holding no backup yet.
var ErrNoBackup = errors.New("云端还没有备份，先在一台电脑上「上传备份」")

// Config is a WebDAV folder and its account. Dir is a folder under URL, as
// home or mydouyin/office, so each device can keep its own backup (#292).
type Config struct {
	URL      string
	Dir      string
	User     string
	Password string
}

// Client talks to the folder of a Config; HTTP nil is http.DefaultClient.
type Client struct {
	Config
	HTTP *http.Client
}

// DirSegments splits a typed folder into its levels: slashes either way,
// spare and leading or trailing ones dropped. It refuses .., which would
// climb out of the address.
func DirSegments(dir string) ([]string, error) {
	var segs []string
	for _, s := range strings.FieldsFunc(strings.TrimSpace(dir), func(r rune) bool { return r == '/' || r == '\\' }) {
		switch s = strings.TrimSpace(s); s {
		case "", ".":
		case "..":
			return nil, errors.New("WebDAV 目录里不能有 ..")
		default:
			segs = append(segs, s)
		}
	}
	return segs, nil
}

// folder is the address's folder and the levels of Dir under it.
func (d Client) folder() (*url.URL, []string, error) {
	raw := strings.TrimSpace(d.URL)
	if raw == "" {
		return nil, nil, errors.New("先填 WebDAV 地址")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, nil, errors.New("WebDAV 地址要以 http:// 或 https:// 开头")
	}
	segs, err := DirSegments(d.Dir)
	if err != nil {
		return nil, nil, err
	}
	if !strings.HasSuffix(u.EscapedPath(), "/") {
		u.Path += "/"
		if u.RawPath != "" {
			u.RawPath += "/"
		}
	}
	// 坚果云's address is its account root, which lists folders but takes
	// no file: a PUT there is 404 ObjectNotFound (#214). A Dir names the
	// folder itself.
	if len(segs) == 0 && strings.EqualFold(u.Hostname(), "dav.jianguoyun.com") && u.EscapedPath() == "/dav/" {
		u.Path, u.RawPath = "/dav/MyDouyin/", ""
	}
	return u, segs, nil
}

// Do sends one request to u, signed in as the folder's account.
func (d Client) Do(ctx context.Context, method string, u *url.URL, body []byte, header http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	if d.User != "" || d.Password != "" {
		req.SetBasicAuth(d.User, d.Password)
	}
	client := d.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	if method != http.MethodGet {
		dav := *client
		dav.CheckRedirect = func(next *http.Request, via []*http.Request) error {
			from := via[0].URL
			if !strings.EqualFold(from.Host, next.URL.Host) || (from.Scheme != next.URL.Scheme && next.URL.Scheme != "https") {
				return errors.New("WebDAV 重定向到其他站点，请直接填写目标文件夹地址")
			}
			if len(via) >= 10 {
				return errors.New("WebDAV 重定向次数过多")
			}
			if next.Response.StatusCode == http.StatusSeeOther {
				return http.ErrUseLastResponse
			}
			// net/http changes DAV methods to GET on 301/302 and drops
			// the body for the rest of the redirect chain.
			next.Method = req.Method
			if next.Body == nil || next.Body == http.NoBody {
				next.Body, _ = req.GetBody()
				next.GetBody, next.ContentLength = req.GetBody, req.ContentLength
			}
			return nil
		}
		client = &dav
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连不上 WebDAV 服务器：%w", err)
	}
	return resp, nil
}

func statusError(op string, code int) error {
	switch code {
	case http.StatusUnauthorized:
		return errors.New("WebDAV 用户名或密码不对")
	case http.StatusForbidden:
		return errors.New("WebDAV 拒绝访问，看看这个账号有没有这个文件夹的权限")
	case http.StatusConflict:
		return errors.New("WebDAV 上一级文件夹不存在，请先在网盘里建好")
	case http.StatusInsufficientStorage:
		return errors.New("WebDAV 空间不够了")
	}
	return fmt.Errorf("WebDAV %s失败（HTTP %d）", op, code)
}

const propfindBody = `<?xml version="1.0" encoding="utf-8"?><d:propfind xmlns:d="DAV:"><d:prop><d:resourcetype/></d:prop></d:propfind>`

// probeFolder returns the collection URL that actually answered PROPFIND.
func (d Client) probeFolder(ctx context.Context, dir *url.URL) (*url.URL, bool, error) {
	resp, err := d.Do(ctx, "PROPFIND", dir, []byte(propfindBody), http.Header{
		"Depth":        {"0"},
		"Content-Type": {"application/xml; charset=utf-8"},
	})
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusMultiStatus:
		return resp.Request.URL, true, nil
	case http.StatusNotFound:
		return resp.Request.URL, false, nil
	case http.StatusOK:
		var dav struct {
			XMLName xml.Name `xml:"DAV: multistatus"`
		}
		if xml.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&dav) == nil {
			return resp.Request.URL, true, nil
		}
		return nil, false, errors.New("服务器没有返回 WebDAV 目录，请填写网盘的 WebDAV 文件夹地址")
	default:
		return nil, false, statusError("连接", resp.StatusCode)
	}
}

// Collection is the folder backups go in: the address's, then each level of
// Dir under where the one above it answered, made when create and missing.
// Without create, a missing level is ErrNoBackup.
func (d Client) Collection(ctx context.Context, create bool) (*url.URL, error) {
	dir, segs, err := d.folder()
	if err != nil {
		return nil, err
	}
	if dir, err = d.level(ctx, dir, create); err != nil {
		return nil, err
	}
	for _, s := range segs {
		if dir, err = d.level(ctx, dir.JoinPath(s+"/"), create); err != nil {
			return nil, err
		}
	}
	return dir, nil
}

func (d Client) level(ctx context.Context, dir *url.URL, create bool) (*url.URL, error) {
	dir, exists, err := d.probeFolder(ctx, dir)
	if err != nil || exists {
		return dir, err
	}
	if !create {
		return nil, ErrNoBackup
	}
	resp, err := d.Do(ctx, "MKCOL", dir, nil, nil)
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusCreated:
		return resp.Request.URL, nil
	case http.StatusMethodNotAllowed: // Another client may have made it after the probe.
		dir, exists, err = d.probeFolder(ctx, dir)
		if err != nil || exists {
			return dir, err
		}
	}
	return nil, statusError("建文件夹", resp.StatusCode)
}

// Put writes data to u.
func (d Client) Put(ctx context.Context, u *url.URL, data []byte) error {
	resp, err := d.Do(ctx, http.MethodPut, u, data, http.Header{"Content-Type": {"application/json"}})
	if err != nil {
		return err
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusNoContent:
		return nil
	case http.StatusNotFound: // the folder is there: it is one that takes no file
		return errors.New("WebDAV 这个文件夹放不进文件，请填它下面的子文件夹，如 …/MyDouyin/")
	}
	return statusError("上传", resp.StatusCode)
}

// Check is 测试连接: the folder answers as WebDAV and takes a file, so an
// upload goes where the test went.
func (d Client) Check(ctx context.Context) error {
	dir, err := d.Collection(ctx, true)
	if err != nil {
		return err
	}
	probe := dir.JoinPath(ProbeName)
	if err := d.Put(ctx, probe, []byte("{}")); err != nil {
		return err
	}
	if resp, err := d.Do(ctx, http.MethodDelete, probe, nil, nil); err == nil {
		resp.Body.Close()
	}
	return nil
}

// GetOptional reads u, at most maxBytes of it; a missing file is not an
// error but false.
func (d Client) GetOptional(ctx context.Context, u *url.URL, maxBytes int64) ([]byte, bool, error) {
	resp, err := d.Do(ctx, http.MethodGet, u, nil, nil)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, false, nil
	default:
		return nil, false, statusError("下载", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, false, fmt.Errorf("下载备份没下完：%w", err)
	}
	if int64(len(b)) > maxBytes {
		return nil, false, fmt.Errorf("云端备份文件过大（超过 %d MiB）", maxBytes>>20)
	}
	return b, true, nil
}
