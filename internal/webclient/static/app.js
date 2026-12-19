import {api, back, button, el, explain, image, toast} from './ui.js'
import {setTranscode} from './media.js'
import {openItem} from './player.js'
import {accounts, settings} from './settings.js'

const platforms = document.querySelector('#platforms')
const scope = document.querySelector('#scope')
const query = document.querySelector('#query')
const suggest = document.querySelector('#suggest')
const modes = new Map()
const params = data => new URLSearchParams(data).toString()
const feedLink = (mode, channel = '', filter = {}) => '#feed?' + params({mode, channel, filter: params(filter)})
const label = mode => modes.get(mode)?.label || mode
let page, previous

const preferences = document.documentElement.dataset
preferences.theme = localStorage.theme || (matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light')
document.querySelector('#theme').onclick = () => {
  localStorage.theme = preferences.theme = preferences.theme === 'dark' ? 'light' : 'dark'
}

let suggestTimer, suggestRequest
function suggestions() {
  clearTimeout(suggestTimer)
  suggestRequest?.abort()
  suggest.replaceChildren()
  suggestTimer = setTimeout(async () => {
    suggestRequest = new AbortController()
    const q = query.value.trim()
    try {
      const result = await api('/search/suggest?' + params({mode: scope.value, q}), {signal: suggestRequest.signal})
      const options = q ? result.suggestions : [...result.recent, ...result.hot]
      suggest.replaceChildren(...[...new Set(options)].slice(0, 12).map(value => el('option', {value})))
    } catch { /* 搜索建议不可用时仍允许直接搜索 */ }
  }, 250)
}
query.oninput = query.onfocus = scope.onchange = suggestions
document.querySelector('#search').onsubmit = event => {
  event.preventDefault()
  const q = query.value.trim()
  if (!q) return
  query.blur()
  location.hash = 'search?' + params({mode: scope.value, q})
}

function status(text) {
  return el('p', {class: 'muted status', role: 'status'}, text)
}

function failure(error) {
  return el('div', {class: 'panel problem', role: 'alert'}, el('p', {}, error.message),
    el('div', {class: 'row'}, button('重试', () => render(), 'primary'),
      el('a', {href: '#accounts'}, '管理账号'), el('a', {href: '#settings'}, '打开设置')))
}

function duration(sec) {
  return Math.floor(sec / 60) + ':' + String(sec % 60).padStart(2, '0')
}

function card(item, remove) {
  const {source, id, title, cover, extra, progressSec, durationSec} = item
  let href = '#item?' + params({mode: source, id})
  if (extra?.kind === 'user' || /^(user|author):/.test(id)) {
    href = feedLink(source, 'author:' + (item.authorId || id.slice(id.indexOf(':') + 1)))
  } else if (source === 'tvbox' && extra?.folder) {
    href = feedLink(source, 'library', {site: extra.siteKey, folder: extra.vodId})
  } else if (source === 'tvbox' && extra?.isDir) {
    href = '#disk?' + params({mode: source, sourceId: extra.sourceId, path: extra.path || ''})
  }
  const caption = item.isLive ? (item.badge || '直播') : item.badge || (durationSec > 0 ? duration(durationSec) : item.score)
  const vertical = ['2:3', '3:4', '9:16'].includes(item.aspect)
  const media = el('div', {class: 'cover' + (vertical ? ' portrait' : '')},
    el('span', {class: 'placeholder'}, extra?.isDir ? '文件夹' : label(source)),
    cover && el('img', {src: image(cover, source), loading: 'lazy', alt: '', onerror: e => e.target.remove()}),
    caption && el('span', {class: item.isLive ? 'badge live' : 'badge'}, caption),
    progressSec > 0 && durationSec > 0 && el('progress', {value: progressSec, max: durationSec, 'aria-label': '播放进度'}))
  const link = el('a', {href, title, onclick(event) {
    if (!href.startsWith('#item?') || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return
    event.preventDefault()
    history.pushState({item, fromApp: true}, '', href)
    render()
  }}, media, el('strong', {}, title || item.author || id))
  const meta = remove ? [label(source), progressSec > 0 ? `已看 ${duration(progressSec)}` : item.subtitle,
    item.watchedAt && new Date(item.watchedAt).toLocaleDateString()] : [item.author, item.subtitle]
  return el('article', {class: 'tile'}, link, el('div', {class: 'meta'},
    el('span', {}, [...new Set(meta.filter(Boolean))].join(' · ')), remove && button('删除', remove)))
}

function grid(items) {
  const portrait = items.every(i => ['2:3', '3:4', '9:16'].includes(i.aspect))
  return el('div', {class: portrait ? 'tiles books' : 'tiles'}, items.map(i => card(i)))
}

function moreButton(root, load, signal) {
  const more = button('加载更多', async () => {
    more.disabled = true
    try {
      await load()
      more.remove()
    } catch (err) {
      if (!signal.aborted) toast(err.message)
      more.disabled = false
    }
  }, 'more')
  root.append(more)
}

function filters(groups, mode, channel, current) {
  const row = el('div', {class: 'row filters'})
  for (const group of groups) {
    if (!group.options?.length) continue
    const select = el('select', {'aria-label': group.label}, group.options.map(o =>
      el('option', {value: o.value, selected: current[group.key] === o.value}, o.label)))
    select.onchange = () => {
      const next = {...current, [group.key]: select.value}
      if (group.key === 'site') location.hash = feedLink(mode, channel, {site: select.value})
      else if (group.key === 'type') location.hash = feedLink(mode, channel, {site: next.site || '', type: select.value})
      else location.hash = feedLink(mode, channel, next)
    }
    row.append(el('label', {}, group.label, select))
  }
  return row
}

async function discover(root, mode, args, signal) {
  localStorage.platform = mode
  const path = '/modes/' + encodeURIComponent(mode)
  root.append(el('div', {class: 'heading row'}, el('h1', {}, label(mode)),
    button('刷新', () => render(), 'refresh')))
  const {channels} = await api(path + '/channels', {signal})
  const channel = args.get('channel') || channels?.[0]?.id
  if (!channel) return root.append(status('暂无频道，请尝试搜索'))
  const filter = args.get('filter') || ''
  root.append(el('nav', {class: 'tabs', 'aria-label': '频道'}, channels.map(ch =>
    el('a', {href: ch.kind === 'sources' ? '#settings' : feedLink(mode, ch.id), class: ch.id === channel ? 'active' : ''}, ch.title))))
  const loading = status('正在加载…')
  root.append(loading)
  async function load(cursor = '') {
    const result = await api(path + '/feed?' + params({channel, filter, cursor}), {signal})
    if (!cursor && result.filters?.length) {
      root.append(filters(result.filters, mode, channel, Object.fromEntries(new URLSearchParams(filter))))
    }
    if (result.hero && !cursor) {
      const hero = result.hero
      if (channel.startsWith('author:')) root.append(el('h2', {}, hero.title), el('p', {class: 'muted'}, hero.subtitle))
      else if (!result.items?.some(i => i.id === hero.id)) root.append(grid([hero]))
    }
    for (const shelf of result.shelves || []) {
      if (shelf.items?.length) root.append(el('h2', {}, shelf.title), grid(shelf.items))
    }
    if (result.items?.length) root.append(grid(result.items))
    if (result.hasMore && result.nextCursor) moreButton(root, () => load(result.nextCursor), signal)
    else if (!root.querySelector('.tile')) root.append(status('这里还没有内容，试试其他频道或搜索'))
  }
  try { await load() } finally { loading.remove() }
}

async function disk(root, args, signal) {
  const sourceId = args.get('sourceId'), path = args.get('path')
  root.append(button('返回', () => history.back()), el('h1', {}, path || '网盘'))
  const {entries} = await api('/tvbox/disk/list?' + params({sourceId, path}), {signal})
  root.append(entries.length ? grid(entries.map(e => ({...e, source: 'tvbox', title: e.name, extra: {sourceId, path: e.path, isDir: e.isDir}}))) : status('空目录'))
}

async function search(root, mode, q, signal) {
  query.value = q
  scope.value = mode
  root.append(el('h1', {}, `“${q}” 的搜索结果`))
  const loading = status('搜索中…')
  root.append(loading)
  async function load(cursor = '') {
    const {sections} = await api('/search?' + params({q, mode, cursor}), {signal})
    for (const section of sections) {
      if (!section.items?.length && !section.error) continue
      const heading = el('h2', {class: 'row'}, section.label || label(section.source))
      if (mode === 'all') heading.append(el('a', {href: '#search?' + params({q, mode: section.source})}, '单独搜索'))
      root.append(heading)
      if (section.error) root.append(el('p', {class: 'muted'}, explain(section.errorCode, section.error)))
      if (section.items?.length) root.append(grid(section.items))
    }
    const next = sections.find(s => s.nextCursor)?.nextCursor
    if (mode !== 'all' && next) moreButton(root, () => load(next), signal)
    if (!root.querySelector('.tile')) root.append(status('没有找到匹配内容'))
  }
  try { await load() } finally { loading.remove() }
}

async function watchHistory(root, signal) {
  const list = el('div', {class: 'tiles'})
  const clear = button('清空历史', async () => {
    if (!confirm('清空此服务上所有平台的本地观看历史？')) return
    try {
      await api('/hub/history', {method: 'DELETE', signal})
      render()
    } catch (e) { if (!signal.aborted) toast(e.message) }
  })
  const loading = status('正在读取历史…')
  root.append(el('div', {class: 'heading row'}, el('h1', {}, '观看历史'), clear), list, loading)
  async function load(limit) {
    const {items} = await api('/hub/history?' + params({limit}), {signal})
    list.replaceChildren(...items.map(item => card(item, async () => {
      if (!confirm(`从历史中删除「${item.title}」？`)) return
      try {
        await api('/hub/history?' + params({source: item.source, id: item.id}), {method: 'DELETE', signal})
        render()
      } catch (e) { if (!signal.aborted) toast(e.message) }
    })))
    if (!items.length) root.append(status('暂无观看历史'))
    if (items.length === limit) moreButton(root, () => load(limit + 60), signal)
    clear.disabled = !items.length
  }
  try { await load(60) } finally { loading.remove() }
}

// Keep one feed DOM while an item is open. Returning restores paged results
// without replaying cursors that some platforms invalidate after a request.
async function render() {
  const [view, raw] = location.hash.slice(1).split('?')
  const args = new URLSearchParams(raw)
  const mode = args.get('mode') || localStorage.platform || 'bili'
  const selected = modes.has(mode) ? mode : modes.keys().next().value
  const feed = !['accounts', 'settings', 'history', 'search', 'item', 'disk'].includes(view)
  if (view === 'item' && page?.cacheable) {
    previous = page
    previous.y = scrollY
  } else page?.controller.abort()
  const restore = previous && previous.hash === location.hash
  if (!restore && view !== 'item') previous?.controller.abort()
  page = restore ? previous : {hash: location.hash, root: el('main', {tabindex: -1}), controller: new AbortController(), cacheable: feed || view === 'search' || view === 'disk'}
  if (view !== 'item') previous = null
  const {root, controller: {signal}} = page
  document.querySelector('main').replaceWith(root)
  for (const link of document.querySelectorAll('.tools a, #platforms a')) {
    const active = link.dataset.mode ? (feed || view === 'item' || view === 'disk') && link.dataset.mode === selected : link.hash === '#' + view
    link.classList.toggle('active', active)
    if (active) link.setAttribute('aria-current', 'page')
    else link.removeAttribute('aria-current')
  }
  root.focus({preventScroll: true})
  window.scrollTo(0, page.y || 0)
  if (restore) return
  try {
    switch (view) {
      case 'settings': return await settings(root, [...modes.values()], signal)
      case 'accounts': return await accounts(root, [...modes.values()], signal)
      case 'history': return await watchHistory(root, signal)
      case 'search': return await search(root, mode, args.get('q'), signal)
      case 'disk': return await disk(root, args, signal)
      case 'item': return await openItem(root, history.state?.item || {source: selected, id: args.get('id')}, signal)
      default: return await discover(root, selected, args, signal)
    }
  } catch (e) {
    if (!signal.aborted) root.append(failure(e), view === 'item' ? button('返回列表', back) : '')
  }
}

async function start() {
  const session = await fetch('/session').then(r => r.json())
  setTranscode(session.transcode)
  const result = await api('/modes')
  for (const mode of result.modes) {
    modes.set(mode.id, mode)
    scope.append(el('option', {value: mode.id}, mode.label))
    const src = mode.iconUrl || (mode.isPlugin ? '/icon.svg' : `/icons/${encodeURIComponent(mode.id)}.png`)
    platforms.append(el('a', {href: feedLink(mode.id), 'data-mode': mode.id},
      el('img', {src, alt: '', width: 26, height: 26}), mode.label))
  }
  if (session.protected) platforms.append(button('退出登录', async () => {
    try {
      page.controller.abort()
      const r = await fetch('/logout', {method: 'POST'})
      if (!r.ok) throw new Error()
      location.replace('/')
    } catch { toast('退出失败，请重试') }
  }, 'logout'))
  history.scrollRestoration = 'manual'
  window.addEventListener('popstate', render)
  window.addEventListener('pagehide', () => { page.controller.abort(); previous?.controller.abort() })
  window.addEventListener('pageshow', event => { if (event.persisted) location.reload() })
  render()
}
start().catch(error => document.querySelector('main').replaceChildren(
  status(error.message), button('重新连接', () => location.reload())))
