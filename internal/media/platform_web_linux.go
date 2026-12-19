//go:build mydouyin_web && !android

package media

// Browsers decode the proxy's streams. Keep the Linux live window but do
// not probe server hardware or assume a client supports HEVC or AV1.
const (
	fragStartBack = 3000 // ms
	fragStartHold = 0
)

func SupportsHEVCHardware() bool { return false }
func SupportsAV1Hardware() bool  { return false }
