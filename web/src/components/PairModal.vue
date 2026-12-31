<script setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import QRCode from 'qrcode'
import Modal from './Modal.vue'
import { closeModal, copyText, randomToken } from '../store.js'

const props = defineProps({ env: { type: Object, required: true } })

const token = ref(randomToken(20))
const seconds = ref(300)
const qr = ref('')
let timer = null

const url = computed(() => `https://${props.env.addr}:18443/pair#token=${token.value}`)
const expired = computed(() => seconds.value <= 0)
const clock = computed(() => {
  const m = String(Math.floor(seconds.value / 60)).padStart(2, '0')
  const s = String(seconds.value % 60).padStart(2, '0')
  return `${m}:${s}`
})
const pct = computed(() => `${(seconds.value / 300) * 100}%`)

async function render() {
  try {
    qr.value = await QRCode.toString(url.value, {
      type: 'svg',
      margin: 1,
      width: 220,
      errorCorrectionLevel: 'M',
      color: { dark: '#1a1f36', light: '#ffffff' },
    })
  } catch {
    qr.value = ''
  }
}

watch(url, render)

function regenerate() {
  token.value = randomToken(20)
  seconds.value = 300
}

onMounted(() => {
  render()
  timer = setInterval(() => {
    if (seconds.value > 0) seconds.value -= 1
  }, 1000)
})

onBeforeUnmount(() => clearInterval(timer))
</script>

<template>
  <Modal :title="`配对 ${env.name}`" :subtitle="env.host" @close="closeModal">
    <div class="modal-body pair-body">
      <p class="modal-lead">
        用要连接的设备扫描二维码，或打开下面的链接。每台设备各自配对，二维码 5 分钟内有效，只能使用一次。
      </p>

      <div class="qr-wrap">
        <div class="qr-box" :class="{ blurred: expired }" v-html="qr"></div>
        <div v-if="expired" class="qr-mask">
          <span>二维码已过期</span>
          <button class="btn btn-sm btn-primary" type="button" @click="regenerate">重新生成</button>
        </div>
      </div>

      <div class="pair-timer">
        <span>有效时间</span>
        <strong :class="{ overdue: expired }">{{ expired ? '已过期' : clock }}</strong>
      </div>
      <div class="hub-progress pair-progress"><span :style="{ width: pct }"></span></div>

      <div class="pair-link">
        <code>{{ url }}</code>
        <button class="icon-btn icon-btn-sm" type="button" aria-label="复制链接" @click="copyText(url)">
          <svg class="ic"><use href="#i-copy" /></svg>
        </button>
      </div>

      <div class="modal-actions">
        <button class="btn" type="button" @click="closeModal">完成</button>
        <button class="btn btn-primary" type="button" @click="regenerate">重新生成</button>
      </div>
    </div>
  </Modal>
</template>
