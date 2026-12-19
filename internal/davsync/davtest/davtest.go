// Package davtest is an in-memory WebDAV server for tests: one account,
// me / dav-pass, its folders and files in maps.
package davtest

import (
	"io"
	"net/http"
	"path"
	"sync"
)

const (
	User     = "me"
	Password = "dav-pass"
)

// Server answers PROPFIND, MKCOL, PUT, GET and DELETE as a WebDAV folder
// does: a PUT into a missing folder is 409, a missing file 404, a wrong
// account 401.
type Server struct {
	mu    sync.Mutex
	dirs  map[string]bool
	files map[string][]byte
}

// New is a server holding the folders dirs, as /dav/.
func New(dirs ...string) *Server {
	s := &Server{dirs: map[string]bool{}, files: map[string][]byte{}}
	for _, d := range dirs {
		s.dirs[d] = true
	}
	return s
}

// File is the file at p and whether there is one.
func (s *Server) File(p string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.files[p]
	return b, ok
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u, p, ok := r.BasicAuth(); !ok || u != User || p != Password {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch r.Method {
	case "PROPFIND":
		if !s.dirs[r.URL.Path] {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusMultiStatus)
	case "MKCOL":
		if s.dirs[r.URL.Path] {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		s.dirs[r.URL.Path] = true
		w.WriteHeader(http.StatusCreated)
	case http.MethodPut:
		if !s.dirs[path.Dir(r.URL.Path)+"/"] {
			w.WriteHeader(http.StatusConflict)
			return
		}
		s.files[r.URL.Path], _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusCreated)
	case http.MethodGet:
		b, ok := s.files[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Write(b)
	case http.MethodDelete:
		delete(s.files, r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}
