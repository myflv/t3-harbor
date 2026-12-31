<script setup>
import { computed } from 'vue'
import { state, openModal, goPage, copyText, toast } from '../store.js'

const total = computed(() => state.envs.length)
const online = computed(() => state.envs.filter((e) => e.online).length)
const offline = computed(() => total.value - online.value)
const devices = computed(() => state.devices.length)

const activities = [
  { tone: 'blue', who: '林墨', text: '为 box1 签发了配对码', time: '刚刚' },
  { tone: 'green', who: 'MacBook Air', text: '在 box1 完成配对', time: '17 分钟前' },
  { tone: 'green', who: '书房主机', text: '重新上线，隧道已恢复', time: '2 小时前' },
  { tone: '', who: '林墨', text: '添加了主机 nas-docker', time: '3 天前' },
]
</script>

<template>
  <section class="page" :class="{ active: state.page === 'overview' }" id="page-overview">
    <div class="page-head">
      <div class="page-head-text">
        <h1>概览</h1>
        <p>你的环境在线情况、已配对设备与最近活动</p>
      </div>
      <div class="page-head-actions">
        <button class="btn" type="button" @click="toast('已刷新概览')"><svg class="ic"><use href="#i-refresh" /></svg>刷新</button>
        <button class="btn btn-primary" type="button" @click="openModal({ kind: 'addhost' })">
          <svg class="ic"><use href="#i-plus" /></svg>添加主机
        </button>
      </div>
    </div>

    <div class="kpis">
      <div class="kpi">
        <div class="kpi-top"><span class="kpi-label">环境</span><span class="kpi-icon"><svg class="ic"><use href="#i-server" /></svg></span></div>
        <div class="kpi-value">{{ total }}</div>
        <div class="kpi-meta">{{ online }} 个在线 · {{ offline }} 个离线</div>
      </div>
      <div class="kpi">
        <div class="kpi-top"><span class="kpi-label">已配对设备</span><span class="kpi-icon"><svg class="ic"><use href="#i-devices" /></svg></span></div>
        <div class="kpi-value">{{ devices }}</div>
        <div class="kpi-meta">每台一份 30 天会话</div>
      </div>
      <div class="kpi">
        <div class="kpi-top"><span class="kpi-label">在线主机</span><span class="kpi-icon"><svg class="ic"><use href="#i-clock" /></svg></span></div>
        <div class="kpi-value">{{ online }}<span class="kpi-slash">/</span>{{ total }}</div>
        <div class="kpi-meta">隧道连接正常</div>
      </div>
    </div>

    <div class="grid two-one">
      <section class="card">
        <div class="card-head">
          <div class="card-title"><h2>环境</h2><p>主机上的 t3code 实例，按子域名区分</p></div>
          <button class="btn btn-sm btn-ghost" type="button" @click="goPage('envs')">
            查看全部<svg class="ic"><use href="#i-arrow-right" /></svg>
          </button>
        </div>
        <div class="table-wrap">
          <table class="data">
            <thead>
              <tr><th>环境</th><th>访问地址</th><th>状态</th><th class="num">设备</th><th>最近活动</th></tr>
            </thead>
            <tbody>
              <tr v-for="env in state.envs" :key="env.name">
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
              </tr>
              <tr v-if="!state.envs.length">
                <td colspan="5" class="table-empty">还没有环境，点击「添加主机」接入第一台主机。</td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>

      <section class="card hub-card">
        <div class="card-head">
          <div class="card-title"><h2>连接状态</h2><p>隧道与配对服务</p></div>
          <span class="badge ok"><i class="dot ok"></i>正常</span>
        </div>
        <div class="hub-addr">
          <code>https://connect.t3.example.com:18443</code>
          <button class="icon-btn icon-btn-sm" type="button" aria-label="复制地址" @click="copyText('https://connect.t3.example.com:18443')">
            <svg class="ic"><use href="#i-copy" /></svg>
          </button>
        </div>
        <div class="hub-stats">
          <div><span>在线环境</span><strong>{{ online }} / {{ total }}</strong><small>隧道连接正常</small></div>
          <div><span>最近配对</span><strong>刚刚</strong><small>box1 · 书房主机</small></div>
        </div>
        <button class="btn btn-block" type="button" @click="goPage('envs')">
          配对新设备<svg class="ic"><use href="#i-arrow-right" /></svg>
        </button>
      </section>
    </div>

    <div class="grid two">
      <section class="card">
        <div class="card-head">
          <div class="card-title"><h2>最近活动</h2></div>
          <button class="btn btn-sm btn-ghost" type="button" @click="goPage('audit')">查看全部</button>
        </div>
        <ul class="feed">
          <li v-for="(a, i) in activities" :key="i">
            <span class="feed-dot" :class="a.tone"></span>
            <div class="feed-body">
              <p><strong>{{ a.who }}</strong> {{ a.text }}</p>
              <time>{{ a.time }}</time>
            </div>
          </li>
        </ul>
      </section>

      <section class="card">
        <div class="card-head">
          <div class="card-title"><h2>提醒</h2></div>
          <span class="count-pill">2</span>
        </div>
        <ul class="notes">
          <li class="note">
            <span class="note-icon warn"><svg class="ic"><use href="#i-alert" /></svg></span>
            <div class="note-body">
              <strong>box2 已离线 18 分钟</strong>
              <p>t3code 仍在主机本地运行，重连后隧道自动恢复，无需重新配对。</p>
            </div>
          </li>
          <li class="note">
            <span class="note-icon"><svg class="ic"><use href="#i-devices" /></svg></span>
            <div class="note-body">
              <strong>iPhone 15 的会话 7 天后到期</strong>
              <p>位于 box1。到期后重新扫码配对即可，不影响其他设备和环境。</p>
            </div>
          </li>
        </ul>
      </section>
    </div>
  </section>
</template>
