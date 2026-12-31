<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { goPage, openModal, state } from '../store.js'

const query = ref('')
const active = ref(0)
const inputEl = ref(null)

const pages = [
  { key: 'overview', label: '概览', hint: '工作台', icon: 'grid' },
  { key: 'envs', label: '环境', hint: '子域名与 t3code 实例', icon: 'server' },
  { key: 'devices', label: '设备', hint: '已配对的会话', icon: 'devices' },
  { key: 'users', label: '用户', hint: '成员与权限', icon: 'users', admin: true },
  { key: 'domain', label: '域名与 HTTPS', hint: '访问域名、证书与 ACME', icon: 'globe', admin: true },
  { key: 'audit', label: '审计日志', hint: '操作记录', icon: 'list', admin: true },
]

const items = computed(() => {
  const isAdmin = state.user?.role === 'admin'
  const out = []
  for (const p of pages) {
    if (p.admin && !isAdmin) continue
    out.push({
      id: 'page:' + p.key,
      label: p.label,
      hint: `跳转到${p.hint}`,
      icon: p.icon,
      keywords: `${p.label} ${p.hint} ${p.key}`,
      run: () => goPage(p.key),
    })
  }
  out.push({
    id: 'action:addhost',
    label: '添加主机',
    hint: '生成接入令牌并在主机上运行 agent',
    icon: 'plus',
    keywords: '添加主机 host agent 新建',
    run: () => openModal({ kind: 'addhost' }),
  })
  out.push({
    id: 'action:addenv',
    label: '添加环境',
    hint: '在主机上托管或附着 t3code',
    icon: 'plus',
    keywords: '添加环境 env 子域名 新建',
    run: () => openModal({ kind: 'addenv' }),
  })
  if (isAdmin) {
    out.push({
      id: 'action:adduser',
      label: '添加用户',
      hint: '创建内建账号',
      icon: 'users',
      keywords: '添加用户 user 成员 管理员 新建',
      run: () => openModal({ kind: 'adduser' }),
    })
  }
  for (const env of state.envs) {
    out.push({
      id: 'env:' + env.id,
      label: `配对 ${env.name}`,
      hint: env.online ? `在线 · ${env.url || env.addr || '未配置域名'}` : '环境当前不可用，配对可能失败',
      icon: 'qr',
      keywords: `配对 pair 二维码 设备 ${env.name} ${env.url || ''}`,
      run: () => openModal({ kind: 'pair', envId: env.id, envName: env.name }),
    })
  }
  return out
})

const filtered = computed(() => {
  const q = query.value.trim().toLowerCase()
  if (!q) return items.value.slice(0, 30)
  const parts = q.split(/\s+/)
  return items.value
    .filter((item) => parts.every((part) => item.keywords.toLowerCase().includes(part) || item.label.toLowerCase().includes(part)))
    .slice(0, 30)
})

watch(query, () => {
  active.value = 0
})

function run(item) {
  if (!item) return
  state.palette = false
  item.run()
}

function onKeydown(e) {
  if (e.key === 'Escape') {
    e.preventDefault()
    state.palette = false
    return
  }
  if (e.key === 'ArrowDown') {
    e.preventDefault()
    if (filtered.value.length) active.value = (active.value + 1) % filtered.value.length
  } else if (e.key === 'ArrowUp') {
    e.preventDefault()
    if (filtered.value.length) active.value = (active.value - 1 + filtered.value.length) % filtered.value.length
  } else if (e.key === 'Enter') {
    e.preventDefault()
    run(filtered.value[active.value])
  }
}

onMounted(() => {
  nextTick(() => inputEl.value?.focus())
  window.addEventListener('keydown', onKeydown)
})
onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKeydown)
})
</script>

<template>
  <div class="modal-backdrop palette-backdrop" @mousedown.self="state.palette = false">
    <div class="palette" role="dialog" aria-modal="true" aria-label="命令面板">
      <div class="palette-input">
        <svg class="ic"><use href="#i-search" /></svg>
        <input ref="inputEl" v-model="query" type="text" placeholder="搜索页面、环境或操作…" autocomplete="off" spellcheck="false" />
        <kbd class="kbd">Esc</kbd>
      </div>
      <div v-if="filtered.length" class="palette-list">
        <button
          v-for="(item, idx) in filtered"
          :key="item.id"
          type="button"
          :class="{ active: idx === active }"
          @mouseenter="active = idx"
          @click="run(item)"
        >
          <span class="palette-item">
            <svg class="ic"><use :href="'#i-' + item.icon" /></svg>
            {{ item.label }}
          </span>
          <small>{{ item.hint }}</small>
        </button>
      </div>
      <div v-else class="palette-empty">没有匹配的结果</div>
    </div>
  </div>
</template>
