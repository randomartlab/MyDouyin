package media

import (
	"errors"
	"strings"
	"sync"
)

// The zero value leaves WinINet using the user's settings.
type loopbackProxyConfig struct {
	server, bypass string
}

func manualLoopbackProxy(server, bypass, pac string, autoDetect bool) loopbackProxyConfig {
	if strings.TrimSpace(server) == "" || pac != "" || autoDetect {
		return loopbackProxyConfig{}
	}
	seen := make(map[string]bool)
	var entries []string
	for _, item := range strings.Fields(strings.ReplaceAll(bypass, ";", " ") + " localhost 127.* [::1] <local>") {
		key := strings.ToLower(item)
		if !seen[key] {
			seen[key] = true
			entries = append(entries, item)
		}
	}
	return loopbackProxyConfig{server, strings.Join(entries, ";")}
}

type loopbackProxyState struct {
	mu        sync.Mutex
	applied   loopbackProxyConfig
	uncertain bool
}

func (s *loopbackProxyState) sync(read func() (loopbackProxyConfig, error), apply func(loopbackProxyConfig) error) error {
	// Concurrent stream registrations must not apply an older snapshot last.
	s.mu.Lock()
	defer s.mu.Unlock()
	want, err := read()
	var off loopbackProxyConfig
	if err != nil {
		want = off
	}
	if !s.uncertain && s.applied == want {
		return err
	}
	applyErr := apply(want)
	if applyErr != nil && want != off {
		// WinINet can fail partway through a list of options. Restore the
		// system defaults and retry the manual settings on the next stream.
		err = applyErr
		want = off
		applyErr = apply(off)
	}
	s.uncertain = applyErr != nil
	if !s.uncertain {
		s.applied = want
	}
	return errors.Join(err, applyErr)
}
