package tvbox

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// SyncedSubsDir holds, under a profile dir, the configs of another machine's
// local-file subscriptions that came over with its state (#855). A
// subscription URL SyncedSubsDir/<name> is read from there.
const SyncedSubsDir = "synced-subs"

// PortableFile is a file PortableState sends along, its Path relative to the
// profile dir.
type PortableFile struct {
	Path string
	Data []byte
}

// PortableState rewrites stateJSON, the tvbox-state.json of profileDir, for
// another machine. A local-file subscription means nothing there, so its file
// goes along under SyncedSubsDir and its URL points at it. A file that can't
// be read leaves its subscription as it was; stateJSON comes back unchanged
// when no subscription is local.
func PortableState(profileDir string, stateJSON []byte) ([]byte, []PortableFile, error) {
	var st State
	if err := json.Unmarshal(stateJSON, &st); err != nil {
		return nil, nil, fmt.Errorf("tvbox: read state: %w", err)
	}
	var files []PortableFile
	for i, sub := range st.Subscriptions {
		u := strings.TrimSpace(sub.URL)
		if u == "" || isHTTP(u) || IsBuiltinCineFlowURL(u) {
			continue
		}
		p, err := localSourcePath(profileDir, u)
		if err != nil {
			continue
		}
		data, err := readLocalSource(p, maxConfigBytes)
		if err != nil {
			continue
		}
		rel := u
		if !isSyncedSub(u) {
			h := fnv.New64a()
			_, _ = h.Write([]byte(u))
			ext := strings.ToLower(filepath.Ext(p))
			if ext == "" {
				ext = ".json"
			}
			rel = fmt.Sprintf("%s/%016x%s", SyncedSubsDir, h.Sum64(), ext)
		}
		files = append(files, PortableFile{Path: rel, Data: data})
		st.Subscriptions[i].URL = rel
	}
	if len(files) == 0 {
		return stateJSON, nil, nil
	}
	out, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	return out, files, nil
}

// isSyncedSub reports whether src names a file under SyncedSubsDir.
func isSyncedSub(src string) bool {
	clean := path.Clean(src)
	return clean == src && path.Dir(clean) == SyncedSubsDir
}

// localSourcePath is the file a non-http source names: a synced subscription
// under profileDir, or a local path / file:// URL. UNC and network paths are
// refused.
func localSourcePath(profileDir, src string) (string, error) {
	if isSyncedSub(src) && profileDir != "" {
		return filepath.Join(profileDir, filepath.FromSlash(src)), nil
	}
	if isUNCPath(src) {
		return "", fmt.Errorf("tvbox: refusing to open UNC/network path %q", src)
	}
	p := localPath(src)
	if isUNCPath(p) {
		return "", fmt.Errorf("tvbox: refusing to open UNC/network path %q", src)
	}
	return p, nil
}

func readLocalSource(p string, limit int64) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, fmt.Errorf("tvbox: open %s: %w", p, err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("tvbox: %s exceeds %d bytes", p, limit)
	}
	return data, nil
}
