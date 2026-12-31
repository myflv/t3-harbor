<script setup>
import { reactive, ref } from 'vue'
import Modal from './Modal.vue'
import { changePassword, closeModal, toast } from '../store.js'

const form = reactive({ current: '', next: '', confirm: '' })
const errors = reactive({ current: '', next: '', confirm: '' })
const busy = ref(false)
const error = ref('')

function validate() {
  errors.current = form.current ? '' : '请输入当前密码'
  if (!form.next) errors.next = '请输入新密码'
  else if (form.next.length < 8) errors.next = '新密码至少 8 位'
  else if (form.next.length > 128) errors.next = '新密码不能超过 128 位'
  else if (form.next === form.current) errors.next = '新密码不能与当前密码相同'
  else errors.next = ''
  errors.confirm = form.confirm === form.next ? '' : '两次输入的新密码不一致'
  return !errors.current && !errors.next && !errors.confirm
}

async function submit() {
  if (busy.value || !validate()) return
  busy.value = true
  error.value = ''
  try {
    await changePassword(form.current, form.next)
    closeModal()
    toast('密码已修改，其他设备上的登录已退出')
  } catch (err) {
    error.value = err?.message || '修改密码失败'
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Modal title="修改密码" subtitle="修改后当前登录保持有效，其余会话会被撤销" @close="closeModal">
    <form class="modal-body" novalidate @submit.prevent="submit">
      <label class="field">
        <span class="field-label">当前密码</span>
        <input v-model="form.current" class="input" type="password" autocomplete="current-password" />
        <span v-if="errors.current" class="field-error">{{ errors.current }}</span>
      </label>
      <label class="field">
        <span class="field-label">新密码</span>
        <input v-model="form.next" class="input" type="password" autocomplete="new-password" />
        <span v-if="errors.next" class="field-error">{{ errors.next }}</span>
        <span v-else class="field-hint">至少 8 位，建议包含大小写字母、数字或符号。</span>
      </label>
      <label class="field">
        <span class="field-label">确认新密码</span>
        <input v-model="form.confirm" class="input" type="password" autocomplete="new-password" />
        <span v-if="errors.confirm" class="field-error">{{ errors.confirm }}</span>
      </label>
      <div v-if="error" class="alert-error" role="alert">{{ error }}</div>
      <div class="modal-actions">
        <button class="btn" type="button" :disabled="busy" @click="closeModal">取消</button>
        <button class="btn btn-primary" type="submit" :disabled="busy">
          {{ busy ? '保存中…' : '保存新密码' }}
        </button>
      </div>
    </form>
  </Modal>
</template>
