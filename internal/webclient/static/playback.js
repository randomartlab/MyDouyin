// What the player keeps across episodes, rebuilt <video> elements and visits
// (#944, #1079): the speed, the volume and whether it is muted, and whether
// an episode that ends plays the next.
const key = 'player-prefs'
export const speeds = [0.5, 0.75, 1, 1.25, 1.5, 2]

export function loadPrefs(store = localStorage) {
  let saved
  try { saved = JSON.parse(store.getItem(key)) } catch { /* 损坏的设置按默认值处理 */ }
  saved = saved && typeof saved === 'object' ? saved : {}
  const { rate, volume } = saved
  return {
    rate: Number.isFinite(rate) && rate >= 0.25 && rate <= 4 ? rate : 1,
    volume: Number.isFinite(volume) ? Math.min(1, Math.max(0, volume)) : 1,
    muted: saved.muted === true,
    autoNext: saved.autoNext !== false,
  }
}

export function savePrefs(patch, store = localStorage) {
  const prefs = { ...loadPrefs(store), ...patch }
  try { store.setItem(key, JSON.stringify(prefs)) } catch { /* 隐私模式下无法保存时仍可播放 */ }
  return prefs
}

// keepPrefs puts the saved volume and speed on video, again at each step of
// a load (a new src resets the speed to 1 in some browsers), and saves what
// the viewer changes.
export function keepPrefs(video, signal, store = localStorage) {
  const { volume, muted } = loadPrefs(store)
  video.volume = volume
  video.muted = muted
  const restore = () => {
    const { rate } = loadPrefs(store)
    video.defaultPlaybackRate = rate
    if (video.playbackRate !== rate) video.playbackRate = rate
  }
  restore()
  for (const type of ['loadstart', 'loadedmetadata', 'canplay', 'playing']) video.addEventListener(type, restore, { signal })
  video.addEventListener('volumechange', () => savePrefs({ volume: video.volume, muted: video.muted }, store), { signal })
  // A load resets the speed before there is metadata; a change after is the viewer's.
  video.addEventListener('ratechange', () => {
    if (video.readyState >= 1 && video.playbackRate > 0) savePrefs({ rate: video.playbackRate }, store)
  }, { signal })
}

// nextEpisode is the episode after index in episodes, or undefined.
export function nextEpisode(episodes, index) {
  return episodes.filter(ep => ep.index > index).sort((a, b) => a.index - b.index)[0]
}

// onEnded calls next once each time video plays to its end: on ended, or,
// for a stream whose length the browser never learns (the H.264 transcode),
// on a stall within a second of the length core gave.
export function onEnded(video, durationSec, next, signal) {
  let done = false
  const end = () => {
    if (done || signal.aborted) return
    done = true
    next()
  }
  video.addEventListener('play', () => { done = false }, { signal })
  video.addEventListener('ended', end, { signal })
  const stalled = () => {
    const known = Number.isFinite(video.duration) && video.duration > 1
    if (!known && durationSec > 0 && video.currentTime >= durationSec - 1) end()
  }
  for (const type of ['waiting', 'stalled']) video.addEventListener(type, stalled, { signal })
}
