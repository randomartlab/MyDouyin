import { api, button, el, toast } from './ui.js'

const note = text => el('p', { class: 'muted' }, text)
const row = (...children) => el('div', { class: 'row' }, ...children)
const encode = encodeURIComponent

function field(name, label, attrs = {}) {
  const id = `pref-${name}`
  return el('div', { class: 'pref-field' },
    el('label', { for: id }, label + (attrs.required ? '（必填）' : '')),
    el('input', { id, name, autocorrect: 'off', autocapitalize: 'none', spellcheck: 'false', ...attrs }))
}

async function run(control, task, report = toast) {
  if (control.disabled) return
  control.disabled = true
  try {
    await task()
  } catch (err) {
    if (err.name !== 'AbortError') report(err.message)
  } finally {
    control.disabled = false
  }
}

function action(label, task) {
  const control = button(label, () => run(control, task))
  return control
}

function form(label, fields, submit) {
  const save = el('button', { type: 'submit', class: 'primary' }, label)
  const status = el('p', { role: 'status' })
  return el('form', {
    method: 'post', 'aria-label': label,
    onsubmit(event) {
      event.preventDefault()
      const values = Object.fromEntries(new FormData(event.currentTarget))
      status.textContent = ''
      run(save, () => submit(values), msg => { status.textContent = msg })
    },
  }, fields, status, save)
}

// A cold core reports empty auth flags until the adapter has been opened.
function loginMethods(mode, status) {
  if (status.signedIn || status.canQr || status.canImport) return status
  const plugin = mode.isPlugin && (!mode.capabilities?.length || mode.capabilities.includes('cookie_auth'))
  return {
    canQr: ['bili', 'youtube', 'renren', 'hongguo', 'ximalaya'].includes(mode.id),
    canImport: plugin || ['bili', 'douyin', 'tiktok', 'renren', 'live', 'fanqie', 'ximalaya'].includes(mode.id),
    multiAccount: ['douyin', 'youtube'].includes(mode.id),
  }
}

function loginDialog(root, title, pageSignal) {
  const controller = new AbortController()
  const content = el('div')
  const dialog = el('dialog', { class: 'pref-dialog', 'aria-labelledby': 'login-heading' },
    row(el('h2', { id: 'login-heading' }, title), button('关闭', close)), content)
  function close() {
    controller.abort()
    dialog.close()
    dialog.remove()
  }
  dialog.addEventListener('cancel', close)
  pageSignal.addEventListener('abort', close, { signal: controller.signal })
  root.append(dialog)
  dialog.showModal()
  return { content, close, signal: controller.signal }
}

async function scan({ content, signal, close }, path, refresh) {
  const img = el('img', { alt: '用手机扫码登录', hidden: true })
  const hint = note('正在获取二维码…')
  const status = el('p', { role: 'status' })
  content.append(img, hint, status)
  let url, blob
  async function display(value) {
    if (!value || value === url) return
    url = value
    if (value.startsWith('data:image/')) {
      img.src = value
    } else {
      const response = await fetch('/qr', { method: 'POST', body: value, signal })
      if (!response.ok) throw new Error('二维码生成失败，请重新登录')
      const data = await response.blob()
      if (signal.aborted) return
      if (blob) URL.revokeObjectURL(blob)
      blob = URL.createObjectURL(data)
      img.src = blob
    }
    img.hidden = false
  }
  signal.addEventListener('abort', () => { if (blob) URL.revokeObjectURL(blob) })
  try {
    const start = await api(`${path}/qr/start`, { method: 'POST', signal })
    const deadline = Date.now() + (start.expiresInSec || 180) * 1000
    let interval = Math.max(2, start.pollIntervalSec || 0) * 1000
    await display(start.qrUrl || start.verificationUrl)
    hint.textContent = start.hint || '用手机打开平台应用，扫描二维码'
    if (start.userCode && !hint.textContent.includes(start.userCode)) hint.append(` 验证码 ${start.userCode}`)
    const poll = `${path}/qr/poll?sessionId=${encode(start.sessionId)}`
    while (!signal.aborted) {
      await new Promise(resolve => setTimeout(resolve, interval))
      if (signal.aborted) return
      if (Date.now() >= deadline) throw new Error('二维码已过期，请重新登录')
      const result = await api(poll, { signal })
      if (result.status === 'confirmed') {
        close()
        toast('扫码登录成功')
        await refresh()
        return
      }
      if (['failed', 'expired', 'canceled'].includes(result.status)) {
        throw new Error(result.message || '扫码已失效，请重新登录')
      }
      if (result.slowDown) interval += 5000
      await display(result.qrUrl)
      status.textContent = result.message || (result.status === 'scanned' ? '已扫码，请在手机上确认' : '等待扫码…')
    }
  } catch (err) {
    if (signal.aborted) return
    img.hidden = true
    hint.textContent = ''
    status.textContent = err.message
  }
}

function importLogin({ content, signal, close }, mode, path, refresh) {
  const label = mode === 'renren' ? '登录 JSON' : 'Cookie'
  content.append(note('仅在可信设备和网络中操作。登录后，能访问此服务的人都能使用该账号。'),
    form('确认导入', [field('cookie', label, { type: 'password', required: true, autocomplete: 'off' })],
      async ({ cookie }) => {
        const raw = cookie.trim()
        if (!raw) throw new Error(`请粘贴${label}`)
        // Bilibili accepts a session object or a JSON string containing the Cookie header.
        const body = mode === 'bili' && !/^[{"]/.test(raw) ? { cookie: raw.replace(/^cookie:\s*/i, '') } : raw
        await api(`${path}/import`, { method: 'POST', signal, body })
        close()
        toast('已导入登录信息')
        await refresh()
      }))
  content.querySelector('input').focus()
}

async function savedAccounts(list, path, label, signal, refresh) {
  try {
    const { accounts } = await api(`${path}/accounts`, { signal })
    for (const user of accounts || []) {
      const account = `${path}/accounts/${encode(user.id)}`
      const name = user.name || user.handle || '已保存账号'
      const select = user.active ? '当前使用' : action('切换', async () => {
        await api(`${account}/switch`, { method: 'POST', signal })
        await refresh()
      })
      const remove = action('移除', async () => {
        if (!confirm(`移除${label}账号「${name}」？`)) return
        await api(account, { method: 'DELETE', signal })
        await refresh()
      })
      list.append(el('li', { class: 'row' }, el('span', {}, name), select, remove))
    }
  } catch (err) {
    if (!signal.aborted) list.append(el('li', {}, err.message))
  }
}

export async function accounts(root, modes, signal) {
  const list = el('ul', { class: 'preferences accounts-list', role: 'list' })
  root.append(el('h1', {}, '账号管理'), note('此服务的所有设备共用平台账号。抖音和 TikTok 部分功能需要浏览器签名，可导入 Cookie 或在设置中配对客厅伴侣。'), list)
  async function refresh() {
    const result = await api('/auth/status', { signal }).catch(err => {
      if (!signal.aborted) toast(err.message)
    })
    if (!result) return
    list.replaceChildren()
    for (const mode of modes) {
      const state = loginMethods(mode, result.modes[mode.id] || {})
      const path = `/auth/${encode(mode.id)}`
      const label = mode.label || mode.name
      const status = state.signedIn ? `已登录 · ${state.account || label}` : state.canImport || state.canQr ? '未登录' : '无需单独登录'
      const tools = row()
      const src = mode.iconUrl || (mode.isPlugin ? '/icon.svg' : `/icons/${encode(mode.id)}.png`)
      const logo = el('img', { src, alt: '', width: 32, height: 32 })
      const item = el('li', { class: 'panel' }, row(logo, el('h2', {}, label)), note(status), tools)
      const open = title => loginDialog(root, `${label} · ${title}`, signal)
      if (state.canQr) {
        const title = state.signedIn && state.multiAccount ? '扫码添加账号' : '扫码登录'
        tools.append(button(title, () => scan(open(title), path, refresh), 'primary'))
      }
      if (state.canImport) {
        const title = mode.id === 'renren' ? '导入登录 JSON' : '导入 Cookie'
        tools.append(button(title, () => importLogin(open(title), mode.id, path, refresh)))
      }
      if (state.signedIn) tools.append(action('退出登录', async () => {
        if (!confirm(`所有设备都将退出当前${label}账号，继续吗？`)) return
        await api(`${path}/logout`, { method: 'POST', signal })
        await refresh()
      }))
      if (state.multiAccount) {
        const saved = el('ul')
        item.append(saved)
        savedAccounts(saved, path, label, signal, refresh)
      }
      list.append(item)
    }
  }
  await refresh()
}

function proxySettings(data, request) {
  const current = data.proxyUrl ? '已设置自定义代理' : '跟随服务端环境'
  return [note(`${current}。支持 HTTP、HTTPS、SOCKS5 和 SOCKS5H。`),
    form('保存代理', [field('proxyUrl', '代理地址', { type: 'password', required: true, placeholder: 'http://host:port', autocomplete: 'off' })],
      ({ proxyUrl }) => {
        let parsed
        try {
          parsed = new URL(proxyUrl.trim())
        } catch {
          throw new Error('请输入带协议和主机名的代理地址')
        }
        if (!parsed.hostname || !['http:', 'https:', 'socks5:', 'socks5h:'].includes(parsed.protocol)) {
          throw new Error('不支持此代理协议或缺少主机名')
        }
        return request('', 'PUT', { proxyUrl: parsed.href })
      }),
    data.proxyUrl ? action('恢复默认', () => request('', 'PUT', { proxyUrl: '' })) : null]
}

function tvSources(data, request) {
  const list = el('ul')
  for (const source of data.subscriptions || []) {
    const path = `/${encode(source.id)}`
    list.append(el('li', { class: 'row' }, el('span', {}, source.name || '未命名订阅'),
      source.active ? '当前使用' : action('启用', () => request(`${path}/activate`, 'POST')),
      action('删除', () => {
        if (confirm('从所有设备删除这条订阅？')) return request(`${path}?kind=sub`, 'DELETE')
      })))
  }
  for (const live of data.lives || []) {
    if (live.fromSub) continue
    list.append(el('li', { class: 'row' }, el('span', {}, `直播 · ${live.name}`), action('删除', () => {
      if (confirm('从所有设备删除这个直播列表？')) return request(`/${encode(live.id)}?kind=live`, 'DELETE')
    })))
  }
  const kind = el('select', { name: 'kind', 'aria-label': '订阅类型' },
    el('option', { value: 'sub' }, '影视订阅'), el('option', { value: 'live' }, '直播列表（M3U）'))
  return [note('影视订阅验证成功后自动启用。部分 T3 站点需要配对客厅伴侣。'), list,
    form('添加订阅', [kind, field('name', '名称'), field('source', '订阅地址', { type: 'url', required: true }),
      field('userAgent', 'User-Agent（选填）')],
    ({ kind, source, name, userAgent }) => request('', 'POST', { kind, url: source, name, userAgent }))]
}

function webdav(data, request) {
  const placeholder = set => set ? '已保存，留空保留' : '尚未设置'
  const edit = form('保存 WebDAV', [
    field('url', 'WebDAV 地址', { type: 'url', value: data.url, required: true }),
    field('dir', '目录', { value: data.dir }), field('user', '用户名', { value: data.user, autocomplete: 'username' }),
    field('password', '服务密码', { type: 'password', autocomplete: 'current-password', placeholder: placeholder(data.passwordSet) }),
    field('passphrase', '账号加密口令（至少 8 个字符）', { type: 'password', minlength: 8, autocomplete: 'new-password', placeholder: placeholder(data.passphraseSet) }),
  ], values => {
    if (!values.password) delete values.password
    if (!values.passphrase) delete values.passphrase
    return request('', 'PUT', values)
  })
  return [note('先保存配置，再测试或同步。请在各设备使用相同的加密口令。'), edit,
    row(action('测试连接', () => request('/test', 'POST')),
      action('上传账号', () => {
        if (confirm('覆盖云端已有的账号备份？')) return request('/upload', 'POST')
      }),
      action('恢复账号', () => {
        if (confirm('用云端备份覆盖本服务中对应平台的登录？')) return request('/restore', 'POST')
      }))]
}

function companion(data, request) {
  const saved = el('ul')
  for (const peer of data.saved || []) {
    saved.append(el('li', { class: 'row' }, el('span', {}, peer.peerName || peer.host),
      peer.active ? (peer.online ? '在线' : '离线') : action('切换', () => {
        if (confirm('切换伴侣会应用其账号和配置，继续吗？')) return request('/activate', 'POST', { peerId: peer.peerId })
      }), action('忘记', () => {
        if (confirm('删除这台伴侣的配对记录？')) return request(`/saved/${encode(peer.peerId)}`, 'DELETE')
      })))
  }
  const pair = form('配对并同步', [field('host', '伴侣地址', { required: true, placeholder: 'IP:端口' }),
    field('code', '6 位配对码', { type: 'text', inputmode: 'numeric', pattern: '[0-9]{6}', maxlength: 6, autocomplete: 'one-time-code', required: true })],
  values => request('/pair', 'POST', values))
  const peers = row()
  const discover = action('查找局域网伴侣', async () => {
    const result = await request('/discover', 'GET')
    peers.replaceChildren()
    if (!result.peers.length) peers.append('未发现伴侣，请手动填写地址')
    for (const peer of result.peers) {
      peers.append(button(peer.name || peer.host, () => {
        pair.elements.host.value = `${peer.host}:${peer.port}`
        pair.elements.code.focus()
      }))
    }
  })
  return [note('配对后自动从伴侣同步登录、配置和历史。仅配对你信任的设备。'), saved,
    data.paired ? row(action('立即同步', () => request('/sync', 'POST')), action('断开连接', () => request('/pair', 'DELETE'))) : null,
    row(discover), peers, pair]
}

function about(signal) {
  const version = note('正在读取版本…')
  const status = el('div', { role: 'status' })
  const check = button('检查更新', () => refresh(true))
  async function refresh(force) {
    check.disabled = true
    try {
      const data = await api('/web-update' + (force ? '?force=1' : ''), { signal })
      if (data.newer) {
        status.replaceChildren(el('strong', {}, `可更新：${data.current} → ${data.latest}`),
          ...(data.notes ? [note(data.notes)] : []), note('在 Compose 目录运行'),
          el('code', {}, 'docker compose -f docker-compose.web.yml pull && docker compose -f docker-compose.web.yml up -d'))
      } else if (force) {
        status.textContent = data.latest ? `最新发布版本 ${data.latest}` : '暂时无法检查更新，请稍后重试'
      }
    } catch {
      if (force && !signal.aborted) status.textContent = '暂时无法检查更新，请稍后重试'
    } finally {
      check.disabled = false
    }
  }
  fetch('/healthz', { signal }).then(res => res.json()).then(data => {
    version.textContent = `当前版本 ${data.version}`
  }).catch(() => { version.textContent = '无法读取版本' })
  refresh(false)
  return el('section', { class: 'panel' }, el('h2', {}, '关于 MyDouyin Web'), row(version, check), status)
}

export async function settings(root, modes, signal) {
  const grid = el('div', { class: 'preferences' })
  root.append(el('h1', {}, '设置'), grid)
  grid.append(about(signal))
  const sections = [
    ['网络代理', '/settings', proxySettings], ['TVBox 订阅', '/tvbox/sources', tvSources],
    ['客厅伴侣', '/companion', companion], ['WebDAV 账号同步', '/webdav', webdav],
  ]
  await Promise.all(sections.map(async ([title, path, render]) => {
    const panel = el('section', { class: 'panel' })
    const heading = el('h2', {}, title)
    grid.append(panel)
    async function request(suffix, method, body) {
      const result = await api(path + suffix, { method, signal, body })
      if (method === 'GET') return result
      if (suffix === '/test') return toast('WebDAV 连接成功')
      if (suffix === '/sync') toast(`已同步 ${result.files} 项配置与登录、${result.history} 条记录`)
      else if (result.logins !== undefined) return toast(`已同步 ${result.logins} 份登录文件`)
      else toast('已更新')
      await load()
    }
    async function load() {
      panel.replaceChildren(heading, note('加载中…'))
      try {
        const data = await request(path === '/companion' ? '/status' : '', 'GET')
        panel.replaceChildren(heading, ...render(data, request).filter(Boolean))
      } catch (err) {
        if (!signal.aborted) panel.replaceChildren(heading, note(err.message), action('重试', load))
      }
    }
    await load()
  }))
}
