import { api, back, button, el, image, toast } from './ui.js'
import { danmakuButton, mountMedia } from './media.js'
import { openBook } from './reader.js'
import { keepPrefs, loadPrefs, nextEpisode, onEnded, savePrefs, speeds } from './playback.js'

export async function openItem(root, item, signal) {
  const { source, id, extra } = item
  const title = el('h1', {}, item.title || '正在打开…')
  const heading = el('div', { class: 'row play-heading' }, button('返回', back), title)
  root.replaceChildren(heading, el('p', { class: 'muted' }, '正在加载详情…'))
  const query = new URLSearchParams({ id, siteKey: extra?.siteKey || '', extra: JSON.stringify(extra || {}) })
  let detail
  try {
    detail = await api(`/modes/${encodeURIComponent(source)}/detail?${query}`, { signal })
  } catch (err) {
    if (signal.aborted) return
    if (source === 'fanqie') throw err
    // Some live rooms and short videos can play even when metadata is unavailable.
    detail = { card: item, routes: [] }
    toast(err.message)
  }
  if (signal.aborted) return
  const card = { ...item, ...detail.card, extra: { ...extra, ...detail.card.extra } }
  title.textContent = card.title || item.title || '详情'
  root.replaceChildren(heading)
  if (detail.postBody) {
    const post = detail.postBody
    root.append(el('article', { class: 'reader panel' }, post.blocks.map(block => {
      if (block.kind === 'image') return el('img', { src: image(post.images[block.imageIndex || 0], source), alt: '', loading: 'lazy' })
      const tag = { heading: 'h2', quote: 'blockquote' }[block.kind] || 'p'
      return el(tag, {}, block.runs?.map(run => run.text))
    })))
    return
  }
  const summary = el('details', { class: 'play-info' }, el('summary', {}, '简介'),
    el('p', { class: 'muted' }, [card.author, detail.year, detail.area, ...(detail.tags || [])].filter(Boolean).join(' · ')),
    el('p', {}, detail.description || card.subtitle || '暂无简介'))
  if (source === 'fanqie') {
    root.append(el('div', { class: 'row' }, interactionButtons(card, detail, signal), summary))
    return openBook(root, detail, signal)
  }

  const stage = el('div', { class: 'play-stage' })
  const options = el('div', { class: 'row play-options' })
  const choices = el('aside', { class: 'play-choices panel' })
  const actions = el('div', { class: 'row play-actions' })
  const comments = el('section', { class: 'comments' })
  root.append(el('div', { class: 'play-layout' }, el('div', { class: 'play-main' }, stage, options, actions), choices), summary, comments)
  const route = detail.routes?.find(r => r.id === detail.resumeRouteId) || detail.routes?.[0]
  const index = detail.resumeRouteId ? detail.resumeEpisodeIndex : Math.max(0, (item.episode || 1) - 1)
  const episode = route?.episodes?.find(ep => ep.index === index)
  let request = { source, id: card.id, extra: card.extra, routeId: route?.id, episodeIndex: index, episodeId: episode?.id }
  let current
  signal.addEventListener('abort', () => current?.abort(), { once: true })

  async function play(patch, resumeAt) {
    current?.abort()
    current = new AbortController()
    const { signal } = current
    request = { ...request, ...patch }
    options.replaceChildren()
    actions.replaceChildren()
    comments.replaceChildren()
    stage.replaceChildren(el('p', {}, '正在获取播放地址…'))
    let session
    try {
      session = await api('/play', { method: 'POST', body: request, signal })
    } catch (err) {
      if (signal.aborted) return
      stage.replaceChildren(el('p', { role: 'alert' }, err.message), button('重试', () => play({}, resumeAt)))
      return
    }
    const release = () => api('/play/' + encodeURIComponent(session.sessionId), { method: 'DELETE', keepalive: true }).catch(() => {})
    if (signal.aborted) return release()
    const active = session.routes?.find(r => r.active)
    const episodes = session.episodes || []
    const episodeIndex = episodes.length ? session.currentEpisodeIndex : request.episodeIndex
    const ep = episodes.find(e => e.index === episodeIndex)
    request = { ...request, routeId: active?.id || request.routeId, episodeIndex, episodeId: ep?.id || request.episodeId }
    title.textContent = session.title || card.title
    // Read the final position before tearing down the player resets currentTime.
    const video = el('video', { controls: true, playsinline: true, 'aria-label': session.title || '播放器' })
    stage.classList.toggle('vertical', session.isVertical || card.isVertical)
    if (!session.isLive) trackProgress(video, session, card, episodeIndex, ep, signal)
    signal.addEventListener('abort', release, { once: true })
    keepPrefs(video, signal)
    const media = mountMedia(stage, video, session, resumeAt ?? session.resumePositionSec, signal)
    const sameTime = patch => play(patch, video.currentTime)
    for (const [key, name, values] of [
      ['quality', '画质', session.qualities], ['audioQuality', '音质', session.audioQualities], ['audioTrack', '音轨', session.audioTracks],
    ]) {
      if (!values?.length) continue
      options.append(selector(name, values, values.find(v => v.active)?.id || request[key], id => sameTime({ [key]: id })))
    }
    if (!session.isLive) {
      const { rate, autoNext } = loadPrefs()
      const speed = selector('倍速', [...new Set([...speeds, rate])].sort((a, b) => a - b).map(id => ({ id, label: id + '×' })), rate, value => {
        savePrefs({ rate: Number(value) })
        video.playbackRate = Number(value)
      })
      video.addEventListener('ratechange', () => { speed.querySelector('select').value = String(video.playbackRate) }, { signal })
      const auto = el('input', { type: 'checkbox', checked: autoNext, onchange: () => savePrefs({ autoNext: auto.checked }) })
      options.append(speed, el('label', { title: '播完自动播放下一集' }, auto, '自动连播'))
      const list = episodes.length ? episodes : detail.routes?.find(r => r.id === request.routeId)?.episodes || []
      onEnded(video, session.durationSec, () => {
        if (!loadPrefs().autoNext) return
        const next = nextEpisode(list, episodeIndex)
        if (next) return play({ episodeIndex: next.index, episodeId: next.id })
        const after = session.nextCard
        if (!after?.id) return
        if (after.id === request.id) return play({ episodeIndex: Math.max(0, (after.episode || 1) - 1), episodeId: '' })
        history.pushState({ item: after, fromApp: true }, '', '#item?' + new URLSearchParams({ mode: after.source, id: after.id }))
        dispatchEvent(new PopStateEvent('popstate', { state: history.state }))
      }, signal)
    }
    const toggle = danmakuButton(media, session.danmaku, signal)
    if (toggle) options.append(toggle)
    options.append(button('重新加载', () => sameTime({})))
    if (session.description) summary.lastChild.textContent = session.description
    const target = { ...session, authorId: session.authorId || card.authorId }
    // For a collection, actions and comments belong to the video being shown.
    if ((source === 'douyin' && ep?.id) || (source === 'bili' && /^(BV|ep)/.test(ep?.id))) target.id = ep.id
    actions.append(el('span', { class: 'muted' }, [session.author, session.subtitle].filter(Boolean).join(' · ')),
      ...interactionButtons(target, session.actions || {}, signal))
    showChoices(session.routes || [], episodes, episodeIndex, sameTime)
    if (!session.isLive) showComments(comments, target, signal)
  }

  function showChoices(routes, episodes, selected, switchRoute) {
    choices.replaceChildren()
    choices.hidden = routes.length <= 1 && episodes.length <= 1
    if (routes.length > 1) {
      choices.append(selector('线路', routes, request.routeId, routeId => {
        const list = routes.find(r => r.id === routeId)?.episodes || detail.routes?.find(r => r.id === routeId)?.episodes
        const ep = list?.find(e => e.index === selected) || list?.[0]
        switchRoute({ routeId, episodeIndex: ep?.index ?? selected, episodeId: ep?.id || '' })
      }))
    }
    if (episodes.length <= 1) return
    const list = el('div', { class: 'episode-list' })
    for (const ep of episodes) {
      const item = button((ep.watched ? '已看 · ' : '') + (ep.title || `第 ${ep.index + 1} 集`),
        () => play({ episodeIndex: ep.index, episodeId: ep.id }))
      if (ep.index === selected) {
        item.className = 'active'
        item.setAttribute('aria-current', 'true')
      }
      list.append(item)
    }
    choices.append(el('h2', {}, `选集 · ${episodes.length}`), list)
    const active = list.querySelector('.active')
    if (active) list.scrollTop = active.offsetTop - list.clientHeight / 2
  }
  showChoices(detail.routes || [], route?.episodes || [], index, patch => play(patch))
  if (source === 'hongguo') return play({})
  return play({}, detail.resumePositionSec || item.progressSec || undefined)
}

function selector(label, values, active, onChange) {
  const select = el('select', { onchange: () => onChange(select.value) },
    values.map(v => el('option', { value: v.id, selected: v.id === active }, v.label || v.name || v.id)))
  return el('label', {}, label, select)
}

function trackProgress(video, session, card, episodeIndex, episode, signal) {
  const { source, id, sessionId } = session
  // Douyin IDs exceed JavaScript's integer precision. Older browsers can resume by episodeIndex.
  let ref = episode?.ref
  if (ref && !Number.isSafeInteger(ref)) {
    ref = /^\d+$/.test(episode.id) && Number(episode.id) === ref ? JSON.rawJSON?.(episode.id) : undefined
  }
  let last = -1
  function report(flush) {
    const positionSec = Math.floor(video.currentTime)
    if (!positionSec || last === positionSec && !flush) return
    last = positionSec
    const durationSec = Number.isFinite(video.duration) ? Math.floor(video.duration) : session.durationSec
    const body = {
      source, id, sessionId, positionSec, durationSec, episodeIndex, ref, finished: video.ended, flush,
      card: {
        source, id, title: session.title || card.title, author: session.author || card.author,
        authorId: session.authorId || card.authorId, cover: session.cover || card.cover,
        subtitle: session.subtitle || card.subtitle, episode: episodeIndex + 1, totalEpisodes: session.episodes?.length,
        durationSec, progressSec: positionSec, isVertical: session.isVertical,
      },
    }
    api('/play/progress', { method: 'POST', body, keepalive: flush }).catch(() => {
      if (!signal.aborted) toast('观看进度保存失败')
    })
  }
  const timer = setInterval(() => report(false), 10000)
  video.addEventListener('pause', () => report(true), { signal })
  if (source === 'hongguo') video.addEventListener('seeked', () => report(true), { signal })
  document.addEventListener('visibilitychange', () => { if (document.hidden) report(true) }, { signal })
  signal.addEventListener('abort', () => {
    clearInterval(timer)
    report(true)
  }, { once: true })
}

function interactionButtons({ source, id, authorId }, actions, signal) {
  const collect = { fanqie: '加入书架', hongguo: '追剧', renren: '追剧' }[source] || '收藏'
  const result = []
  for (const [action, name, can, state] of [
    ['like', '点赞', 'canLike', 'liked'], ['collect', collect, 'canCollect', 'collected'], ['follow', '关注', 'canFollow', 'followed'],
  ]) {
    if (!actions[can]) continue
    const control = button(name, async () => {
      control.disabled = true
      try {
        const body = { source, id, authorId, action, on: !actions[state] }
        const updated = await api('/play/interact', { method: 'POST', body, signal })
        actions[state] = updated[state]
        refresh()
      } catch (err) {
        if (!signal.aborted) toast(err.message)
      } finally {
        control.disabled = false
      }
    })
    function refresh() {
      control.setAttribute('aria-pressed', String(actions[state]))
      control.classList.toggle('active', actions[state])
      control.textContent = actions[state] ? (name === '加入书架' ? '移出书架' : '取消' + name) : name
    }
    refresh()
    result.push(control)
  }
  return result
}

function showComments(root, { source, id, actions }, signal) {
  const endpoint = `/modes/${encodeURIComponent(source)}/comments`
  const messages = el('ol')
  const more = button('查看评论' + (actions?.commentCount ? ` (${actions.commentCount})` : ''), () => load())
  const input = el('textarea', { required: true, rows: 2, 'aria-label': '评论内容', placeholder: '写下你的想法' })
  const submit = el('button', { class: 'primary' }, '发表评论')
  const form = el('form', { hidden: true, onsubmit: post }, input, submit)
  root.replaceChildren(form, messages, more)
  let cursor = ''
  async function load() {
    more.disabled = true
    try {
      const page = await api(endpoint + '?' + new URLSearchParams({ id, cursor }), { signal })
      if (signal.aborted) return
      if (!cursor) {
        messages.replaceChildren()
        form.hidden = !page.canPost
        if (!page.items?.length) messages.append(el('li', { class: 'muted' }, '暂无评论'))
      }
      for (const msg of page.items || []) {
        messages.append(el('li', {}, el('strong', {}, msg.author), el('small', { class: 'muted' }, msg.timeText),
          el('p', {}, msg.text), msg.replies?.map(r => el('blockquote', {}, r.author, ' · ', r.text))))
      }
      cursor = page.nextCursor
      more.hidden = !cursor
      more.textContent = '加载更多评论'
    } catch (err) {
      if (!signal.aborted) toast(err.message)
    } finally {
      more.disabled = false
    }
  }
  async function post(event) {
    event.preventDefault()
    if (!input.value.trim()) return
    submit.disabled = true
    try {
      await api(endpoint, { method: 'POST', body: { id, text: input.value.trim() }, signal })
      input.value = ''
      toast('评论已发送')
      cursor = ''
      await load()
    } catch (err) {
      if (!signal.aborted) toast(err.message)
    } finally {
      submit.disabled = false
    }
  }
}
