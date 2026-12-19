package hg

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/beilunyang/openhongguo/sdk"
)

// Local playback bypasses the SDK's automatic guest renewal. Playback and
// manual resets are serialized on the client, including this cooldown.
type playbackRecovery struct {
	cooldownUntil time.Time
}

func (c *Client) recoverPlaybackDevice(ctx context.Context, sc *sdk.Client, gw *PlaybackGatewayError) bool {
	if !gw.allEmpty || len(gw.Attempts) == 0 || ctx.Err() != nil {
		return false
	}
	for _, a := range gw.Attempts {
		if a.HTTPStatus != http.StatusOK || a.BodyLen != 0 {
			return false
		}
	}
	c.mu.RLock()
	current, store := c.sdk, c.profiles
	c.mu.RUnlock()
	if current != sc {
		return false
	}
	old, err := store.Load(ctx)
	if err != nil || old == nil || old.DeviceID == "" || old.InstallID == "" {
		return false
	}
	if old.DeviceID != gw.deviceID {
		// Another SDK call already renewed this guest.
		return true
	}
	if time.Now().Before(c.recovery.cooldownUntil) || ctx.Err() != nil {
		return false
	}
	defer func() { c.recovery.cooldownUntil = time.Now().Add(30 * time.Second) }()
	if err := sc.ResetDevice(ctx); err != nil {
		// ResetDevice clears the profile before registering. Keep the previous
		// guest usable for browsing and avoid another registration on every retry.
		cleanup := context.WithoutCancel(ctx)
		p, err := store.Load(cleanup)
		if errors.Is(err, sdk.ErrProfileNotFound) || (err == nil && (p == nil || p.DeviceID == "" || p.InstallID == "")) {
			_ = store.Save(cleanup, old)
		}
		return false
	}
	return ctx.Err() == nil && c.sdkClient() == sc
}
