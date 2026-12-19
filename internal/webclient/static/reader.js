import { api, el, button, toast } from './ui.js'

export function openBook(root, detail, signal) {
  const book = detail.card.id, chapters = detail.routes?.[0]?.episodes || []
  const article = el('article', { class: 'reader panel' })
  const contents = el('select', { 'aria-label': '章节目录', onchange: () => read(contents.value) },
    chapters.map(ch => el('option', { value: ch.id }, ch.title)))
  const prev = button('上一章', () => read(chapter.prevId))
  const next = button('下一章', () => read(chapter.nextId), 'primary')
  let chapter, size = Number(localStorage.getItem('reader-size')) || 20
  function resize(delta) {
    size = Math.max(14, Math.min(34, size + delta))
    article.style.fontSize = `${size}px`
    localStorage.setItem('reader-size', size)
  }
  resize(0)
  const tools = el('div', { class: 'row reader-tools' }, contents,
    button('小字', () => resize(-2)), button('大字', () => resize(2)))
  const pager = el('div', { class: 'row reader-pager' }, prev, next)
  root.append(tools, article, pager)

  let timer, saved = -1
  function report() {
    clearTimeout(timer)
    if (!chapter?.paragraphs?.length || !article.isConnected) return
    const paragraphs = article.querySelectorAll('p[data-index]')
    let index = 0
    const top = parseFloat(getComputedStyle(document.documentElement).scrollPaddingTop) || 0
    while (index < paragraphs.length - 1 && paragraphs[index].getBoundingClientRect().bottom < top) index++
    if (index === saved) return
    saved = index
    const body = { bookId: book, itemId: chapter.itemId, paragraph: index }
    api('/fanqie/progress', { method: 'POST', body, keepalive: true }).catch(() => {
      saved = -1
      if (!signal.aborted) toast('阅读进度保存失败')
    })
  }
  window.addEventListener('scroll', () => {
    clearTimeout(timer)
    timer = setTimeout(report, 700)
  }, { signal })
  signal.addEventListener('abort', report, { once: true })
  document.addEventListener('visibilitychange', () => { if (document.hidden) report() }, { signal })

  async function read(item) {
    report()
    chapter = null
    saved = -1
    contents.disabled = prev.disabled = next.disabled = true
    article.textContent = '正在载入章节…'
    try {
      const data = await api('/fanqie/chapter?' + new URLSearchParams({ book, item }), { signal })
      if (signal.aborted) return
      chapter = data
      contents.value = data.itemId
      prev.disabled = !data.prevId
      next.disabled = !data.nextId
      article.replaceChildren(el('h2', {}, data.title))
      if (data.notice) article.append(el('p', { class: 'muted' }, data.notice))
      const paragraphs = (data.paragraphs || []).map((text, index) => el('p', { 'data-index': index }, text))
      article.append(...paragraphs)
      if (data.paragraph > 0) paragraphs[data.paragraph]?.scrollIntoView()
      else if (item) tools.scrollIntoView()
      report()
    } catch (err) {
      if (!signal.aborted) article.replaceChildren(el('p', {}, err.message), button('重试', () => read(item)))
    } finally {
      contents.disabled = false
    }
  }
  return read('')
}
