import { reactive } from 'vue'

let toastTimer = null
let pollTimer = null
let refreshing = false
let resetting = false
let modalSeq = 0

export const state = reactive({
  view: 'loading', // loading | setup | login | app
  page: 'overview',
  user: null,
  meta: null,
  hosts: [],
  envs: [],
  devices: [],
  users: [],
  audit: [],
  overview: null,
  settings: null,
  palette: false,
  modal: null,
  toast: null,
  loginError: '',
  authBusy: false,
  setupError: '',
  setupBusy: false,
})

export class ApiError extends Error {
  constructor(message, status) {
    super(message)
    this.status = status
  }
}

export async function api(path, { method = 'GET', body } = {}) {
  const opts = { method, credentials: 'same-origin', headers: { Accept: 'application/json' } }
  if (body !== undefined) {
    opts.headers['Content-Type'] = 'application/json'
    opts.body = JSON.stringify(body)
  }
  let res
  try {
    res = await fetch(path, opts)
  } catch {
    throw new ApiError('无法连接 Hub，请检查网络后重试', 0)
  }
  let data = null
  const ct = res.headers.get('content-type') || ''
  if (ct.includes('application/json')) {
    data = await res.json().catch(() => null)
  }
  if (!res.ok) {
    const msg = data?.error || `请求失败（${res.status}）`
    if (res.status === 401 && !path.startsWith('/api/auth/')) {
      forceLogin('登录已失效，请重新登录')
    }
    throw new ApiError(msg, res.status)
  }
  return data
}

function forceLogin(message) {
  stopPolling()
  state.user = null
  state.meta = null
  state.view = 'login'
  state.loginError = message || ''
  state.modal = null
  state.palette = false
}

export function toast(text) {
  state.toast = { text, id: Date.now() }
  clearTimeout(toastTimer)
  toastTimer = setTimeout(() => {
    state.toast = null
  }, 2600)
}

export function goPage(page) {
  state.page = page
  state.palette = false
}

export function openModal(payload) {
  modalSeq += 1
  state.modal = { id: modalSeq, ...payload }
}

export function closeModal() {
  state.modal = null
}

export function openConfirm(payload) {
  openModal({ kind: 'confirm', ...payload })
}

function applySettings(settings) {
  state.settings = settings
  if (!state.meta) return
  state.meta = {
    ...state.meta,
    domain: settings.domain,
    publicPort: settings.publicPort,
    scheme: settings.scheme || 'https',
    consoleUrl: settings.consoleUrl,
    envExample: settings.envExample,
    tlsMode: settings.tls?.mode || 'selfsigned',
    hasDomain: !!settings.domain,
  }
}

export async function bootstrap() {
  try {
    const me = await api('/api/auth/me')
    state.user = me.user
    state.meta = me.meta
    state.view = 'app'
    state.loginError = ''
    await refreshAll()
    startPolling()
  } catch (err) {
    if (err.status === 401) {
      try {
        const setup = await api('/api/setup')
        if (setup?.required) {
          state.view = 'setup'
          state.loginError = ''
          return
        }
      } catch {
        // Fall through to the login screen if the status probe fails.
      }
      state.view = 'login'
      state.loginError = ''
      return
    }
    state.view = 'login'
    state.loginError = err.message
  }
}

export async function submitSetup({ name, username, password }) {
  if (state.setupBusy) return
  state.setupBusy = true
  state.setupError = ''
  try {
    const res = await api('/api/setup', { method: 'POST', body: { name, username, password } })
    state.user = res.user
    state.meta = res.meta
    state.view = 'app'
    state.page = 'overview'
    await refreshAll()
    startPolling()
  } catch (err) {
    state.setupError = err.message
  } finally {
    state.setupBusy = false
  }
}

export async function login(username, password) {
  if (state.authBusy) return
  state.authBusy = true
  state.loginError = ''
  try {
    const res = await api('/api/auth/login', { method: 'POST', body: { username, password } })
    state.user = res.user
    state.meta = res.meta
    state.view = 'app'
    state.page = 'overview'
    await refreshAll()
    startPolling()
  } catch (err) {
    state.loginError = err.message
  } finally {
    state.authBusy = false
  }
}

export async function logout() {
  try {
    await api('/api/auth/logout', { method: 'POST', body: {} })
  } catch {
    // The local session is cleared regardless.
  }
  forceLogin('')
}

export async function changePassword(currentPassword, newPassword) {
  await api('/api/auth/password', { method: 'POST', body: { currentPassword, newPassword } })
}

export async function refreshAll() {
  if (!state.user) return
  const isAdmin = state.user.role === 'admin'
  const requests = [
    api('/api/hosts'),
    api('/api/envs'),
    api('/api/devices'),
    api('/api/overview'),
    api('/api/audit?limit=200'),
  ]
  if (isAdmin) requests.push(api('/api/users'), api('/api/settings'))
  const results = await Promise.allSettled(requests)
  if (results[0].status === 'fulfilled') state.hosts = results[0].value.hosts || []
  if (results[1].status === 'fulfilled') state.envs = results[1].value.envs || []
  if (results[2].status === 'fulfilled') state.devices = results[2].value.devices || []
  if (results[3].status === 'fulfilled') state.overview = results[3].value.overview || null
  if (results[4].status === 'fulfilled') state.audit = results[4].value.entries || []
  if (isAdmin) {
    if (results[5]?.status === 'fulfilled') state.users = results[5].value.users || []
    if (results[6]?.status === 'fulfilled') applySettings(results[6].value.settings)
  } else {
    state.users = []
    state.settings = null
    if (['users', 'domain', 'audit'].includes(state.page)) state.page = 'overview'
  }
}

async function refreshCore() {
  if (refreshing || resetting || !state.user) return
  refreshing = true
  try {
    const results = await Promise.allSettled([
      api('/api/hosts'),
      api('/api/envs'),
      api('/api/devices'),
      api('/api/overview'),
    ])
    if (!state.user) return
    if (results[0].status === 'fulfilled') state.hosts = results[0].value.hosts || []
    if (results[1].status === 'fulfilled') state.envs = results[1].value.envs || []
    if (results[2].status === 'fulfilled') state.devices = results[2].value.devices || []
    if (results[3].status === 'fulfilled') state.overview = results[3].value.overview || null
  } finally {
    refreshing = false
  }
}

export function startPolling() {
  if (pollTimer) return
  pollTimer = setInterval(() => {
    if (document.hidden || !state.user) return
    if (state.modal && (state.modal.kind === 'pair' || state.modal.kind === 'confirm')) return
    refreshCore()
  }, 6000)
}

export function stopPolling() {
  if (pollTimer) {
    clearInterval(pollTimer)
    pollTimer = null
  }
}

// ---------- Hosts ----------

export async function createHost(name) {
  const res = await api('/api/hosts', { method: 'POST', body: { name } })
  state.hosts = [...state.hosts, res.host]
  return res
}

export async function rotateHostToken(id) {
  const res = await api(`/api/hosts/${id}/token`, { method: 'POST', body: {} })
  await refreshCore()
  return res
}

export async function deleteHost(id) {
  await api(`/api/hosts/${id}`, { method: 'DELETE' })
  await refreshAll()
}

// ---------- Environments ----------

export async function createEnv(payload) {
  const res = await api('/api/envs', { method: 'POST', body: payload })
  await refreshCore()
  return res.env
}

export async function setEnvDesired(id, desiredRunning) {
  const res = await api(`/api/envs/${id}`, { method: 'PATCH', body: { desiredRunning } })
  const idx = state.envs.findIndex((e) => e.id === id)
  if (idx >= 0) state.envs[idx] = res.env
  await refreshCore()
  return res.env
}

export async function removeEnv(id) {
  await api(`/api/envs/${id}`, { method: 'DELETE' })
  await refreshAll()
}

export async function pairEnv(id, label) {
  const res = await api(`/api/envs/${id}/pair`, { method: 'POST', body: { label: label || '', ttlSeconds: 300 } })
  return res.pair
}

// ---------- Devices ----------

export async function revokeDevice(envId, sessionId) {
  await api(`/api/envs/${envId}/devices/${encodeURIComponent(sessionId)}/revoke`, { method: 'POST', body: {} })
  state.devices = state.devices.filter((d) => !(d.envId === envId && d.id === sessionId))
  await refreshCore()
}

// ---------- Users ----------

export async function createUser(payload) {
  const res = await api('/api/users', { method: 'POST', body: payload })
  if (state.users) state.users = [...state.users, res.user]
  return res.user
}

export async function updateUser(id, patch) {
  const res = await api(`/api/users/${id}`, { method: 'PATCH', body: patch })
  const idx = state.users.findIndex((u) => u.id === id)
  if (idx >= 0) state.users[idx] = res.user
  return res.user
}

export async function resetUserPassword(id, password) {
  const res = await api(`/api/users/${id}/password`, { method: 'POST', body: { password: password || '' } })
  return res.password
}

export async function deleteUser(id) {
  await api(`/api/users/${id}`, { method: 'DELETE' })
  state.users = state.users.filter((u) => u.id !== id)
  await refreshAll()
}

export async function refreshAudit() {
  const res = await api('/api/audit?limit=200')
  state.audit = res.entries || []
}

// ---------- Settings / TLS ----------

export async function saveDomain(domain, publicPort, ipv4 = '', ipv6 = '', scheme = 'https') {
  const res = await api('/api/settings/domain', {
    method: 'PUT',
    body: { domain, publicPort: Number(publicPort) || 0, scheme: scheme || 'https', ipv4: ipv4 || '', ipv6: ipv6 || '' },
  })
  applySettings(res.settings)
  await refreshCore()
  return res.settings
}

export async function applyDNSRecords() {
  const res = await api('/api/settings/dns/apply', { method: 'POST', body: {} })
  if (res.settings) applySettings(res.settings)
  return res
}

export async function saveACME(config) {
  const res = await api('/api/settings/acme', { method: 'PUT', body: config })
  applySettings(res.settings)
  return res.settings
}

export async function regenerateSelfSigned() {
  const res = await api('/api/settings/tls/self-signed', { method: 'POST', body: {} })
  applySettings(res.settings)
  return res.settings
}

export async function uploadCertificate(certPem, keyPem) {
  const res = await api('/api/settings/tls/upload', { method: 'POST', body: { certPem, keyPem } })
  applySettings(res.settings)
  return res.settings
}

export async function issueCertificate() {
  const res = await api('/api/settings/tls/issue', { method: 'POST', body: {} })
  applySettings(res.settings)
  return res.settings
}

export async function checkAccess() {
  const res = await api('/api/settings/check', { method: 'POST', body: {} })
  return res.check
}

// ---------- Helpers ----------

export function genPassword() {
  const alphabet = 'abcdefghjkmnpqrstuvwxyzABCDEFGHJKMNPQRSTUVWXYZ23456789'
  let out = ''
  const bytes = new Uint8Array(14)
  if (globalThis.crypto?.getRandomValues) {
    globalThis.crypto.getRandomValues(bytes)
  } else {
    for (let i = 0; i < bytes.length; i += 1) bytes[i] = Math.floor(Math.random() * 256)
  }
  for (const b of bytes) out += alphabet[b % alphabet.length]
  return out
}

export async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text)
    toast('已复制到剪贴板')
  } catch {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.style.position = 'fixed'
    ta.style.opacity = '0'
    document.body.appendChild(ta)
    ta.select()
    try {
      document.execCommand('copy')
      toast('已复制到剪贴板')
    } catch {
      toast('复制失败，请手动选择')
    }
    document.body.removeChild(ta)
  }
}

export function fmtRelative(iso) {
  if (!iso) return '—'
  const t = new Date(iso).getTime()
  if (!t) return '—'
  const diff = Date.now() - t
  if (diff < 0) return fmtDate(iso)
  if (diff < 60e3) return '刚刚'
  if (diff < 3600e3) return `${Math.floor(diff / 60e3)} 分钟前`
  if (diff < 86400e3) return `${Math.floor(diff / 3600e3)} 小时前`
  if (diff < 2 * 86400e3) return '昨天'
  return fmtDate(iso)
}

export function fmtDate(iso) {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return '—'
  return `${d.getMonth() + 1} 月 ${d.getDate()} 日`
}

export function fmtDateTime(iso) {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return '—'
  const p = (n) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

export function daysLeft(iso) {
  if (!iso) return 0
  const t = new Date(iso).getTime()
  if (!t) return 0
  return Math.max(0, Math.ceil((t - Date.now()) / 86400e3))
}

export function deviceIcon(device) {
  const type = (device.deviceType || '').toLowerCase()
  const ua = (device.userAgent || '').toLowerCase()
  if (type === 'mobile' || /iphone|android.+mobile/.test(ua)) return 'smartphone'
  if (type === 'tablet' || /ipad|tablet/.test(ua)) return 'tablet'
  return 'laptop'
}

export function roleLabel(role) {
  return role === 'admin' ? '管理员' : '成员'
}

// mark a batch operation so polling does not interleave with full refreshes
export function beginFullRefresh() {
  resetting = true
}
export function endFullRefresh() {
  resetting = false
}
