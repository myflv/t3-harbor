<script setup>
import { reactive, ref } from 'vue'
import Modal from './Modal.vue'
import { closeModal, createUser, genPassword, toast } from '../store.js'

const form = reactive({
  name: '',
  username: '',
  password: genPassword(),
  role: 'member',
})
const busy = ref(false)
const error = ref('')
const errors = reactive({ name: '', username: '', password: '' })

function validate() {
  errors.name = ''
  errors.username = ''
  errors.password = ''
  if (!form.name.trim()) errors.name = '请填写姓名'
  const username = form.username.trim().toLowerCase()
  if (!username) errors.username = '请填写用户名'
  else if (!/^[a-z0-9][a-z0-9._-]{1,31}$/.test(username)) {
    errors.username = '小写字母、数字、点、下划线或连字符，3-32 个字符，以字母或数字开头'
  }
  if (!form.password) errors.password = '请填写初始密码'
  else if (form.password.length < 8) errors.password = '密码至少 8 位'
  else if (form.password.length > 128) errors.password = '密码不能超过 128 位'
  return !errors.name && !errors.username && !errors.password
}

function regenerate() {
  form.password = genPassword()
}

async function submit() {
  if (busy.value || !validate()) return
  busy.value = true
  error.value = ''
  try {
    await createUser({
      name: form.name.trim(),
      username: form.username.trim().toLowerCase(),
      password: form.password,
      role: form.role,
    })
    closeModal()
    toast(`已添加用户 ${form.name.trim()}，请把初始密码告知对方`)
  } catch (err) {
    error.value = err?.message || '添加用户失败'
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Modal title="添加用户" subtitle="内建账号，无自助注册；新用户登录后可以自行修改密码" @close="closeModal">
    <form class="modal-body" novalidate @submit.prevent="submit">
      <div class="form-grid">
        <label class="field">
          <span class="field-label">姓名</span>
          <input v-model="form.name" class="input" type="text" placeholder="例如：张三" maxlength="40" autocomplete="off" />
          <span v-if="errors.name" class="field-error">{{ errors.name }}</span>
        </label>
        <label class="field">
          <span class="field-label">用户名</span>
          <input
            v-model="form.username"
            class="input"
            type="text"
            placeholder="例如：zhangsan"
            maxlength="32"
            autocomplete="off"
            spellcheck="false"
          />
          <span v-if="errors.username" class="field-error">{{ errors.username }}</span>
        </label>
      </div>

      <label class="field">
        <span class="field-label">初始密码</span>
        <div class="input-row">
          <input v-model="form.password" class="input" type="text" autocomplete="new-password" spellcheck="false" data-testid="new-user-password" />
          <button class="btn" type="button" @click="regenerate">随机生成</button>
        </div>
        <span v-if="errors.password" class="field-error">{{ errors.password }}</span>
        <span v-else class="field-hint">至少 8 位，可使用大小写字母、数字和符号。</span>
      </label>

      <div class="field">
        <span class="field-label">角色</span>
        <div class="role-pick">
          <label class="role-card" :class="{ active: form.role === 'member' }">
            <input v-model="form.role" type="radio" name="new-user-role" value="member" />
            <span>
              <strong>成员</strong>
              <small>管理自己的主机、环境、设备与配对。</small>
            </span>
          </label>
          <label class="role-card" :class="{ active: form.role === 'admin' }">
            <input v-model="form.role" type="radio" name="new-user-role" value="admin" />
            <span>
              <strong>管理员</strong>
              <small>额外管理全部用户、域名、证书与全部审计日志。</small>
            </span>
          </label>
        </div>
      </div>

      <div v-if="error" class="alert-error" role="alert">{{ error }}</div>

      <div class="modal-actions">
        <button class="btn" type="button" :disabled="busy" @click="closeModal">取消</button>
        <button class="btn btn-primary" type="submit" :disabled="busy">
          {{ busy ? '创建中…' : '添加用户' }}
        </button>
      </div>
    </form>
  </Modal>
</template>
