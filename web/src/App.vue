<script setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import Symbols from './components/Symbols.vue'
import ConfirmModal from './components/ConfirmModal.vue'
import SecretModal from './components/SecretModal.vue'
import AddHostModal from './components/AddHostModal.vue'
import AddEnvModal from './components/AddEnvModal.vue'
import AddUserModal from './components/AddUserModal.vue'
import PairModal from './components/PairModal.vue'
import PasswordModal from './components/PasswordModal.vue'
import Palette from './components/Palette.vue'
import Overview from './pages/Overview.vue'
import Envs from './pages/Envs.vue'
import Devices from './pages/Devices.vue'
import Users from './pages/Users.vue'
import Domain from './pages/Domain.vue'
import Audit from './pages/Audit.vue'
import {
  bootstrap,
  closeModal,
  goPage,
  login,
  logout as apiLogout,
  openModal,
  state,
  submitSetup,
} from './store.js'

const pages = { overview: Overview, envs: Envs, devices: Devices, users: Users, domain: Domain, audit: Audit }
const pageMeta = {
  overview: { title: '概览' },
  envs: { title: '环境' },
  devices: { title: '设备' },
  users: { title: '用户' },
  domain: { title: '域名管理' },
  audit: { title: '审计日志' },
}
const adminPages = ['users', 'domain', 'audit']
const modalComponents = {
  confirm: ConfirmModal,
  secret: SecretModal,
  addhost: AddHostModal,
  addenv: AddEnvModal,
  adduser: AddUserModal,
  pair: PairModal,
  password: PasswordModal,
}

const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || '')
const paletteKey = isMac ? '⌘K' : 'Ctrl K'

const username = ref('')
const password = ref('')
const userMenu = ref(false)
const setupName = ref('')
const setupUsername = ref('admin')
const setupPassword = ref('')
const setupConfirm = ref('')

const isAdmin = computed(() => state.user?.role === 'admin')
const effectivePage = computed(() => {
  if (!isAdmin.value && adminPages.includes(state.page)) return 'overview'
  return pages[state.page] ? state.page : 'overview'
})
const currentPage = computed(() => pages[effectivePage.value])
const pageTitle = computed(() => pageMeta[effectivePage.value]?.title || '概览')
const modalComponent = computed(() => (state.modal ? modalComponents[state.modal.kind] || null : null))

const consoleUrl = computed(() => state.meta?.consoleUrl || window.location.origin)
const consoleHost = computed(() => {
  const value = consoleUrl.value || ''
  return value.replace(/^https?:\/\//, '')
})
const envOnlineCount = computed(() => state.envs.filter((e) => e.online).length)
const initial = computed(() => {
  const s = (state.user?.name || state.user?.username || '?').trim()
  return s.slice(0, 1).toUpperCase()
})

watch(
  () => state.user?.role,
  (role) => {
    if (role && role !== 'admin' && adminPages.includes(state.page)) state.page = 'overview'
  },
)

function doSetup() {
  const login = setupUsername.value.trim().toLowerCase()
  if (!/^[a-z0-9][a-z0-9._-]{2,31}$/.test(login)) {
    state.setupError = '登录名只能包含小写字母、数字、点、下划线或连字符，长度 3-32 个字符，且以字母或数字开头'
    return
  }
  if (setupPassword.value.length < 8) {
    state.setupError = '密码至少需要 8 位'
    return
  }
  if (setupPassword.value !== setupConfirm.value) {
    state.setupError = '两次输入的密码不一致'
    return
  }
  submitSetup({ name: setupName.value.trim(), username: login, password: setupPassword.value })
}

function submitLogin() {
  if (!username.value.trim() || !password.value) {
    state.loginError = '请输入用户名和密码'
    return
  }
  login(username.value.trim(), password.value)
}

async function doLogout() {
  userMenu.value = false
  await apiLogout()
  username.value = ''
  password.value = ''
}

function openPassword() {
  userMenu.value = false
  openModal({ kind: 'password' })
}

function onWindowClick() {
  userMenu.value = false
}

function onKeydown(e) {
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
    if (state.view !== 'app') return
    e.preventDefault()
    if (state.modal) return
    state.palette = !state.palette
    return
  }
  if (e.key !== 'Escape') return
  if (state.palette) {
    e.preventDefault()
    state.palette = false
  } else if (state.modal && state.modal.kind !== 'confirm' && state.modal.kind !== 'pair') {
    closeModal()
  }
}

onMounted(() => {
  window.addEventListener('click', onWindowClick)
  window.addEventListener('keydown', onKeydown)
  bootstrap()
})
onBeforeUnmount(() => {
  window.removeEventListener('click', onWindowClick)
  window.removeEventListener('keydown', onKeydown)
})
</script>

<template>
  <Symbols />

  <!-- 加载 -->
  <div v-if="state.view === 'loading'" class="login-screen show">
    <div class="login-panel boot-panel">
      <div class="login-brand">
        <span class="brand-mark">T3</span>
        <span class="brand-word">T3 Harbor</span>
      </div>
      <p class="login-lead">正在连接 Hub，加载控制台…</p>
      <div class="boot-bar"><span></span></div>
    </div>
  </div>

  <!-- 首次启动初始化向导 -->
  <div v-else-if="state.view === 'setup'" class="login-screen show">
    <div class="login-panel">
      <div class="login-brand">
        <span class="brand-mark">T3</span>
        <span class="brand-word">T3 Harbor</span>
      </div>
      <h1 class="login-title">初始化控制台</h1>
      <p class="login-lead">首次启动，请创建管理员账号。完成后进入控制台，在「域名管理」中配置访问域名、DNS 解析与 HTTPS 证书。</p>

      <form novalidate @submit.prevent="doSetup">
        <div class="form-grid">
          <label class="field" style="margin-top: 0">
            <span class="field-label">管理员姓名</span>
            <input
              v-model="setupName"
              class="input"
              type="text"
              name="setup-name"
              maxlength="40"
              autocomplete="off"
              placeholder="管理员"
            />
          </label>
          <label class="field" style="margin-top: 0">
            <span class="field-label">登录名</span>
            <input
              v-model="setupUsername"
              class="input"
              type="text"
              name="setup-username"
              autocomplete="username"
              autocapitalize="off"
              spellcheck="false"
              placeholder="admin"
            />
          </label>
        </div>
        <label class="field">
          <span class="field-label">密码</span>
          <input
            v-model="setupPassword"
            class="input"
            type="password"
            name="setup-password"
            autocomplete="new-password"
            placeholder="至少 8 位"
          />
        </label>
        <label class="field">
          <span class="field-label">确认密码</span>
          <input
            v-model="setupConfirm"
            class="input"
            type="password"
            name="setup-confirm"
            autocomplete="new-password"
            placeholder="再次输入密码"
          />
        </label>
        <div v-if="state.setupError" class="alert-error" role="alert" data-testid="setup-error">{{ state.setupError }}</div>
        <button class="btn btn-primary btn-lg btn-block" type="submit" :disabled="state.setupBusy">
          {{ state.setupBusy ? '创建中…' : '创建管理员并进入控制台' }}
        </button>
      </form>

      <div class="login-foot">
        <span class="status-dot ok"></span>首次启动初始化<span style="margin-left: auto">仅初始化一次</span>
      </div>
    </div>
  </div>

  <!-- 登录 -->
  <div v-else-if="state.view === 'login'" class="login-screen show">
    <div class="login-panel">
      <div class="login-brand">
        <span class="brand-mark">T3</span>
        <span class="brand-word">T3 Harbor</span>
      </div>
      <h1 class="login-title">登录控制台</h1>
      <p class="login-lead">自托管 T3 Connect：单端口承载面板与全部 t3code 环境，按子域名分流。</p>

      <form novalidate @submit.prevent="submitLogin">
        <label class="field">
          <span class="field-label">用户名</span>
          <input
            v-model="username"
            class="input"
            type="text"
            name="username"
            autocomplete="username"
            autocapitalize="off"
            spellcheck="false"
            autofocus
            placeholder="admin"
          />
        </label>
        <label class="field">
          <span class="field-label">密码</span>
          <input
            v-model="password"
            class="input"
            type="password"
            name="password"
            autocomplete="current-password"
            placeholder="请输入密码"
          />
        </label>
        <div v-if="state.loginError" class="alert-error" role="alert" data-testid="login-error">{{ state.loginError }}</div>
        <button class="btn btn-primary btn-lg btn-block" type="submit" :disabled="state.authBusy">
          {{ state.authBusy ? '登录中…' : '登录' }}
        </button>
      </form>

      <div class="login-foot">
        <span class="status-dot ok"></span>内建账号，无自助注册<span style="margin-left: auto">Argon2id · 30 天会话</span>
      </div>
    </div>
  </div>

  <!-- 控制台 -->
  <div v-else class="shell show">
    <aside class="sidebar">
      <div class="brand">
        <span class="brand-mark">T3</span>
        <span class="brand-word">T3 Harbor</span>
      </div>
      <nav class="nav">
        <div class="nav-label">工作台</div>
        <button class="nav-item" :class="{ active: effectivePage === 'overview' }" type="button" @click="goPage('overview')">
          <svg class="ic"><use href="#i-grid" /></svg><span class="nav-text">概览</span>
        </button>
        <button class="nav-item" :class="{ active: effectivePage === 'envs' }" type="button" @click="goPage('envs')">
          <svg class="ic"><use href="#i-server" /></svg><span class="nav-text">环境</span>
          <span class="nav-badge">{{ envOnlineCount }}/{{ state.envs.length }}</span>
        </button>
        <button class="nav-item" :class="{ active: effectivePage === 'devices' }" type="button" @click="goPage('devices')">
          <svg class="ic"><use href="#i-devices" /></svg><span class="nav-text">设备</span>
          <span class="nav-badge">{{ state.devices.length }}</span>
        </button>

        <template v-if="isAdmin">
          <div class="nav-label">管理</div>
          <button class="nav-item" :class="{ active: effectivePage === 'users' }" type="button" @click="goPage('users')">
            <svg class="ic"><use href="#i-users" /></svg><span class="nav-text">用户</span>
            <span class="nav-badge">{{ state.users.length }}</span>
          </button>
          <button class="nav-item" :class="{ active: effectivePage === 'domain' }" type="button" @click="goPage('domain')">
            <svg class="ic"><use href="#i-globe" /></svg><span class="nav-text">域名管理</span>
          </button>
          <button class="nav-item" :class="{ active: effectivePage === 'audit' }" type="button" @click="goPage('audit')">
            <svg class="ic"><use href="#i-list" /></svg><span class="nav-text">审计日志</span>
          </button>
        </template>
      </nav>
      <div class="side-foot">
        <div class="hub-pill">
          <span class="status-dot ok" style="margin-top: 5px"></span>
          <div class="hub-pill-text">
            <strong>Hub 在线</strong>
            <small :title="consoleUrl">{{ consoleHost }}</small>
          </div>
        </div>
      </div>
    </aside>

    <div class="main-wrap">
      <header class="topbar">
        <div class="crumb">
          <span class="crumb-root">T3 Harbor</span>
          <span class="crumb-sep">/</span>
          <span class="page-title">{{ pageTitle }}</span>
        </div>
        <div class="top-actions">
          <button class="search-pill" type="button" aria-label="打开命令面板" @click="state.palette = true">
            <svg class="ic"><use href="#i-search" /></svg>
            <span>搜索页面、环境或操作</span>
            <kbd>{{ paletteKey }}</kbd>
          </button>
          <span class="top-divider"></span>
          <div class="user-menu-wrap" @click.stop>
            <button class="user-btn" type="button" aria-label="账号菜单" @click="userMenu = !userMenu">
              <span class="avatar">{{ initial }}</span>
              <span class="who">
                <strong>{{ state.user?.name }}</strong>
                <small>{{ state.user?.role === 'admin' ? '管理员' : '成员' }}</small>
              </span>
              <svg class="ic user-caret"><use href="#i-more" /></svg>
            </button>
            <div v-if="userMenu" class="user-menu" role="menu">
              <div class="user-menu-head">
                <strong>{{ state.user?.name }}</strong>
                <small>@{{ state.user?.username }}</small>
              </div>
              <button type="button" role="menuitem" @click="openPassword">
                <svg class="ic"><use href="#i-lock" /></svg>修改密码
              </button>
              <button type="button" role="menuitem" class="danger" @click="doLogout">
                <svg class="ic"><use href="#i-arrow-right" /></svg>退出登录
              </button>
            </div>
          </div>
        </div>
      </header>

      <main class="main">
        <component :is="currentPage" />
      </main>
    </div>
  </div>

  <!-- 弹窗层 -->
  <component
    :is="modalComponent"
    v-if="state.modal && modalComponent"
    :key="state.modal.id"
    v-bind="state.modal"
  />

  <Palette v-if="state.palette" />

  <Transition name="toast">
    <div v-if="state.toast" :key="state.toast.id" class="toast" role="status">{{ state.toast.text }}</div>
  </Transition>
</template>
