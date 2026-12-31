<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import {
  copyText,
  openConfirm,
  openModal,
  removeEnv,
  setEnvDesired,
  state,
  toast,
} from '../store.js'

const query = ref('')
const filter = ref('all')
const menuId = ref('')
const busyId = ref('')

const counts = computed(() => {
  const envs = state.envs
  return {
    all: envs.length,
    online: envs.filter((e) => e.online).length,
    offline: envs.filter((e) => !e.online).length,
  }
})

const filtered = computed(() => {
  const q = query.value.trim().toLowerCase()
  return state.envs.filter((e) => {
    if (filter.value === 'online' && !e.online) return false
    if (filter.value === 'offline' && e.online) return false
    if (!q) return true
    return [e.name, e.hostName, e.url, e.addr, e.ownerName, e.mode]
      .filter(Boolean)
      .some((v) => String(v).toLowerCase().includes(q))
  })
})

function statusOf(e) {
  if (!e.hostOnline) return { cls: 'warn', text: '主机离线' }
  if (!e.desiredRunning) return { cls: '', text: '已停止' }
  if (!e.running) return { cls: 'warn', text: '启动中' }
  return { cls: 'ok', text: '运行中' }
}

function toggleMenu(id) {
  menuId.value = menuId.value === id ? '' : id
}

function onWindowClick() {
  menuId.value = ''
}

function openPair(e) {
  menuId.value = ''
  openModal({ kind: 'pair', envId: e.id, envName: e.name })
}

async function toggleRun(e) {
  if (busyId.value) return
  const next = !e.desiredRunning
  busyId.value = e.id
  try {
    const updated = await setEnvDesired(e.id, next)
    toast(next ? `已请求启动环境 ${e.name}` : `已请求停止环境 ${e.name}`)
    if (!next && updated) {
      // Nothing else to do; polling will settle the final state.
    }
  } catch (err) {
    toast(err?.message || '操作失败')
  } finally {
    busyId.value = ''
  }
}

function confirmRemove(e) {
  menuId.value = ''
  openConfirm({
    title: `移除环境 ${e.name}`,
    message: `移除后，主机上将停止对应的 t3code 进程，但数据目录会保留；已配对的设备将无法再访问 ${e.url || e.name}。`,
    confirmText: '移除环境',
    tone: 'danger',
    onConfirm: async () => {
      await removeEnv(e.id)
      toast(`已移除环境 ${e.name}`)
    },
  })
}

async function copyAddr(e) {
  menuId.value = ''
  await copyText(e.url || e.addr || '')
}

function openExternal(e) {
  menuId.value = ''
  window.open(e.url, '_blank', 'noopener')
}

onMounted(() => window.addEventListener('click', onWindowClick))
onBeforeUnmount(() => window.removeEventListener('click', onWindowClick))
</script>

<template>
  <div class="page active">
    <div class="page-head">
      <div class="page-head-text">
        <h1>环境</h1>
        <p>每个环境对应一个子域名和主机上的一个 t3code 实例。托管模式由 agent 启动和守护进程，附着模式接入已有实例。</p>
      </div>
      <div class="page-head-actions">
        <button class="btn btn-primary" type="button" @click="openModal({ kind: 'addenv' })">
          <svg class="ic"><use href="#i-plus" /></svg>添加环境
        </button>
      </div>
    </div>

    <div class="card">
      <div class="toolbar">
        <div class="search-box">
          <svg class="ic"><use href="#i-search" /></svg>
          <input v-model="query" type="text" placeholder="搜索环境、主机或地址…" autocomplete="off" spellcheck="false" />
        </div>
        <div class="seg">
          <button class="seg-btn" :class="{ active: filter === 'all' }" type="button" @click="filter = 'all'">
            全部<em>{{ counts.all }}</em>
          </button>
          <button class="seg-btn" :class="{ active: filter === 'online' }" type="button" @click="filter = 'online'">
            运行中<em>{{ counts.online }}</em>
          </button>
          <button class="seg-btn" :class="{ active: filter === 'offline' }" type="button" @click="filter = 'offline'">
            未运行<em>{{ counts.offline }}</em>
          </button>
        </div>
      </div>

      <div v-if="filtered.length" class="table-wrap">
        <table class="data">
          <thead>
            <tr>
              <th>环境</th>
              <th>主机</th>
              <th>状态</th>
              <th class="num">设备</th>
              <th class="right">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="e in filtered" :key="e.id">
              <td>
                <div class="cell-text">
                  <strong>{{ e.name }}</strong>
                  <small>
                    {{ e.url || e.addr || '未配置访问域名' }}
                    <template v-if="state.user?.role === 'admin' && e.ownerName"> · {{ e.ownerName }}</template>
                  </small>
                  <small>{{ e.mode === 'managed' ? '托管' : '附着' }}<template v-if="e.port"> · 端口 {{ e.port }}</template></small>
                </div>
              </td>
              <td>
                <div class="cell-stack">
                  <span>{{ e.hostName || '—' }}</span>
                  <small class="dim">{{ e.hostOnline ? '在线' : '离线' }}</small>
                </div>
              </td>
              <td>
                <span class="badge" :class="statusOf(e).cls">
                  <span class="dot" :class="statusOf(e).cls"></span>{{ statusOf(e).text }}
                </span>
                <div v-if="e.lastError" class="field-error" style="margin-top: 4px; max-width: 260px; white-space: normal">
                  {{ e.lastError }}
                </div>
              </td>
              <td class="num">{{ e.deviceCount }}</td>
              <td class="right">
                <div class="row-actions">
                  <button
                    class="btn btn-sm btn-primary"
                    type="button"
                    :disabled="!e.online"
                    :title="e.online ? '生成一次性配对二维码' : '环境当前不可用'"
                    @click="openPair(e)"
                  >
                    <svg class="ic"><use href="#i-qr" /></svg>配对
                  </button>
                  <button
                    class="btn btn-sm"
                    type="button"
                    :disabled="!e.hostOnline || busyId === e.id"
                    :title="e.hostOnline ? (e.desiredRunning ? '停止这个环境' : '启动这个环境') : '主机离线'"
                    @click="toggleRun(e)"
                  >
                    {{ e.desiredRunning ? '停止' : '启动' }}
                  </button>
                  <span class="row-menu-wrap" @click.stop>
                    <button class="icon-btn icon-btn-sm" type="button" aria-label="更多操作" @click="toggleMenu(e.id)">
                      <svg class="ic"><use href="#i-more" /></svg>
                    </button>
                    <div v-if="menuId === e.id" class="row-menu">
                      <button v-if="e.url" type="button" @click="copyAddr(e)">复制访问地址</button>
                      <button v-if="e.url" type="button" @click="openExternal(e)">在新标签页打开</button>
                      <button class="danger" type="button" @click="confirmRemove(e)">移除环境</button>
                    </div>
                  </span>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <div v-else-if="state.envs.length" class="table-empty">没有匹配的环境</div>
      <div v-else class="table-empty">
        <p>还没有环境。先添加一台主机并运行 agent，然后在这里创建第一个环境。</p>
        <div style="margin-top: 12px; display: flex; gap: 8px; justify-content: center">
          <button class="btn btn-sm" type="button" @click="openModal({ kind: 'addhost' })">添加主机</button>
          <button class="btn btn-primary btn-sm" type="button" @click="openModal({ kind: 'addenv' })">
            <svg class="ic"><use href="#i-plus" /></svg>添加环境
          </button>
        </div>
      </div>

      <div class="table-foot">
        <span>共 {{ counts.all }} 个环境，{{ counts.online }} 个运行中</span>
        <span>单端口分流：<code>&lt;环境&gt;.{{ state.meta?.domain || '你的域名' }}</code></span>
      </div>
    </div>
  </div>
</template>
