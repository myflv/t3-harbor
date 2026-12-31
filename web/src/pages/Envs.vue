<script setup>
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { state, openModal, copyText, removeEnv, toast, closeModal } from '../store.js'

const query = ref('')
const filter = ref('all')
const menuFor = ref(null)

const onlineCount = computed(() => state.envs.filter((e) => e.online).length)
const offlineCount = computed(() => state.envs.length - onlineCount.value)

const rows = computed(() => {
  const q = query.value.trim().toLowerCase()
  return state.envs.filter((env) => {
    if (filter.value === 'online' && !env.online) return false
    if (filter.value === 'offline' && env.online) return false
    if (!q) return true
    return `${env.name} ${env.host} ${env.addr}`.toLowerCase().includes(q)
  })
})

function toggleMenu(name) {
  menuFor.value = menuFor.value === name ? null : name
}

function copyAddr(env) {
  menuFor.value = null
  copyText(`https://${env.addr}:18443`)
}

function askRemove(env) {
  menuFor.value = null
  openModal({
    kind: 'confirm',
    title: '移除环境',
    message: `移除 ${env.name} 后，它的访问地址和配对二维码会立即失效。主机上的 t3code 与数据不会被删除，之后可以重新接入。`,
    confirmText: '移除环境',
    tone: 'danger',
    onConfirm: () => {
      removeEnv(env.name)
      toast(`已移除环境 ${env.name}`)
    },
  })
}

function onDocClick() {
  if (menuFor.value) menuFor.value = null
}

onMounted(() => document.addEventListener('click', onDocClick))
onBeforeUnmount(() => document.removeEventListener('click', onDocClick))
</script>

<template>
  <section class="page" :class="{ active: state.page === 'envs' }" id="page-envs">
    <div class="page-head">
      <div class="page-head-text">
        <h1>环境</h1>
        <p>每台主机上的一个 t3code 实例，对应一个独立子域名。主机端常驻托管 t3code，断线后自动重连。</p>
      </div>
      <div class="page-head-actions">
        <button class="btn btn-primary" type="button" @click="openModal({ kind: 'addhost' })">
          <svg class="ic"><use href="#i-plus" /></svg>添加主机
        </button>
      </div>
    </div>

    <section class="card">
      <div class="toolbar">
        <div class="search-box">
          <svg class="ic"><use href="#i-search" /></svg>
          <input v-model="query" type="text" placeholder="搜索环境、主机或域名" aria-label="搜索环境" />
        </div>
        <div class="seg" role="group" aria-label="按状态筛选">
          <button class="seg-btn" :class="{ active: filter === 'all' }" type="button" @click="filter = 'all'">
            全部<em>{{ state.envs.length }}</em>
          </button>
          <button class="seg-btn" :class="{ active: filter === 'online' }" type="button" @click="filter = 'online'">
            在线<em>{{ onlineCount }}</em>
          </button>
          <button class="seg-btn" :class="{ active: filter === 'offline' }" type="button" @click="filter = 'offline'">
            离线<em>{{ offlineCount }}</em>
          </button>
        </div>
      </div>
      <div class="table-wrap">
        <table class="data">
          <thead>
            <tr><th>环境</th><th>访问地址</th><th>状态</th><th class="num">设备</th><th>最近活动</th><th class="right">操作</th></tr>
          </thead>
          <tbody>
            <tr v-for="env in rows" :key="env.name" :data-env="env.name">
              <td>
                <div class="cell-main">
                  <span class="cell-icon"><svg class="ic"><use href="#i-server" /></svg></span>
                  <span class="cell-text"><strong>{{ env.name }}</strong><small>{{ env.host }}</small></span>
                </div>
              </td>
              <td><code class="addr">{{ env.addr }}</code></td>
              <td>
                <span v-if="env.online" class="badge ok"><i class="dot ok"></i>在线</span>
                <span v-else class="badge warn"><i class="dot warn"></i>离线</span>
              </td>
              <td class="num">{{ env.devices }}</td>
              <td class="dim">{{ env.last }}</td>
              <td class="right">
                <button class="btn btn-sm" type="button" :aria-label="`配对 ${env.name}`" @click="openModal({ kind: 'pair', env })">
                  <svg class="ic"><use href="#i-qr" /></svg>配对
                </button>
                <div class="row-menu-wrap">
                  <button
                    class="icon-btn icon-btn-sm"
                    type="button"
                    :aria-label="`${env.name} 的更多操作`"
                    :aria-expanded="menuFor === env.name"
                    @click.stop="toggleMenu(env.name)"
                  >
                    <svg class="ic"><use href="#i-more" /></svg>
                  </button>
                  <div v-if="menuFor === env.name" class="row-menu" role="menu" @click.stop>
                    <button role="menuitem" type="button" @click="copyAddr(env)">复制访问地址</button>
                    <button role="menuitem" class="danger" type="button" @click="askRemove(env)">移除环境</button>
                  </div>
                </div>
              </td>
            </tr>
            <tr v-if="!rows.length">
              <td colspan="6" class="table-empty">没有匹配的环境。</td>
            </tr>
          </tbody>
        </table>
      </div>
      <div class="table-foot">
        <span>共 {{ state.envs.length }} 个环境 · {{ onlineCount }} 个在线</span>
        <span>仅显示你名下的环境</span>
      </div>
    </section>

    <div class="hint-grid">
      <div class="hint">
        <span class="hint-k">配对方式</span>
        <span class="hint-v">每台设备各自扫码，一码一用，5 分钟内有效</span>
      </div>
      <div class="hint">
        <span class="hint-k">断线重连</span>
        <span class="hint-v">主机端自动重连，t3code 与数据不受影响</span>
      </div>
      <div class="hint">
        <span class="hint-k">数据位置</span>
        <span class="hint-v">会话、工作区与 Git 仓库都留在主机本地</span>
      </div>
    </div>
  </section>
</template>
