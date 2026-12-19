const hints = {
  need_companion: '此功能需要伴侣或浏览器签名。请在「设置」配对在线伴侣，或在「账号」导入有效 Cookie。',
  need_login: '请前往「账号」登录对应平台。',
  need_proxy: '请在「设置」检查代理。',
}

export function explain(code, message) {
  return [message, hints[code]].filter(Boolean).join(' ')
}

export async function api(path, {body, headers, ...options} = {}) {
  if (body != null && typeof body === 'object') {
    body = JSON.stringify(body)
    headers = {'Content-Type': 'application/json', ...headers}
  }
  const response = await fetch('/api/v1' + path, {body, headers, ...options})
  if (response.headers.get('X-Web-Login') === 'required') {
    location.replace('/')
    throw new Error('登录已过期，请重新登录')
  }
  if (response.status === 204) return
  if (!response.ok) {
    const {error} = await response.json().catch(() => ({}))
    throw Object.assign(new Error(explain(error?.code, error?.message || `请求失败 (${response.status})`)), {
      code: error?.code, action: error?.action, status: response.status,
    })
  }
  return response.json()
}

export function el(tag, attrs = {}, ...children) {
  const node = document.createElement(tag)
  for (const [key, value] of Object.entries(attrs)) {
    if (value == null || value === false) continue
    if (key.startsWith('on')) node.addEventListener(key.slice(2), value)
    else node.setAttribute(key, value === true ? '' : value)
  }
  node.append(...children.flat(Infinity).filter(child => child != null && child !== false))
  return node
}

export function button(text, onclick, className = '') {
  return el('button', {type: 'button', onclick, class: className}, text)
}

let toastTimer
export function toast(message) {
  const node = document.querySelector('#toast')
  node.textContent = message
  node.hidden = false
  clearTimeout(toastTimer)
  toastTimer = setTimeout(() => { node.hidden = true }, 5000)
}

export function image(url, mode) {
  if (!url) return ''
  if (url.startsWith('/api/v1/') || url.startsWith('/media/') || url.startsWith('data:image/')) return url
  if (url.startsWith('//')) url = 'https:' + url
  return '/api/v1/image?' + new URLSearchParams({url, source: mode})
}

export function back() {
  if (history.state?.fromApp) history.back()
  else location.hash = 'home'
}
