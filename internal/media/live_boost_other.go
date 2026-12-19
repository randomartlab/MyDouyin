//go:build !darwin || ios

package media

// boostLive leaves the sound as it is: these players take a volume over 1
// themselves (live_boost_darwin.go).
func boostLive(_ *flvPlan, cut liveCutter) (liveCutter, func()) { return cut, func() {} }
