<script setup>
import { computed, ref } from 'vue'
import Modal from './Modal.vue'
import { closeModal, copyText, createHost, refreshAll, state, toast } from '../store.js'

const step = ref('form')
const name = ref('')
const busy = ref(false)
const error = ref('')
const created = ref(null)

const hubOrigin = computed(() => {
  const consoleUrl = state.meta?.consoleUrl
  if (consoleUrl) return consoleUrl
  return window.location.origin
})
const selfSigned = computed(() => (state.meta?.tlsMode || 'selfsigned') === 'selfsigned')
const installCmd = computed(() => {
  const raw = String(state.meta?.version || '').trim().replace(/^v/, '')
  const isRelease = /^\d+\.\d+\.\d+(?:[-+][0-9A-Za-z.-]+)?$/.test(raw)
  const v = isRelease ? raw : '0.3.0'
  const url = `https://github.com/myflv/t3-harbor/releases/download/v${v}/t3harbor-agent_${v}_` + '${OS}_${ARCH}.tar.gz'
  const setup = [
    `V=${v}`,
    "OS=$(uname -s | tr '[:upper:]' '[:lower:]')",
    "ARCH=$(uname -m | sed -e 's/x86_64/amd64/' -e 's/aarch64/arm64/')",
    'D=$(mktemp -d)',
    'S=$(command -v sudo 2>/dev/null || :)',
  ].join('; ')
  return `${setup}; curl -fsSL "${url}" | tar -xz -C "$D" && $S install -m 0755 "$D/t3harbor-agent" /usr/local/bin/t3harbor-agent && t3harbor-agent --version`
})
const runCmd = computed(() => {
  const insecure = selfSigned.value ? ' --insecure' : ''
  return `t3harbor-agent --hub ${hubOrigin.value} --token ${created.value?.token || ''}${insecure}`
})

async function submit() {
  const value = name.value.trim()
  if (!value) {
    error.value = '请填写主机名称'
    return
  }
  busy.value = true
  error.value = ''
  try {
    created.value = await createHost(value)
    step.value = 'done'
  } catch (err) {
    error.value = err.message || '创建主机失败'
  } finally {
    busy.value = false
  }
}

async function finish() {
  closeModal()
  await refreshAll()
  toast('主机已创建，请在主机上运行 agent')
}
</script>

<template>
  <Modal
    v-if="step === 'form'"
    title="添加主机"
    subtitle="在要接入的机器上常驻运行 agent，由它托管 t3code 并主动连接 Hub"
    @close="closeModal"
  >
    <form class="modal-body" novalidate @submit.prevent="submit">
      <label class="field">
        <span class="field-label">主机名称</span>
        <input
          id="host-name"
          v-model="name"
          class="input"
          type="text"
          placeholder="例如：书房 Mac mini"
          maxlength="48"
          autocomplete="off"
        />
        <span v-if="error" class="field-error" role="alert">{{ error }}</span>
        <span v-else class="field-hint">只用于在面板里识别，不影响访问地址。</span>
      </label>
      <p class="modal-note">
        创建后会生成一条仅供这台主机使用的接入令牌。令牌只显示一次；之后可以随时重新生成，旧令牌立即失效。
      </p>
      <div class="modal-actions">
        <button class="btn" type="button" @click="closeModal">取消</button>
        <button class="btn btn-primary" type="submit" :disabled="busy">
          {{ busy ? '创建中…' : '创建主机' }}
        </button>
      </div>
    </form>
  </Modal>

  <Modal
    v-else
    title="主机已创建"
    :subtitle="`在「${created?.host?.name}」上执行下面的命令`"
    wide
    @close="finish"
  >
    <div class="modal-body">
      <div class="token-row">
        <div style="min-width: 0">
          <span class="field-label">主机接入令牌（只显示一次）</span>
          <code class="token-value" data-testid="host-token">{{ created?.token }}</code>
        </div>
        <button class="btn btn-sm" type="button" @click="copyText(created?.token || '')">
          <svg class="ic"><use href="#i-copy" /></svg>复制
        </button>
      </div>

      <div class="cmd-step">
        <div class="cmd-step-head">
          <span class="field-label">1 · 安装 agent（复制到主机执行，自动识别 Linux / macOS 与架构下载 Release 二进制；主机上还需要已安装 t3 CLI）</span>
          <button class="btn btn-sm btn-quiet" type="button" @click="copyText(installCmd)">复制</button>
        </div>
        <pre class="cmd-box"><code>{{ installCmd }}</code></pre>
      </div>

      <div class="cmd-step">
        <div class="cmd-step-head">
          <span class="field-label">2 · 运行 agent</span>
          <button class="btn btn-sm btn-quiet" type="button" @click="copyText(runCmd)">复制</button>
        </div>
        <pre class="cmd-box"><code>{{ runCmd }}</code></pre>
      </div>

      <p class="modal-note">
        agent 会主动出站连接 Hub，不需要公网 IP 或端口映射；断线后自动重连，主机上的 t3code 不受影响。
        <template v-if="selfSigned">
          Hub 当前使用自签证书，因此命令带 <code>--insecure</code>；申请或上传受信任证书后可以去掉。
        </template>
      </p>

      <div class="modal-actions">
        <button class="btn btn-primary" type="button" @click="finish">我已复制，完成</button>
      </div>
    </div>
  </Modal>
</template>
