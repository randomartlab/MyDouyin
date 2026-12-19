//go:build (darwin && !ios) || windows

package media

import "testing"

func requireSubtitleDecoder(t *testing.T) { t.Helper() }
