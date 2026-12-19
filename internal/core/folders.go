package core

import (
	"context"
	"net/http"
	"strings"
)

// CollectFolder is a folder a video can be collected into, such as one of
// YouTube's playlists. Contains tells whether it holds the video it was
// listed for.
type CollectFolder struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Private  bool   `json:"private"`
	Contains bool   `json:"contains"`
}

// CollectFolderCreate is POST /api/v1/modes/{mode}/folders: a new folder,
// holding the video ID when one is given.
type CollectFolderCreate struct {
	Title   string `json:"title"`
	Private bool   `json:"private"`
	ID      string `json:"id,omitempty"`
}

// folderCollector is a mode whose collect goes to a folder the user picks:
// it lists them for a video (GET /modes/{mode}/folders?id=) and makes new
// ones (POST /modes/{mode}/folders). An Interaction "collect" naming
// FolderID puts the video in or takes it out of that folder.
type folderCollector interface {
	CollectFolders(ctx context.Context, id string) ([]CollectFolder, error)
	CreateCollectFolder(ctx context.Context, req CollectFolderCreate) (CollectFolder, error)
}

func (c *Core) collectFolders(r *http.Request) (any, error) {
	_, a, err := c.pathMode(r)
	if err != nil {
		return nil, err
	}
	fc, ok := a.(folderCollector)
	if !ok {
		return nil, ErrUnsupported("当前模式没有收藏夹")
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		return nil, errBadRequest("缺少 id")
	}
	fs, err := fc.CollectFolders(r.Context(), id)
	if err != nil {
		return nil, err
	}
	return map[string]any{"folders": fs}, nil
}

func (c *Core) createCollectFolder(r *http.Request) (any, error) {
	_, a, err := c.pathMode(r)
	if err != nil {
		return nil, err
	}
	fc, ok := a.(folderCollector)
	if !ok {
		return nil, ErrUnsupported("当前模式没有收藏夹")
	}
	var req CollectFolderCreate
	if err := decodeBody(r, &req); err != nil {
		return nil, err
	}
	req.Title, req.ID = strings.TrimSpace(req.Title), strings.TrimSpace(req.ID)
	if req.Title == "" {
		return nil, errBadRequest("缺少收藏夹名称")
	}
	return fc.CreateCollectFolder(r.Context(), req)
}
