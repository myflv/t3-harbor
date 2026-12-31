<script setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import Symbols from './components/Symbols.vue'
import Overview from './pages/Overview.vue'
import Envs from './pages/Envs.vue'
import Devices from './pages/Devices.vue'
import Users from './pages/Users.vue'
import Domain from './pages/Domain.vue'
import Audit from './pages/Audit.vue'
import PairModal from './components/PairModal.vue'
import AddHostModal from './components/AddHostModal.vue'
import AddUserModal from './components/AddUserModal.vue'
import ConfirmModal from './components/ConfirmModal.vue'
import Palette from './components/Palette.vue'
import { state, closeModal, toast } from './store.js'

const mainRef = ref(null)
const email = ref('lin.mo@example.com')
const password = ref('harbor-demo-2025')

const navGroups = [
  {
    label: '工作区',
    items: [
      { key: 'overview', label: '概览', icon: 'grid' },
      { key: 'envs', label: '环境', icon: 'server', count: () => state.envs.length },
      { key: 'devices', label: '设备', icon: 'devices', count: () => state.devices.length },
    ],
  },
  {
    label: '管理员',
    items: [
      { key: 'users', label: '用户', icon: 'users' },
      { key: 'domain', label: '域名与 HTTPS', icon: 'globe' },
      { key: 'audit', label: '审计日志', icon: 'list' },
    ],
  },
]

const pageTitles = {
  overview: '概览',
  envs: '环境',
  devices: '设备',
  users: '用户',
  domain: '域名与 HTTPS',
  audit: '审计日志',
}
const pageTitle = computed(() => pageTitles[state.page] || '概览')

function goPage(key) {
  if (!pageTitles[key]) return
  state.page = key
}

function login(e) {
  e.preventDefault()
  state.view = 'app'
}

function onKeydown(e) {
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
    e.preventDefault()
    state.palette = !state.palette
    return
  }
  if (e.key === 'Escape') {
    if (state.modal) closeModal()
    else if (state.palette) state.palette = false
  }
}

watch(
  () => state.page,
  () => {
    if (mainRef.value) mainRef.value.scrollTop = 0
  },
)

onMounted(() => window.addEventListener('keydown', onKeydown))
onBeforeUnmount(() => window.removeEventListener('keydown', onKeydown))
</script>

<template>
  <Symbols />

  <!-- 登录 -->
  <div v-if="state.view === 'login'" class="login-screen show">
    <div class="login-panel">
      <div class="login-brand"><span class="brand-mark">T3</span><span class="brand-word">Harbor</span></div>
      <h1 class="login-title">登录控制台</h1>
      <p class="login-lead">账号由管理员在控制台内创建，没有开放注册。</p>
      <form autocomplete="off" @submit="login">
        <label class="field">
          <span class="field-label">邮箱</span>
          <input v-model="email" class="input" type="email" aria-label="邮箱" />
        </label>
        <label class="field">
          <span class="field-label">密码</span>
          <input v-model="password" class="input" type="password" aria-label="密码" />
        </label>
        <div class="login-row">
          <label class="check"><input type="checkbox" checked /><span>记住这台设备</span></label>
          <button class="link" type="button" @click="toast('请联系管理员在控制台内重置密码')">忘记密码</button>
        </div>
        <button class="btn btn-primary btn-block btn-lg" type="submit">登录</button>
      </form>
      <div class="login-foot">
        <span class="status-dot ok"></span>
        <span>connect.t3.example.com:18443</span>
      </div>
    </div>
  </div>

  <!-- 控制台 -->
  <div v-else class="shell show">
    <aside class="sidebar">
      <div class="brand">
        <span class="brand-mark">T3</span>
        <span class="brand-word">Harbor</span>
      </div>
      <nav class="nav" aria-label="主导航">
        <template v-for="group in navGroups" :key="group.label">
          <div class="nav-label">{{ group.label }}</div>
          <button
            v-for="item in group.items"
            :key="item.key"
            class="nav-item"
            :class="{ active: state.page === item.key }"
            type="button"
            :data-page="item.key"
            @click="goPage(item.key)"
          >
            <svg class="ic"><use :href="'#i-' + item.icon" /></svg>
            <span class="nav-text">{{ item.label }}</span>
            <span v-if="item.count" class="nav-badge">{{ item.count() }}</span>
          </button>
        </template>
      </nav>
      <div class="side-foot">
        <div class="hub-pill">
          <span class="status-dot ok"></span>
          <span class="hub-pill-text"><strong>Hub 运行正常</strong><small>connect.t3.example.com</small></span>
        </div>
      </div>
    </aside>

    <div class="main-wrap">
      <header class="topbar">
        <div class="crumb">
          <span class="crumb-root">控制台</span>
          <span class="crumb-sep">/</span>
          <strong class="page-title">{{ pageTitle }}</strong>
        </div>
        <div class="top-actions">
          <button class="search-pill" type="button" @click="state.palette = true">
            <svg class="ic"><use href="#i-search" /></svg>
            <span>搜索环境、设备</span>
            <kbd>⌘K</kbd>
          </button>
          <button class="icon-btn" type="button" aria-label="通知" @click="toast('2 条提醒：box2 离线、1 台设备即将到期')">
            <svg class="ic"><use href="#i-alert" /></svg>
          </button>
          <span class="top-divider"></span>
          <span class="who"><strong>林墨</strong><small>管理员</small></span>
          <button class="avatar" type="button" aria-label="账号菜单">林</button>
        </div>
      </header>

      <main ref="mainRef" class="main" id="main">
        <Overview />
        <Envs />
        <Devices />
        <Users />
        <Domain />
        <Audit />
      </main>
    </div>
  </div>

  <!-- 弹窗 -->
  <PairModal v-if="state.modal?.kind === 'pair'" :env="state.modal.env" />
  <AddHostModal v-if="state.modal?.kind === 'addhost'" />
  <AddUserModal v-if="state.modal?.kind === 'adduser'" />
  <ConfirmModal v-if="state.modal?.kind === 'confirm'" v-bind="state.modal" />
  <Palette v-if="state.palette" />

  <!-- 轻提示 -->
  <transition name="toast">
    <div v-if="state.toast" :key="state.toast.id" class="toast" role="status">{{ state.toast.text }}</div>
  </transition>
</template>
