package app

import (
	"log"
	"time"

	"douyin/internal/media"
)

func init() {
	shutdownPlayback = func() {
		if !media.ShutdownPlayback(2 * time.Second) {
			log.Print("media: timed out waiting for playback shutdown")
		}
	}
}
