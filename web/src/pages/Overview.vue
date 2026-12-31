<script setup>
import { computed } from 'vue'
import {
  copyText,
  fmtDateTime,
  fmtRelative,
  goPage,
  openModal,
  state,
} from '../store.js'

const isAdmin = computed(() => state.user?.role === 'admin')
const overview = computed(() => state.overview)
const counts = computed(() => overview.value?.counts || {
  envs: 0, envsOnline: 0, hosts: 0, hostsOnline: 0, devices: 0, devicesExpiring: 0,
})
const alerts = computed(() => overview.value?.alerts || [])
const recent = computed(() => overview.value?.recentAudit || [])
const lastPair = computed(() => overview.value?.lastPair || null)
const topEnvs = computed(() => state.envs.slice(0, 8))
const consoleUrl = computed(() => state.meta?.consoleUrl || window.location.origin)
const selfSigned = computed(() => (state.meta?.tlsMode || 'selfsigned') === 'selfsigned' && (state.meta?.hasDomain || false))

function envStatus(e) {
  if (!e.hostOnline) return { cls: 'warn', text: '主机离线' }
  if (!e.desiredRunning) return { cls: '', text: '已停止' }
  if (!e.running) return { cls: 'warn', text: '启动中' }
  return { cls: 'ok', text: '运行中' }
}

function openPair(e) {
  openModal({ kind: 'pair', envId: e.id, envName: e.name })
}
</script>

<template>
  <div class="page active">
    <div class="page-head">
      <div class="page-head-text">
        <h1>概览</h1>
        <p>欢迎回来，{{ state.user?.name }}。这里汇总了你名下的主机、环境与已配对设备。</p>
      </div>
      <div class="page-head-actions">
        <button class="btn" type="button" @click="openModal({ kind: 'addhost' })">
          <svg class="ic"><use href="#i-plus" /></svg>添加主机
        </button>
        <button class="btn btn-primary" type="button" @click="openModal({ kind: 'addenv' })">
          <svg class="ic"><use href="#i-plus" /></svg>添加环境
        </button>
      </div>
    </div>

    <div v-for="(a, i) in alerts" :key="i" class="callout" :class="a.tone">
      <svg class="ic"><use href="#i-alert" /></svg>
      <div class="callout-body">
        <strong>{{ a.title }}</strong>
        <span>{{ a.body }}</span>
      </div>
    </div>

    <div v-if="lastPair" class="note-inline" style="margin: 0 0 16px">
      <svg class="ic"><use href="#i-qr" /></svg>
      <span>
        最近一次配对：环境 <strong>{{ lastPair.envName }}</strong>
        · 设备标签 {{ lastPair.label || '未填写' }}
        · {{ fmtDateTime(lastPair.expiresAt) }} 到期
      </span>
    </div>

    <div class="kpis">
      <div class="kpi">
        <div class="kpi-top">
          <span class="kpi-label">在线环境</span>
          <span class="kpi-icon"><svg class="ic"><use href="#i-server" /></svg></span>
        </div>
        <div class="kpi-value">{{ counts.envsOnline }}<span class="kpi-slash">/</span>{{ counts.envs }}</div>
        <div class="kpi-meta">共 {{ counts.envs }} 个环境，{{ counts.envsOnline }} 个正在对外提供服务</div>
      </div>
      <div class="kpi">
        <div class="kpi-top">
          <span class="kpi-label">在线主机</span>
          <span class="kpi-icon"><svg class="ic"><use href="#i-monitor" /></svg></span>
        </div>
        <div class="kpi-value">{{ counts.hostsOnline }}<span class="kpi-slash">/</span>{{ counts.hosts }}</div>
        <div class="kpi-meta">agent 主动出站连接，断线后自动重连</div>
      </div>
      <div class="kpi">
        <div class="kpi-top">
          <span class="kpi-label">已配对设备</span>
          <span class="kpi-icon"><svg class="ic"><use href="#i-devices" /></svg></span>
        </div>
        <div class="kpi-value">{{ counts.devices }}</div>
        <div class="kpi-meta" :class="{ 'kpi-warn': counts.devicesExpiring > 0 }">
          {{ counts.devicesExpiring > 0 ? `${counts.devicesExpiring} 台将在 7 天内到期` : '会话 30 天有效，可单独撤销' }}
        </div>
      </div>
    </div>

    <div class="grid two-one">
      <div class="card">
        <div class="card-head">
          <div class="card-title">
            <h2>环境</h2>
            <p>每个环境是一个独立子域名，指向主机上的一个 t3code 实例。</p>
          </div>
          <button class="btn btn-sm" type="button" @click="goPage('envs')">
            全部环境<svg class="ic"><use href="#i-arrow-right" /></svg>
          </button>
        </div>
        <div v-if="topEnvs.length" class="table-wrap">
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
              <tr v-for="e in topEnvs" :key="e.id">
                <td>
                  <div class="cell-text">
                    <strong>{{ e.name }}</strong>
                    <small>{{ e.url || e.addr || '未配置访问域名' }}</small>
                  </div>
                </td>
                <td>
                  <div class="cell-stack">
                    <span>{{ e.hostName || '—' }}</span>
                    <small class="dim">{{ e.hostOnline ? '在线' : '离线' }}</small>
                  </div>
                </td>
                <td>
                  <span class="badge" :class="envStatus(e).cls">
                    <span class="dot" :class="envStatus(e).cls"></span>{{ envStatus(e).text }}
                  </span>
                </td>
                <td class="num">{{ e.deviceCount }}</td>
                <td class="right">
                  <button class="btn btn-sm" type="button" :disabled="!e.online" @click="openPair(e)">
                    <svg class="ic"><use href="#i-qr" /></svg>配对
                  </button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <div v-else class="table-empty">
          <p>还没有环境。先在主机上运行 agent，再创建一个环境。</p>
          <div style="margin-top: 12px">
            <button class="btn btn-primary btn-sm" type="button" @click="openModal({ kind: 'addenv' })">
              <svg class="ic"><use href="#i-plus" /></svg>添加环境
            </button>
          </div>
        </div>
      </div>

      <div class="side-stack">
        <div class="card hub-card">
          <div class="card-head">
            <div class="card-title">
              <h2>控制台</h2>
              <p>Hub 地址与访问入口</p>
            </div>
          </div>
          <div class="hub-addr">
            <code>{{ consoleUrl }}</code>
            <button class="icon-btn icon-btn-sm" type="button" aria-label="复制控制台地址" @click="copyText(consoleUrl)">
              <svg class="ic"><use href="#i-copy" /></svg>
            </button>
          </div>
          <div class="hub-stats">
            <div>
              <span>访问域名</span>
              <strong>{{ state.meta?.domain || '未配置' }}</strong>
              <small>{{ state.meta?.hasDomain ? '环境使用其子域名访问' : '配置域名后才能对外访问环境' }}</small>
            </div>
            <div>
              <span>环境地址示例</span>
              <strong class="mono-strong">{{ state.meta?.envExample ? state.meta.envExample.replace(/^https?:\/\//, '') : '—' }}</strong>
              <small>单端口 + Host 分流</small>
            </div>
          </div>
          <button class="btn btn-block" type="button" @click="state.palette = true">
            <svg class="ic"><use href="#i-search" /></svg>打开命令面板
          </button>
          <div v-if="isAdmin" style="margin: 10px 18px 0">
            <button class="btn btn-sm btn-block" type="button" @click="goPage('domain')">
              <svg class="ic"><use href="#i-globe" /></svg>域名与 HTTPS 设置
            </button>
          </div>
          <div v-if="selfSigned && isAdmin" class="note-inline" style="margin: 12px 18px 0">
            <svg class="ic"><use href="#i-shield" /></svg>
            <span>当前为自签证书。浏览器会提示不受信任，建议上传或申请受信任证书。</span>
          </div>
        </div>

        <div class="card">
          <div class="card-head">
            <div class="card-title">
              <h2>最近动态</h2>
              <p>你名下的最新操作</p>
            </div>
            <button v-if="isAdmin" class="btn btn-sm" type="button" @click="goPage('audit')">查看全部</button>
          </div>
          <ul v-if="recent.length" class="feed">
            <li v-for="entry in recent" :key="entry.id">
              <span class="feed-dot" :class="entry.result === 'ok' ? 'green' : 'blue'"></span>
              <div class="feed-body">
                <p>
                  <strong>{{ entry.actorName }}</strong> {{ entry.action }}
                  <code v-if="entry.target">{{ entry.target }}</code>
                </p>
                <time>{{ fmtRelative(entry.createdAt) }}<template v-if="entry.detail"> · {{ entry.detail }}</template></time>
              </div>
            </li>
          </ul>
          <div v-else class="table-empty">暂无操作记录</div>
        </div>
      </div>
    </div>

    <div class="hint-grid">
      <div class="hint">
        <span class="hint-k">单端口分流</span>
        <span class="hint-v">一个 HTTPS 端口同时承载控制台与所有环境：<code>connect.&lt;域名&gt;</code> 是面板，<code>&lt;环境&gt;.&lt;域名&gt;</code> 是 t3code。</span>
      </div>
      <div class="hint">
        <span class="hint-k">一码一用</span>
        <span class="hint-v">配对二维码默认 5 分钟内有效且只能使用一次；设备会话保持 30 天，不需要把密码交给任何人。</span>
      </div>
      <div class="hint">
        <span class="hint-k">设备级撤销</span>
        <span class="hint-v">每台配对设备都对应一个独立会话，可以逐个撤销；撤销后只影响那一台设备。</span>
      </div>
    </div>
  </div>
</template>
