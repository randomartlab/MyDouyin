const form = document.querySelector('form')
const input = form.querySelector('input')
const submit = form.querySelector('button')
const feedback = form.querySelector('[role=alert]')
form.onsubmit = async event => {
  event.preventDefault()
  submit.disabled = true
  feedback.textContent = ''
  try {
    const r = await fetch('/login', {
      method: 'POST', headers: {'Content-Type': 'application/json'},
      body: JSON.stringify({password: input.value}),
    })
    if (r.ok) return location.replace('/')
    feedback.textContent = r.status === 401 ? '口令不正确，请重试' : '无法登录，请稍后重试'
    input.select()
  } catch {
    feedback.textContent = '连接失败，请检查网络'
  } finally {
    submit.disabled = false
  }
}
