<script setup>
import { computed, ref } from 'vue'
import {
  daysLeft,
  deviceIcon,
  fmtDate,
  fmtDateTime,
  fmtRelative,
  openConfirm,
  revokeDevice,
  state,
  toast,
} from '../store.js'

const query = ref('')
const filter = ref('all')

function statusOf(d) {
  if (d.stale) return { cls: 'warn', text: '主机离线' }
  if (d.connected) return { cls: 'ok', text: '在线' }
  return { cls: '', text: '离线' }
}

function subline(d) {
  return [d.os, d.browser, d.ip].filter(Boolean).join(' · ')
}

const counts = computed(() => ({
  all: state.devices.length,
  online: state.devices.filter((d) => d.online).length,
  expiring: state.devices.filter((d) => daysLeft(d.expiresAt) <= 7).length,
}))

const filtered = computed(() => {
  const q = query.value.trim().toLowerCase()
  return state.devices.filter((d) => {
    if (filter.value === 'online' && !d.online) return false
    if (filter.value === 'expiring' && daysLeft(d.expiresAt) > 7) return false
    if (!q) return true
    return [d.label, d.envName, d.hostName, d.os, d.browser, d.ip, d.userAgent]
      .filter(Boolean)
      .some((v) => String(v).toLowerCase().includes(q))
  })
})

function confirmRevoke(d) {
  openConfirm({
    title: `撤销设备 ${d.label}`,
    message: `撤销后，这台设备需要重新扫码配对才能访问环境 ${d.envName}；其他设备不受影响。`,
    confirmText: '撤销会话',
    tone: 'danger',
    onConfirm: async () => {
      await revokeDevice(d.envId, d.id)
      toast(`已撤销设备 ${d.label}`)
    },
  })
}
</script>

<template>
  <div class="page active">
    <div class="page-head">
      <div class="page-head-text">
        <h1>设备</h1>
        <p>每次扫码配对都会在 t3code 中生成一个设备会话，默认 30 天有效。可以逐台撤销，撤销后只影响该设备。</p>
      </div>
      <div class="page-head-actions">
        <button class="btn" type="button" @click="state.palette = true">
          <svg class="ic"><use href="#i-qr" /></svg>配对设备
        </button>
      </div>
    </div>

    <div class="card">
      <div class="toolbar">
        <div class="search-box">
          <svg class="ic"><use href="#i-search" /></svg>
          <input v-model="query" type="text" placeholder="搜索设备、环境或 IP…" autocomplete="off" spellcheck="false" />
        </div>
        <div class="seg">
          <button class="seg-btn" :class="{ active: filter === 'all' }" type="button" @click="filter = 'all'">
            全部<em>{{ counts.all }}</em>
          </button>
          <button class="seg-btn" :class="{ active: filter === 'online' }" type="button" @click="filter = 'online'">
            在线<em>{{ counts.online }}</em>
          </button>
          <button class="seg-btn" :class="{ active: filter === 'expiring' }" type="button" @click="filter = 'expiring'">
            7 天内到期<em>{{ counts.expiring }}</em>
          </button>
        </div>
      </div>

      <div v-if="filtered.length" class="table-wrap">
        <table class="data">
          <thead>
            <tr>
              <th>设备</th>
              <th>环境</th>
              <th>主机</th>
              <th>最近活跃</th>
              <th>到期</th>
              <th>状态</th>
              <th class="right">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="d in filtered" :key="d.envId + ':' + d.id">
              <td>
                <div class="cell-main">
                  <span class="cell-icon"><svg class="ic"><use :href="'#i-' + deviceIcon(d)" /></svg></span>
                  <div class="cell-text">
                    <strong>{{ d.label }}</strong>
                    <small :title="d.userAgent">{{ subline(d) || '未知设备' }}</small>
                  </div>
                </div>
              </td>
              <td>
                <div class="cell-stack">
                  <span>{{ d.envName }}</span>
                </div>
              </td>
              <td>{{ d.hostName || '—' }}</td>
              <td>
                <div class="cell-stack">
                  <span>{{ d.connected ? '当前在线' : fmtRelative(d.lastConnectedAt || d.issuedAt) }}</span>
                  <small class="dim">配对于 {{ fmtDate(d.issuedAt) }}</small>
                </div>
              </td>
              <td>
                <div class="cell-stack">
                  <span>{{ fmtDateTime(d.expiresAt) }}</span>
                  <small>
                    <span class="badge" :class="daysLeft(d.expiresAt) <= 7 ? 'warn' : ''" style="height: 19px; padding: 0 6px; font-size: 10.5px">
                      剩余 {{ daysLeft(d.expiresAt) }} 天
                    </span>
                  </small>
                </div>
              </td>
              <td>
                <span class="badge" :class="statusOf(d).cls">
                  <span class="dot" :class="statusOf(d).cls"></span>{{ statusOf(d).text }}
                </span>
              </td>
              <td class="right">
                <button class="btn btn-sm btn-danger-quiet" type="button" @click="confirmRevoke(d)">撤销</button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <div v-else-if="state.devices.length" class="table-empty">没有匹配的设备</div>
      <div v-else class="table-empty">
        <p>还没有配对设备。选择一个在线环境生成配对二维码，然后用手机扫码即可。</p>
      </div>

      <div class="table-foot">
        <span>共 {{ counts.all }} 台设备，{{ counts.online }} 台在线</span>
        <span>会话有效期 30 天 · 一码一用</span>
      </div>
    </div>
  </div>
</template>
