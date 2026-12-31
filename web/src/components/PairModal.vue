<script setup>
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import QRCode from 'qrcode'
import Modal from './Modal.vue'
import { closeModal, copyText, pairEnv, state } from '../store.js'

const props = defineProps({
  envId: { type: String, required: true },
  envName: { type: String, default: '' },
})

const TTL_SECONDS = 300
const presets = ['我的 iPhone', '我的 Android', '我的 Mac', '我的 Windows', '我的 iPad']

const phase = ref('setup') // setup | code
const label = ref('我的设备')
const busy = ref(false)
const error = ref('')
const pair = ref(null)
const qrSvg = ref('')
const now = ref(Date.now())
let tick = null

const envLabel = computed(() => {
  const live = state.envs.find((e) => e.id === props.envId)
  return props.envName || live?.name || '环境'
})

const remaining = computed(() => {
  if (!pair.value) return 0
  const end = new Date(pair.value.expiresAt).getTime()
  return Math.max(0, Math.ceil((end - now.value) / 1000))
})
const remainingText = computed(() => {
  const s = remaining.value
  return `${String(Math.floor(s / 60)).padStart(2, '0')}:${String(s % 60).padStart(2, '0')}`
})
const expired = computed(() => phase.value === 'code' && pair.value && remaining.value <= 0)
const progress = computed(() => {
  if (!pair.value) return 0
  return Math.max(0, Math.min(100, (remaining.value / TTL_SECONDS) * 100))
})
const displayURL = computed(() => pair.value?.url || '')

function pickPreset(value) {
  label.value = value
}

function startTicking() {
  stopTicking()
  tick = setInterval(() => {
    now.value = Date.now()
  }, 500)
}
function stopTicking() {
  if (tick) {
    clearInterval(tick)
    tick = null
  }
}

async function generate() {
  if (busy.value) return
  const value = label.value.trim() || '我的设备'
  busy.value = true
  error.value = ''
  try {
    const result = await pairEnv(props.envId, value)
    pair.value = result
    qrSvg.value = await QRCode.toString(result.url, {
      type: 'svg',
      margin: 1,
      errorCorrectionLevel: 'M',
    })
    now.value = Date.now()
    phase.value = 'code'
    startTicking()
  } catch (err) {
    error.value = err?.message || '生成配对码失败'
  } finally {
    busy.value = false
  }
}

function reset() {
  stopTicking()
  phase.value = 'setup'
  pair.value = null
  qrSvg.value = ''
  error.value = ''
}

onMounted(() => {
  // Hints about expired state come from the ticking clock only while a code is shown.
})

onBeforeUnmount(stopTicking)
</script>

<template>
  <Modal
    :title="phase === 'setup' ? '配对新设备' : '扫描二维码完成配对'"
    :subtitle="phase === 'setup' ? `环境 ${envLabel} · 配对码一次有效，5 分钟内使用` : `环境 ${envLabel} · 新设备将出现在“设备”页面`"
    @close="closeModal"
  >
    <div v-if="phase === 'setup'" class="modal-body">
      <label class="field">
        <span class="field-label">设备标签（用于在设备列表里辨认）</span>
        <input
          v-model="label"
          class="input"
          type="text"
          maxlength="40"
          placeholder="例如：我的 iPhone"
          autocomplete="off"
          spellcheck="false"
          @keyup.enter="generate"
        />
        <span class="field-hint">配对成功后会显示在 t3code 会话与面板的设备列表里。</span>
      </label>
      <div class="chip-row">
        <button
          v-for="p in presets"
          :key="p"
          class="chip"
          :class="{ active: label === p }"
          type="button"
          @click="pickPreset(p)"
        >
          {{ p }}
        </button>
      </div>
      <div v-if="error" class="alert-error" role="alert">{{ error }}</div>
      <div class="modal-actions">
        <button class="btn" type="button" :disabled="busy" @click="closeModal">取消</button>
        <button class="btn btn-primary" type="button" :disabled="busy" @click="generate">
          {{ busy ? '生成中…' : '生成配对二维码' }}
        </button>
      </div>
    </div>

    <div v-else class="modal-body">
      <div class="qr-wrap">
        <div class="qr-box" :class="{ blurred: expired }" v-html="qrSvg"></div>
        <div v-if="expired" class="qr-mask">
          <span>二维码已过期</span>
          <button class="btn btn-primary btn-sm" type="button" :disabled="busy" @click="generate">
            {{ busy ? '生成中…' : '重新生成' }}
          </button>
        </div>
      </div>

      <div class="pair-timer">
        <span>{{ expired ? '配对码已失效' : '剩余有效时间' }}</span>
        <strong :class="{ overdue: expired }">{{ expired ? '00:00' : remainingText }}</strong>
      </div>
      <div class="pair-progress hub-progress">
        <span :style="{ width: progress + '%' }"></span>
      </div>

      <button class="pair-link" type="button" :title="displayURL" @click="copyText(displayURL)">
        <code>{{ displayURL }}</code>
        <svg class="ic"><use href="#i-copy" /></svg>
      </button>

      <p class="modal-note">
        用手机相机扫描上方二维码，或在浏览器打开链接。配对码只能使用一次；配对成功后会话默认保持 30 天，可随时在“设备”页面单独撤销。
      </p>

      <div v-if="error" class="alert-error" role="alert">{{ error }}</div>

      <div class="modal-actions">
        <button class="btn" type="button" @click="reset">更换设备标签</button>
        <button class="btn btn-primary" type="button" @click="closeModal">完成</button>
      </div>
    </div>
  </Modal>
</template>
