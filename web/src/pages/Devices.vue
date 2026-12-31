<script setup>
import { computed, ref } from 'vue'
import { state, openModal, removeDevice, toast } from '../store.js'

const query = ref('')

const rows = computed(() => {
  const q = query.value.trim().toLowerCase()
  if (!q) return state.devices
  return state.devices.filter((d) => `${d.name} ${d.env} ${d.host}`.toLowerCase().includes(q))
})

function askRevoke(device) {
  openModal({
    kind: 'confirm',
    title: '撤销设备会话',
    message: `撤销后 ${device.name} 需要重新扫码配对才能访问 ${device.env}，不影响同一环境下的其他设备。`,
    confirmText: '撤销会话',
    tone: 'danger',
    onConfirm: () => {
      removeDevice(device.id)
      toast(`已撤销 ${device.name} 的会话`)
    },
  })
}
</script>

<template>
  <section class="page" :class="{ active: state.page === 'devices' }" id="page-devices">
    <div class="page-head">
      <div class="page-head-text">
        <h1>设备</h1>
        <p>每台设备在配对时获得一份独立会话，有效期 30 天。撤销只影响该设备，不影响同一环境下的其他设备。</p>
      </div>
    </div>

    <section class="card">
      <div class="toolbar">
        <div class="search-box">
          <svg class="ic"><use href="#i-search" /></svg>
          <input v-model="query" type="text" placeholder="搜索设备或所属环境" aria-label="搜索设备" />
        </div>
        <span class="toolbar-note"><svg class="ic"><use href="#i-clock" /></svg>会话默认有效期 30 天</span>
      </div>
      <div class="table-wrap">
        <table class="data">
          <thead>
            <tr><th>设备</th><th>所属环境</th><th>配对时间</th><th>最近活跃</th><th>会话到期</th><th class="right">操作</th></tr>
          </thead>
          <tbody>
            <tr v-for="d in rows" :key="d.id">
              <td>
                <div class="cell-main">
                  <span class="cell-icon"><svg class="ic"><use :href="'#i-' + d.icon" /></svg></span>
                  <span class="cell-text"><strong>{{ d.name }}</strong><small>会话由 t3code 签发</small></span>
                </div>
              </td>
              <td>
                <div class="cell-stack"><code class="addr">{{ d.env }}</code><small class="dim">{{ d.host }}</small></div>
              </td>
              <td class="dim">{{ d.paired }}</td>
              <td class="dim">{{ d.last }}</td>
              <td>
                <div class="cell-stack"><span class="num-plain">{{ d.expires }}</span><small class="dim">{{ d.left }}</small></div>
              </td>
              <td class="right">
                <button class="btn btn-sm btn-quiet" type="button" @click="askRevoke(d)">撤销</button>
              </td>
            </tr>
            <tr v-if="!rows.length">
              <td colspan="6" class="table-empty">没有匹配的设备。设备只会在扫码配对成功后出现在这里。</td>
            </tr>
          </tbody>
        </table>
      </div>
      <div class="table-foot">
        <span>共 {{ state.devices.length }} 台设备</span>
        <span>显示你名下环境的设备</span>
      </div>
    </section>
  </section>
</template>
