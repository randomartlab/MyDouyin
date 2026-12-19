//go:build ios

package media

// iOS plays the loopback proxy through AVPlayer, the same HLS/fMP4 engine as
// macOS (live_darwin.go), so a live FLV's first playlist starts at the newest
// keyframe of the CDN's GOP cache with 2 s after it and holds 2 s before
// responding. Android's 0 ms hold in platform_other.go can emit a single
// 400 ms fragment when the CDN sends a short GOP cache, stalling AVPlayer
// right after the first frame.
const (
	fragStartBack = 2000 // ms
	fragStartHold = 2000 // ms
)

// SupportsHEVCHardware reports true: every iOS 17+ device and simulator decodes
// hvc1 HEVC natively in VideoToolbox / AVFoundation.
func SupportsHEVCHardware() bool { return true }

// SupportsAV1Hardware reports false: only A17 Pro+ devices have hardware AV1
// decode; keeping H.264/HEVC avoids software AV1 decode stalls on older iPhones.
func SupportsAV1Hardware() bool { return false }
