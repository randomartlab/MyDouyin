package aisub

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// Install is explicit. Merely switching models, testing, or starting playback
// must never fetch weights or start a server. Downloads never use API keys.
func (m LocalModel) Install(ctx context.Context, progress func(done, total int64)) error {
	if !LocalSupported() || localRoot() == "" || m.engine == nil || !filepath.IsLocal(m.Filename) {
		return errors.New("当前环境无法安装本地模型")
	}
	defer probes.Clear()
	if !filepath.IsAbs(m.destination()) {
		return errors.New("请选择有效的模型下载目录")
	}
	var components []*localEngine
	if !m.engine.verified(ctx, m.engine.dir()) {
		components = append(components, m.engine)
	}
	if m.useGPU && !m.gpu().verified(ctx, m.gpu().dir()) {
		components = append(components, m.gpu())
	}
	needModel := m.verifiedPath(ctx) == ""
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var base, total int64
	for _, e := range components {
		total += e.size
	}
	if needModel {
		total += m.Size
	}
	report := func(n int64) {
		if progress != nil {
			progress(base+n, total)
		}
	}
	// Publish weights first. If the optional Vulkan package fails, the
	// verified CPU installation remains usable and a retry skips both.
	if needModel {
		// Both sources must match the same pinned Hugging Face LFS digest.
		file := m.repo + "/resolve/main/" + m.Filename
		tmp, err := downloadFromSources(ctx, systemClient, m.destination(), []string{"https://huggingface.co/" + file, "https://hf-mirror.com/" + file}, m.Size, m.digest, report)
		if err != nil {
			return fmt.Errorf("模型下载失败：%w", err)
		}
		defer os.Remove(tmp)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := os.Rename(tmp, filepath.Join(m.destination(), m.Filename)); err != nil {
			return err
		}
		base += m.Size
	}
	for _, e := range components {
		parent := filepath.Dir(e.dir())
		archive, err := downloadFromSources(ctx, systemClient, parent, []string{e.url, e.assetURL}, e.size, e.digest, report)
		if err != nil {
			return fmt.Errorf("运行组件下载失败：%w", err)
		}
		defer os.Remove(archive)
		if err := e.installArchive(ctx, archive); err != nil {
			return fmt.Errorf("运行组件安装失败：%w", err)
		}
		base += e.size
	}
	return nil
}

func downloadFromSources(ctx context.Context, client *http.Client, dir string, sources []string, size int64, digest string, report func(int64)) (string, error) {
	var failures []error
	for _, source := range sources {
		file, err := downloadLocal(ctx, client, dir, source, size, digest, report)
		if err == nil {
			return file, nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		var diskErr *os.PathError
		if errors.As(err, &diskErr) {
			return "", err
		}
		failures = append(failures, err)
	}
	return "", errors.Join(failures...)
}

func downloadLocal(ctx context.Context, client *http.Client, dir, source string, size int64, digest string, report func(int64)) (string, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/octet-stream")
	resp, err := client.Do(req)
	if err != nil {
		var requestErr *url.Error
		if errors.As(err, &requestErr) {
			return "", fmt.Errorf("无法连接 %s：%w", req.URL.Hostname(), requestErr.Err)
		}
		return "", errors.New("无法连接下载源，请检查网络或代理")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength >= 0 && resp.ContentLength != size {
		return "", errors.New("下载文件大小不符")
	}
	f, err := os.CreateTemp(dir, ".download-*")
	if err != nil {
		return "", err
	}
	keep := false
	defer func() {
		if !keep {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	h := sha256.New()
	out := io.MultiWriter(f, h)
	var n int64
	var last time.Time
	idle := time.AfterFunc(60*time.Second, cancel)
	defer idle.Stop()
	for n <= size {
		written, err := io.CopyN(out, resp.Body, min(256<<10, size+1-n))
		n += written
		idle.Reset(60 * time.Second)
		if time.Since(last) > 150*time.Millisecond || n == size {
			report(min(n, size))
			last = time.Now()
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if n != size || fmt.Sprintf("%x", h.Sum(nil)) != digest {
		return "", errors.New("文件校验失败，请重试")
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	keep = true
	return f.Name(), nil
}

func (e *localEngine) installArchive(ctx context.Context, archive string) error {
	z, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer z.Close()
	stage, err := os.MkdirTemp(filepath.Dir(e.dir()), ".install-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	for _, entry := range z.File {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e == &whisperGPU && path.Dir(entry.Name) != "build/win-x64" {
			continue
		}
		name := path.Base(entry.Name)
		if !filepath.IsLocal(name) || name != filepath.Base(name) || !entry.Mode().IsRegular() {
			continue
		}
		if name != e.exe && (!strings.HasSuffix(name, ".dll") || name == "SDL2.dll" || name == "ggml-rpc.dll" || name == "mtmd.dll") {
			continue
		}
		if err := extractComponent(entry, filepath.Join(stage, name)); err != nil {
			return err
		}
	}
	if !e.verified(ctx, stage) {
		return errors.New("运行组件校验失败")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	old := stage + ".old"
	err = os.Rename(e.dir(), old)
	if errors.Is(err, os.ErrNotExist) {
		return os.Rename(stage, e.dir())
	}
	if err != nil {
		return err
	}
	if err = os.Rename(stage, e.dir()); err != nil {
		_ = os.Rename(old, e.dir())
		return err
	}
	return os.RemoveAll(old)
}

func extractComponent(entry *zip.File, dst string) error {
	r, err := entry.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}
