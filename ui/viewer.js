// Only loaded by the Windows shell. The RFB session never leaves the local WebView.
import RFB from '@novnc/novnc'
const el = id => document.getElementById(id)
let current
window.endViewer = function () {
  const previous = current
  current = null
  previous?.disconnect()
  el('credentials').close()
  el('password').value = el('username').value = ''
  el('display').replaceChildren()
  el('screen').hidden = true
}
window.startViewer = function (url, name, finish) {
  window.endViewer()
  el('screen').hidden = false
  el('viewerTitle').textContent = name + '  ·  正在连接屏幕共享'
  let viewer
  function exit(msg) {
    if (viewer !== current) return
    window.endViewer()
    finish(msg)
  }
  try {
    viewer = current = new RFB(el('display'),url)
  } catch {
    window.endViewer()
    finish('无法初始化查看器，请确认 WebView2 运行时可用。')
    return
  }
  viewer.scaleViewport = true
  el('fit').textContent = '实际大小'
  el('fit').onclick = () => {
    viewer.scaleViewport = !viewer.scaleViewport
    el('fit').textContent = viewer.scaleViewport ? '实际大小' : '适应窗口'
  }
  el('exitView').onclick = el('cancelLogin').onclick = () => exit('')
  el('credentials').oncancel = () => exit('')
  viewer.addEventListener('credentialsrequired', e => {
    if (current !== viewer) return
    const account = e.detail.types.includes('username')
    el('loginHint').textContent = account ? '请使用被控 Mac 允许屏幕共享的账户。' : '此 Mac 请求 VNC 专用密码。请勿输入 Mac 登录密码。'
    el('username').hidden = !account
    el('credentials').showModal()
    el(account ? 'username' : 'password').focus()
    el('password').onkeydown = e => {if (e.key==='Enter') el('login').click()}
    el('login').onclick = () => {
      const password = el('password').value
      const username = el('username').value
      el('password').value = el('username').value = ''
      el('credentials').close()
      viewer.sendCredentials(account ? {username,password} : {password})
    }
  })
  viewer.addEventListener('connect', () => {
    if (viewer === current) el('viewerTitle').textContent = name + '  ·  屏幕共享'
  })
  viewer.addEventListener('securityfailure', () => exit('Mac 拒绝了登录。请检查共享权限和验证方式。'))
  viewer.addEventListener('disconnect', e => exit(e.detail.clean ? '' : '屏幕共享已断开，请检查网络和 Mac 共享设置。'))
}
