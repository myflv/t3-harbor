import { reactive } from 'vue'

let nextId = 100
let toastTimer = null

export const state = reactive({
  view: 'app',
  page: 'overview',
  palette: false,
  modal: null,
  toast: null,
  envs: [
    { name: 'box1', host: '书房 Mac mini · macOS', addr: 'box1.t3.example.com', online: true, devices: 2, last: '3 分钟前' },
    { name: 'box2', host: '客厅小主机 · Ubuntu', addr: 'box2.t3.example.com', online: false, devices: 1, last: '18 分钟前' },
    { name: 'nas-docker', host: 'DS920+ · Docker', addr: 'nas.t3.example.com', online: true, devices: 1, last: '5 天前' },
  ],
  devices: [
    { id: 1, name: 'iPhone · Safari', icon: 'smartphone', env: 'box1', host: '书房 Mac mini', paired: '今天 14:02', last: '3 分钟前', expires: '1 月 30 日', left: '剩 30 天' },
    { id: 2, name: 'MacBook Pro · Chrome', icon: 'laptop', env: 'box1', host: '书房 Mac mini', paired: '12 月 18 日', last: '2 小时前', expires: '1 月 17 日', left: '剩 18 天' },
    { id: 3, name: 'iPad · Safari', icon: 'tablet', env: 'box1', host: '书房 Mac mini', paired: '12 月 27 日', last: '昨天', expires: '1 月 26 日', left: '剩 27 天' },
    { id: 4, name: 'Pixel 9 · Chrome', icon: 'smartphone', env: 'nas-docker', host: 'DS920+ · Docker', paired: '12 月 3 日', last: '5 天前', expires: '1 月 2 日', left: '剩 3 天' },
  ],
  users: [
    { id: 1, initial: '林', name: '林墨', email: 'lin.mo@example.com', role: 'admin', status: '正常', login: '刚刚', self: true },
    { id: 2, initial: '周', name: '周屿', email: 'zhou.yu@example.com', role: 'member', status: '正常', login: '2 小时前' },
    { id: 3, initial: '沈', name: '沈知', email: 'zhi.shen@example.com', role: 'member', status: '待首次登录', login: '从未登录' },
  ],
  audit: [
    { time: '今天 14:02', actor: '林墨', event: '为 box1 签发配对码', ip: '192.168.1.24', result: 'ok' },
    { time: '今天 12:40', actor: '系统', event: '证书自动续期 *.t3.example.com', ip: '127.0.0.1', result: 'ok' },
    { time: '今天 09:15', actor: '林墨', event: '添加用户 zhi.shen@example.com', ip: '192.168.1.24', result: 'ok' },
    { time: '昨天 21:08', actor: '周屿', event: '为 studio 签发配对码', ip: '10.8.0.12', result: 'ok' },
    { time: '昨天 20:51', actor: '周屿', event: '登录控制台', ip: '10.8.0.12', result: 'ok' },
    { time: '12 月 9 日', actor: '系统', event: 'ACME 验证失败，重试成功', ip: '127.0.0.1', result: 'retry' },
  ],
})

export function toast(text) {
  state.toast = { text, id: Date.now() }
  clearTimeout(toastTimer)
  toastTimer = setTimeout(() => {
    state.toast = null
  }, 2400)
}

export function goPage(page) {
  state.page = page
}

export function openModal(payload) {
  state.modal = payload
}

export function closeModal() {
  state.modal = null
}

export function addUser({ name, email, role }) {
  const user = {
    id: ++nextId,
    initial: name.trim().slice(0, 1) || '新',
    name: name.trim(),
    email: email.trim(),
    role,
    status: '待首次登录',
    login: '从未登录',
  }
  state.users.push(user)
  return user
}

export function removeDevice(id) {
  const i = state.devices.findIndex((d) => d.id === id)
  if (i >= 0) state.devices.splice(i, 1)
}

export function removeEnv(name) {
  const i = state.envs.findIndex((e) => e.name === name)
  if (i >= 0) state.envs.splice(i, 1)
  for (let j = state.devices.length - 1; j >= 0; j -= 1) {
    if (state.devices[j].env === name) state.devices.splice(j, 1)
  }
}

export function toggleUserStatus(id) {
  const user = state.users.find((u) => u.id === id)
  if (!user || user.self) return
  if (user.status === '已停用') {
    user.status = '正常'
  } else {
    user.status = '已停用'
  }
}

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

export function randomToken(length = 18) {
  const alphabet = 'abcdefghijklmnopqrstuvwxyz0123456789'
  let out = ''
  const bytes = new Uint8Array(length)
  if (globalThis.crypto?.getRandomValues) {
    globalThis.crypto.getRandomValues(bytes)
  } else {
    for (let i = 0; i < length; i += 1) bytes[i] = Math.floor(Math.random() * 256)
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
