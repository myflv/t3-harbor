<script setup>
import { computed, ref } from 'vue'
import Modal from './Modal.vue'
import { closeModal, copyText, randomToken, toast } from '../store.js'

const token = ref(`hbr_${randomToken(24)}`)
const active = ref('linux')

const tabs = [
  {
    key: 'linux',
    label: 'Linux',
    cmd: `curl -fsSL https://connect.t3.example.com:18443/install.sh | sh -s -- --hub https://connect.t3.example.com:18443 --token ${token.value}`,
  },
  {
    key: 'macos',
    label: 'macOS',
    cmd: `brew install myflv/tap/t3harbor && t3harbor agent --hub https://connect.t3.example.com:18443 --token ${token.value}`,
  },
  {
    key: 'docker',
    label: 'Docker',
    cmd: `docker run -d --name t3harbor-agent --restart unless-stopped \\\n  -e T3HARBOR_HUB=https://connect.t3.example.com:18443 \\\n  -e T3HARBOR_TOKEN=${token.value} \\\n  ghcr.io/myflv/t3harbor-agent:latest`,
  },
]

const current = computed(() => tabs.find((t) => t.key === active.value) || tabs[0])

function done() {
  closeModal()
  toast('已复制安装命令，请在主机上执行')
}

function copyCmd() {
  copyText(current.value.cmd)
}
</script>

<template>
  <Modal title="添加主机" subtitle="在要接入的主机上执行，主机端会常驻运行并托管 t3code" @close="closeModal">
    <div class="modal-body">
      <div class="token-row">
        <div>
          <span class="field-label">主机接入令牌</span>
          <code class="token-value">{{ token }}</code>
        </div>
        <button class="btn btn-sm" type="button" @click="copyText(token)">
          <svg class="ic"><use href="#i-copy" /></svg>复制
        </button>
      </div>

      <div class="cmd-tabs" role="tablist" aria-label="主机系统">
        <button
          v-for="t in tabs"
          :key="t.key"
          class="cmd-tab"
          :class="{ active: active === t.key }"
          type="button"
          role="tab"
          :aria-selected="active === t.key"
          @click="active = t.key"
        >
          {{ t.label }}
        </button>
      </div>
      <pre class="cmd-box"><code>{{ current.cmd }}</code></pre>
      <p class="modal-note">
        执行后，主机端会通过出站连接接入 Hub，不需要公网 IP 或端口映射。环境出现在列表后，就可以为设备生成配对二维码。
      </p>

      <div class="modal-actions">
        <button class="btn" type="button" @click="closeModal">取消</button>
        <button class="btn btn-primary" type="button" @click="done">复制命令</button>
      </div>
    </div>
  </Modal>
</template>
