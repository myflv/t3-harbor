<script setup>
import { computed, reactive, ref } from 'vue'
import Modal from './Modal.vue'
import { closeModal, createEnv, openModal, state, toast } from '../store.js'

const form = reactive({
  hostId: state.hosts[0]?.id || '',
  name: '',
  mode: 'managed',
  baseDir: '',
  port: '',
})
const busy = ref(false)
const error = ref('')
const errors = reactive({ name: '', hostId: '', baseDir: '', port: '' })

const domain = computed(() => state.meta?.domain || '')
const namePreview = computed(() => {
  const n = form.name.trim().toLowerCase()
  if (!n) return ''
  return domain.value ? `${n}.${domain.value}` : n
})

function validate() {
  const name = form.name.trim().toLowerCase()
  errors.name = ''
  errors.hostId = ''
  errors.baseDir = ''
  errors.port = ''
  if (!name) errors.name = '请填写环境名称'
  else if (!/^[a-z0-9](?:[a-z0-9-]{0,30}[a-z0-9])?$/.test(name)) {
    errors.name = '只能包含小写字母、数字和连字符，最长 32 个字符，不能以连字符开头或结尾'
  } else if (['connect', 'www', 'api', 'admin', 'mail', 'hub', 'tunnel', 'app', 'auth', 'login', 'pair'].includes(name)) {
    errors.name = '这个名称是保留字，请换一个'
  }
  if (!form.hostId) errors.hostId = '请选择主机'
  if (form.mode === 'attach') {
    if (!form.baseDir.trim()) errors.baseDir = '附着模式需要填写主机上 t3code 的 base-dir'
    if (!/^\d+$/.test(String(form.port)) || Number(form.port) < 1 || Number(form.port) > 65535) {
      errors.port = '请填写 1-65535 的端口'
    }
  } else if (form.port !== '' && (!/^\d+$/.test(String(form.port)) || Number(form.port) < 1 || Number(form.port) > 65535)) {
    errors.port = '端口必须是 1-65535，留空则自动分配'
  }
  return !errors.name && !errors.hostId && !errors.baseDir && !errors.port
}

async function submit() {
  if (busy.value || !validate()) return
  busy.value = true
  error.value = ''
  try {
    const name = form.name.trim().toLowerCase()
    const port = form.port === '' ? 0 : Number(form.port)
    const env = await createEnv({
      name,
      hostId: form.hostId,
      mode: form.mode,
      baseDir: form.baseDir.trim(),
      port,
    })
    closeModal()
    toast(`已创建环境 ${env.name}，主机正在应用配置`)
  } catch (err) {
    error.value = err.message || '创建环境失败'
  } finally {
    busy.value = false
  }
}

function goAddHost() {
  openModal({ kind: 'addhost' })
}
</script>

<template>
  <Modal title="添加环境" subtitle="环境是主机上的一个 t3code 实例，对应一个独立子域名" @close="closeModal">
    <div v-if="!state.hosts.length" class="modal-body">
      <p class="confirm-text">还没有主机。请先添加一台主机并在上面运行 agent，然后才能创建环境。</p>
      <div class="modal-actions">
        <button class="btn" type="button" @click="closeModal">取消</button>
        <button class="btn btn-primary" type="button" @click="goAddHost">添加主机</button>
      </div>
    </div>

    <form v-else class="modal-body" novalidate @submit.prevent="submit">
      <label class="field">
        <span class="field-label">所属主机</span>
        <select id="env-host" v-model="form.hostId" class="input">
          <option v-for="h in state.hosts" :key="h.id" :value="h.id">
            {{ h.name }}{{ h.online ? ' · 在线' : ' · 离线' }}
          </option>
        </select>
        <span v-if="errors.hostId" class="field-error">{{ errors.hostId }}</span>
      </label>

      <label class="field">
        <span class="field-label">环境名称（子域名）</span>
        <div class="input-suffix">
          <input
            id="env-name"
            v-model="form.name"
            class="input"
            type="text"
            placeholder="例如：box1"
            maxlength="32"
            autocomplete="off"
            spellcheck="false"
          />
          <span v-if="domain" class="suffix">.{{ domain }}</span>
        </div>
        <span v-if="errors.name" class="field-error">{{ errors.name }}</span>
        <span v-else-if="namePreview" class="field-hint">访问地址：<code class="inline-code">https://{{ namePreview }}{{ state.meta?.publicPort && state.meta.publicPort !== 443 ? ':' + state.meta.publicPort : '' }}</code></span>
        <span v-else class="field-hint">名称全局唯一，会作为访问地址的子域名。</span>
      </label>

      <div class="field">
        <span class="field-label">运行方式</span>
        <div class="role-pick">
          <label class="role-card" :class="{ active: form.mode === 'managed' }">
            <input v-model="form.mode" type="radio" name="env-mode" value="managed" />
            <span>
              <strong>托管（推荐）</strong>
              <small>agent 常驻托管并启动 t3code，自动分配端口与数据目录。</small>
            </span>
          </label>
          <label class="role-card" :class="{ active: form.mode === 'attach' }">
            <input v-model="form.mode" type="radio" name="env-mode" value="attach" />
            <span>
              <strong>附着</strong>
              <small>接入主机上已经在运行的 t3code，只填写它的端口和 base-dir。</small>
            </span>
          </label>
        </div>
      </div>

      <div class="form-grid">
        <label class="field">
          <span class="field-label">{{ form.mode === 'attach' ? 'base-dir（必填）' : 'base-dir（可选）' }}</span>
          <input
            v-model="form.baseDir"
            class="input"
            type="text"
            :placeholder="form.mode === 'attach' ? '例如：/root/.t3' : '留空使用默认数据目录'"
            autocomplete="off"
            spellcheck="false"
          />
          <span v-if="errors.baseDir" class="field-error">{{ errors.baseDir }}</span>
        </label>
        <label class="field">
          <span class="field-label">{{ form.mode === 'attach' ? '端口（必填）' : '端口（可选）' }}</span>
          <input
            v-model="form.port"
            class="input"
            type="text"
            inputmode="numeric"
            :placeholder="form.mode === 'attach' ? '例如：3773' : '留空自动分配'"
            autocomplete="off"
          />
          <span v-if="errors.port" class="field-error">{{ errors.port }}</span>
        </label>
      </div>

      <p class="modal-note">
        <template v-if="form.mode === 'managed'">托管模式会为每个环境使用独立的 t3code 数据目录；移除环境只停止进程，不会删除数据。</template>
        <template v-else>附着模式不会启动或停止 t3code，只把流量转发到主机上已有的实例；配对和设备管理依赖 t3 CLI 与 base-dir。</template>
      </p>
      <div v-if="error" class="alert-error" role="alert">{{ error }}</div>

      <div class="modal-actions">
        <button class="btn" type="button" :disabled="busy" @click="closeModal">取消</button>
        <button class="btn btn-primary" type="submit" :disabled="busy">
          {{ busy ? '创建中…' : '创建环境' }}
        </button>
      </div>
    </form>
  </Modal>
</template>
