//go:build (darwin && !ios) || windows || (linux && !android && !mydouyin_web)

package media

import "time"

// MKVTracks returns the audio and embedded text subtitle tracks of the active
// MKV loopback proxy route behind l, along with the currently remuxed audio
// track number. Non-MKV streams return nil slices and 0.
func (l *Live) MKVTracks() (audio []AudioTrack, activeAudio uint64, subs []SubtitleTrack) {
	if l == nil {
		return nil, 0, nil
	}
	return MKVTracksForProxy(l.subtitleSource().url)
}

// MKVSubtitleAt returns the active embedded subtitle text for trackNum at at
// from the MKV segments already streamed through the proxy.
func (l *Live) MKVSubtitleAt(trackNum uint64, at time.Duration) string {
	if l == nil {
		return ""
	}
	return MKVSubtitleAtForProxy(l.subtitleSource().url, trackNum, at)
}

// MKVSubtitleCues returns a snapshot of all embedded subtitle cues collected
// so far for trackNum on the active MKV route.
func (l *Live) MKVSubtitleCues(trackNum uint64) []SubtitleCue {
	if l == nil {
		return nil
	}
	return MKVSubtitleCuesForProxy(l.subtitleSource().url, trackNum)
}
