import { api, button, el, image, toast } from './ui.js'

// The full hls.js build handles the alternate audio renditions in core's DASH playlists.
async function attach(media, url, hls, signal, fail) {
  if (!hls && !/\.m3u8(?:$|\?)/i.test(url)) {
    media.src = url
    return
  }
  const native = media.canPlayType('application/vnd.apple.mpegurl')
  if (native && navigator.vendor.includes('Apple')) {
    media.src = url
    return
  }
  const { default: Hls } = await import('./hls.min.mjs')
  if (signal.aborted) return
  if (!Hls.isSupported()) {
    if (!native) throw new Error('当前浏览器无法播放 HLS，请更新浏览器。')
    media.src = url
    return
  }
  const player = new Hls({ enableWorker: false })
  signal.addEventListener('abort', () => player.destroy(), { once: true })
  player.on(Hls.Events.ERROR, (_, error) => {
    if (error.fatal) fail('视频流加载失败，请重试或切换线路、画质。')
  })
  player.loadSource(url)
  player.attachMedia(media)
}

// Hongguo serves only HEVC. Edge and Chrome decode HEVC only where the
// graphics hardware does, even with the HEVC Video Extension installed, and
// otherwise play its sound under the cover with no picture (#944).
const hevc = /^(hvc1|hev1|hevc|h\.?265|bytevc1)\b/i
const hevcMP4 = 'video/mp4; codecs="hvc1.1.6.L93.B0"'

function canDecode(video, codec) {
  return !hevc.test(codec) || video.canPlayType(hevcMP4) !== '' || !!globalThis.MediaSource?.isTypeSupported(hevcMP4)
}

// The gateway's H.264 transcode, from /session: 'auto' when the browser shows
// no HEVC picture, 'force' for every HEVC stream, 'off', or 'no-ffmpeg'.
let transcode = 'off'
export function setTranscode(state) { transcode = state || 'off' }

function noPicture(codec, converted) {
  if (!hevc.test(codec)) return `当前浏览器无法解码这个视频的画面（${codec}），请切换画质或换用其他设备观看。`
  if (converted) return '服务器转成 H.264 后仍没有画面，请换用手机、电视端观看。'
  const base = '当前浏览器无法解码 HEVC（H.265）视频，只能听到声音、看不到画面。Edge 和 Chrome 只用显卡硬件解码 HEVC，装了「HEVC 视频扩展」仍无画面说明显卡或驱动不支持。'
  if (transcode === 'no-ffmpeg') return base + 'NAS 已开启 H.264 转码，但容器里没有 ffmpeg，请改用官方 Web 镜像，或换用手机、电视端观看。'
  return base + '可在 NAS 部署时设置 MYDOUYIN_WEB_TRANSCODE_H264=auto 让服务器转成 H.264，或换用手机、电视端观看。'
}

function playedSec(media) {
  let sec = 0
  for (let i = 0; i < media.played.length; i++) sec += media.played.end(i) - media.played.start(i)
  return sec
}

function syncAudio(video, audio, resume, signal) {
  const align = () => {
    if (Math.abs(audio.currentTime - video.currentTime) > 0.2) audio.currentTime = video.currentTime
  }
  const volume = () => {
    audio.muted = video.muted
    audio.volume = video.volume
  }
  // The audio's own load resets its speed to its default: keep both on the video's.
  const rate = () => { audio.defaultPlaybackRate = audio.playbackRate = video.playbackRate }
  const start = () => {
    if (video.paused || !audio.paused || signal.aborted) return
    rate()
    align()
    audio.play().catch(err => {
      if (err.name === 'AbortError' || signal.aborted) return
      video.pause()
      resume.hidden = false
    })
  }
  volume()
  rate()
  video.addEventListener('volumechange', volume, { signal })
  video.addEventListener('ratechange', rate, { signal })
  video.addEventListener('playing', start, { signal })
  video.addEventListener('timeupdate', () => {
    if (!audio.paused && audio.readyState >= 3) align()
  }, { signal })
  for (const event of ['pause', 'waiting', 'ended', 'seeking']) {
    video.addEventListener(event, () => audio.pause(), { signal })
  }
  video.addEventListener('seeked', () => {
    align()
    if (video.readyState >= 3) start()
  }, { signal })
  // Hold the picture during an audio stall instead of skipping unbuffered sound.
  audio.addEventListener('waiting', () => {
    if (video.paused || audio.paused || audio.seeking) return
    video.pause()
    audio.addEventListener('canplay', () => video.play().catch(() => { resume.hidden = false }), { once: true, signal })
  }, { signal })
}

export function mountMedia(stage, video, session, position, signal) {
  if (session.cover) video.poster = image(session.cover, session.source)
  const layers = el('div', { class: 'bullets', 'aria-hidden': 'true' })
  const audio = session.audioUrl ? el('audio', { preload: 'auto' }) : null
  const error = el('p', { class: 'media-error', role: 'alert' })
  const resume = button('点击播放', () => {
    // Start both elements inside the gesture on browsers that gate each track.
    const started = [video.play()]
    if (audio) started.push(audio.play())
    Promise.all(started).catch(err => {
      if (err.name !== 'AbortError') fail('无法播放，请检查浏览器的音视频播放权限。')
    })
  }, 'primary media-start')
  resume.hidden = true
  stage.replaceChildren(video, layers, resume, error)
  if (audio) {
    stage.append(audio)
    syncAudio(video, audio, resume, signal)
  }
  function fail(message) {
    if (signal.aborted) return
    video.pause()
    audio?.pause()
    resume.hidden = true
    error.textContent = message
  }
  video.onplaying = () => { resume.hidden = true }
  video.addEventListener('loadedmetadata', () => {
    if (position > 0 && !session.isLive && position < video.duration - 1) video.currentTime = position
  }, { once: true, signal })
  for (const sub of session.subtitles || []) {
    video.append(el('track', {
      kind: 'subtitles', label: sub.label || sub.lang || '字幕', srclang: sub.lang || 'und', src: sub.url,
      onerror: () => { if (!signal.aborted) toast('无法加载所选字幕') },
    }))
  }
  const codec = session.videoCodec || ''
  // The transcode always starts at the episode's beginning: ffmpeg's
  // fragmented MP4 restarts its clock at 0 and cannot seek.
  const h264 = hevc.test(codec) && (transcode === 'auto' || transcode === 'force') && session.streamUrl?.startsWith('/media/')
    ? '/transcode?' + new URLSearchParams({ src: session.streamUrl }) : ''
  let streamUrl = session.streamUrl, isHLS = session.streamType === 'hls'
  if (h264 && (transcode === 'force' || !canDecode(video, codec))) {
    streamUrl = h264
    isHLS = false
    position = 0
  } else if (codec && !canDecode(video, codec)) {
    fail(noPicture(codec))
    return { video, layers }
  }
  const stream = new AbortController()
  signal.addEventListener('abort', () => stream.abort(), { once: true })
  if (codec) {
    video.addEventListener('timeupdate', () => {
      if (video.paused || video.videoWidth !== 0 || playedSec(video) < 1) return
      if (!h264 || streamUrl === h264) return fail(noPicture(codec, streamUrl === h264))
      // The browser claimed HEVC but drew nothing: replay the episode in H.264.
      stream.abort()
      streamUrl = h264
      video.src = h264
      video.play().catch(() => { resume.hidden = false })
    }, { signal })
  }
  const tracks = audio ? [video, audio] : [video]
  for (const media of tracks) {
    media.addEventListener('error', () => fail(media === audio ? '独立音轨加载失败，请切换音质。' : '此媒体无法播放，请切换画质或兼容线路。'), { signal })
  }
  const loading = [attach(video, streamUrl, isHLS, stream.signal, fail)]
  if (audio) loading.push(attach(audio, session.audioUrl, false, signal, fail))
  Promise.all(loading).then(() => {
    if (!signal.aborted) return video.play()
  }).catch(err => {
    if (err.name === 'NotAllowedError') resume.hidden = false
    else if (err.name !== 'AbortError') fail(err.message)
  })
  signal.addEventListener('abort', () => {
    for (const media of tracks) {
      media.pause()
      media.removeAttribute('src')
      media.load()
    }
  }, { once: true })
  return { video, layers }
}

export function danmakuButton({ video, layers }, info, signal) {
  if (!info?.supported) return null
  let control, lane = 0
  function render(item) {
    if (!item.text || layers.childElementCount >= 24) return
    const bullet = el('span', {}, item.text)
    bullet.style.top = `${(lane++ % 7) * 11}%`
    if (/^#[0-9a-f]{6}$/i.test(item.color)) bullet.style.color = item.color
    layers.append(bullet)
    setTimeout(() => bullet.remove(), 7100)
  }
  function stop() {
    control?.abort()
    control = null
    layers.replaceChildren()
    toggle.setAttribute('aria-pressed', 'false')
    toggle.classList.remove('active')
  }
  function start() {
    control = new AbortController()
    const { signal } = control
    toggle.setAttribute('aria-pressed', 'true')
    toggle.classList.add('active')
    function failed() {
      if (signal.aborted) return
      stop()
      toast('弹幕暂不可用，点击弹幕可重试。')
    }
    if (info.mode === 'live') {
      const url = new URL(info.wsEndpoint, location.href)
      if (url.host !== location.host || url.pathname !== '/api/v1/danmaku/ws') return failed()
      url.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:'
      const socket = new WebSocket(url)
      socket.onmessage = event => {
        if (!signal.aborted && !video.paused) render(JSON.parse(event.data))
      }
      socket.onclose = failed
      signal.addEventListener('abort', () => socket.close(), { once: true })
      return
    }
    let segment = -1, queue = [], index = 0
    async function tick() {
      const now = video.currentTime, seg = Math.floor(now / 360)
      if (segment !== seg) {
        segment = seg
        queue = []
        const url = new URL(info.endpoint, location.href)
        if (url.pathname !== '/api/v1/danmaku') return failed()
        url.searchParams.set('seg', seg)
        try {
          const data = await api('/danmaku' + url.search, { signal })
          if (signal.aborted || segment !== seg) return
          queue = (data.items || []).sort((a, b) => a.timeSec - b.timeSec)
          index = 0
        } catch { return failed() }
      }
      if (video.paused) return
      while (index < queue.length && queue[index].timeSec <= now) {
        const item = queue[index++]
        if (item.timeSec >= now - 1) render(item)
      }
    }
    video.addEventListener('seeking', () => { index = 0; layers.replaceChildren() }, { signal })
    video.addEventListener('timeupdate', tick, { signal })
    tick()
  }
  const toggle = button('弹幕', () => control ? stop() : start())
  toggle.setAttribute('aria-pressed', 'false')
  signal.addEventListener('abort', stop, { once: true })
  return toggle
}
