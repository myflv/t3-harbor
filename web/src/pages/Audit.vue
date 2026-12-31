<script setup>
import { computed, onMounted, ref } from 'vue'
import { fmtDateTime, refreshAudit, state, toast } from '../store.js'

const query = ref('')
const filter = ref('all')
const refreshing = ref(false)

const counts = computed(() => ({
  all: state.audit.length,
  ok: state.audit.filter((e) => e.result === 'ok').length,
  fail: state.audit.filter((e) => e.result !== 'ok').length,
}))

const filtered = computed(() => {
  const q = query.value.trim().toLowerCase()
  return state.audit.filter((e) => {
    if (filter.value === 'ok' && e.result !== 'ok') return false
    if (filter.value === 'fail' && e.result === 'ok') return false
    if (!q) return true
    return [e.actorName, e.action, e.target, e.detail, e.ip, e.result]
      .filter(Boolean)
      .some((v) => String(v).toLowerCase().includes(q))
  })
})

async function reload() {
  if (refreshing.value) return
  refreshing.value = true
  try {
    await refreshAudit()
    toast('审计日志已刷新')
  } catch (err) {
    toast(err?.message || '刷新失败')
  } finally {
    refreshing.value = false
  }
}

onMounted(() => {
  refreshAudit().catch(() => {})
})

function stamp() {
  const d = new Date()
  const p = (n) => String(n).padStart(2, '0')
  return `${d.getFullYear()}${p(d.getMonth() + 1)}${p(d.getDate())}-${p(d.getHours())}${p(d.getMinutes())}`
}

function download(name, content, type) {
  const blob = new Blob([content], { type })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = name
  document.body.appendChild(a)
  a.click()
  document.body.removeChild(a)
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

function exportJSON() {
  download(`t3harbor-audit-${stamp()}.json`, JSON.stringify(filtered.value, null, 2), 'application/json;charset=utf-8')
  toast(`已导出 ${filtered.value.length} 条记录`)
}

function csvCell(v) {
  const s = String(v ?? '')
  if (/[",\n\r]/.test(s)) return `"${s.replace(/"/g, '""')}"`
  return s
}

function exportCSV() {
  const head = ['时间', '操作人', '操作', '对象', '详情', 'IP', '结果']
  const lines = [head.join(',')]
  for (const e of filtered.value) {
    lines.push(
      [
        fmtDateTime(e.createdAt),
        e.actorName,
        e.action,
        e.target,
        e.detail || '',
        e.ip,
        e.result === 'ok' ? '成功' : '失败',
      ]
        .map(csvCell)
        .join(','),
    )
  }
  download(`t3harbor-audit-${stamp()}.csv`, '\ufeff' + lines.join('\r\n'), 'text/csv;charset=utf-8')
  toast(`已导出 ${filtered.value.length} 条记录`)
}
</script>

<template>
  <div class="page active">
    <div class="page-head">
      <div class="page-head-text">
        <h1>审计日志</h1>
        <p>记录登录、用户管理、主机与环境变更、配对签发和设备撤销等关键操作。日志保留 90 天，面板展示最近 200 条。</p>
      </div>
      <div class="page-head-actions">
        <button class="btn" type="button" :disabled="refreshing" @click="reload">
          <svg class="ic"><use href="#i-refresh" /></svg>{{ refreshing ? '刷新中…' : '刷新' }}
        </button>
        <button class="btn" type="button" @click="exportCSV">
          <svg class="ic"><use href="#i-list" /></svg>导出 CSV
        </button>
        <button class="btn" type="button" @click="exportJSON">
          <svg class="ic"><use href="#i-terminal" /></svg>导出 JSON
        </button>
      </div>
    </div>

    <div class="card">
      <div class="toolbar">
        <div class="search-box">
          <svg class="ic"><use href="#i-search" /></svg>
          <input v-model="query" type="text" placeholder="搜索操作人、操作、对象或 IP…" autocomplete="off" spellcheck="false" />
        </div>
        <div class="seg">
          <button class="seg-btn" :class="{ active: filter === 'all' }" type="button" @click="filter = 'all'">
            全部<em>{{ counts.all }}</em>
          </button>
          <button class="seg-btn" :class="{ active: filter === 'ok' }" type="button" @click="filter = 'ok'">
            成功<em>{{ counts.ok }}</em>
          </button>
          <button class="seg-btn" :class="{ active: filter === 'fail' }" type="button" @click="filter = 'fail'">
            失败<em>{{ counts.fail }}</em>
          </button>
        </div>
      </div>

      <div v-if="filtered.length" class="table-wrap">
        <table class="data">
          <thead>
            <tr>
              <th>时间</th>
              <th>操作人</th>
              <th>操作</th>
              <th>对象</th>
              <th>详情</th>
              <th>IP</th>
              <th class="right">结果</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="e in filtered" :key="e.id">
              <td class="dim" style="white-space: nowrap">{{ fmtDateTime(e.createdAt) }}</td>
              <td>{{ e.actorName || '系统' }}</td>
              <td>{{ e.action }}</td>
              <td><code v-if="e.target" class="inline-code">{{ e.target }}</code><span v-else class="dim">—</span></td>
              <td class="dim audit-detail">{{ e.detail || '—' }}</td>
              <td class="dim">{{ e.ip || '—' }}</td>
              <td class="right">
                <span class="badge" :class="e.result === 'ok' ? 'ok' : 'bad'">
                  <span class="dot" :class="e.result === 'ok' ? 'ok' : 'bad'"></span>{{ e.result === 'ok' ? '成功' : '失败' }}
                </span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <div v-else-if="state.audit.length" class="table-empty">没有匹配的记录</div>
      <div v-else class="table-empty">暂无审计记录</div>

      <div class="table-foot">
        <span>共 {{ counts.all }} 条记录，当前显示 {{ filtered.length }} 条</span>
        <span>保留 90 天</span>
      </div>
    </div>
  </div>
</template>
