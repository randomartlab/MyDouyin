package fq

import (
	"context"
	"strings"
)

// ExternalSourcePrefix marks a source the app plugs in from outside the
// package (a reader plugin such as MyWXRead, as "plugin-weread"), so the
// MyFanqie reader serves its books like any custom source. Source IDs are
// cache path tokens ([A-Za-z0-9_-]); imported rule sources may not take it.
const ExternalSourcePrefix = "plugin-"

// ExternalSource is a book source the app registers: chapters, the table of
// contents and book metadata come from it, while caching, in-book search and
// local reading progress stay the Service's own.
type ExternalSource interface {
	BookDetail(ctx context.Context, bookID string) (*BookDetail, error)
	Directory(ctx context.Context, bookID string) (*Directory, error)
	Chapter(ctx context.Context, bookID, itemID string) (*ChapterContent, error)
}

// IsExternalSource reports whether sourceID names a registered-from-outside
// source rather than Fanqie or an imported rule source.
func IsExternalSource(sourceID string) bool {
	return strings.HasPrefix(strings.TrimSpace(sourceID), ExternalSourcePrefix)
}

// SetExternalSource registers (or, with nil, removes) the source for id,
// which must carry ExternalSourcePrefix.
func (s *Service) SetExternalSource(id string, src ExternalSource) {
	id = strings.TrimSpace(id)
	if !IsExternalSource(id) {
		return
	}
	s.externalMu.Lock()
	defer s.externalMu.Unlock()
	if src == nil {
		delete(s.external, id)
		return
	}
	if s.external == nil {
		s.external = map[string]ExternalSource{}
	}
	s.external[id] = src
}

func (s *Service) externalSource(id string) (ExternalSource, bool) {
	if !IsExternalSource(id) {
		return nil, false
	}
	s.externalMu.RLock()
	defer s.externalMu.RUnlock()
	src, ok := s.external[strings.TrimSpace(id)]
	if !ok {
		return nil, false
	}
	return src, true
}
