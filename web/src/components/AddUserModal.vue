<script setup>
import { reactive, ref } from 'vue'
import Modal from './Modal.vue'
import { addUser, closeModal, genPassword, state, toast } from '../store.js'

const form = reactive({
  name: '',
  email: '',
  password: genPassword(),
  role: 'member',
})
const errors = reactive({ name: '', email: '', password: '' })
const showPassword = ref(false)

function validate() {
  errors.name = form.name.trim() ? '' : '请填写姓名'
  if (!form.email.trim()) errors.email = '请填写邮箱'
  else if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(form.email.trim())) errors.email = '邮箱格式不正确'
  else if (state.users.some((u) => u.email.toLowerCase() === form.email.trim().toLowerCase())) {
    errors.email = '这个邮箱已经存在'
  } else errors.email = ''
  errors.password = form.password.length >= 8 ? '' : '初始密码至少 8 位'
  return !errors.name && !errors.email && !errors.password
}

function submit() {
  if (!validate()) return
  const user = addUser({ name: form.name, email: form.email, role: form.role })
  closeModal()
  toast(`已创建账号 ${user.name}，初始密码只显示一次`)
}
</script>

<template>
  <Modal title="添加用户" subtitle="账号由管理员内部创建，用户不能自助注册" @close="closeModal">
    <form class="modal-body" novalidate @submit.prevent="submit">
      <label class="field">
        <span class="field-label">姓名</span>
        <input id="new-name" v-model="form.name" class="input" type="text" placeholder="例如：陈默" autocomplete="off" />
        <span v-if="errors.name" class="field-error">{{ errors.name }}</span>
      </label>

      <label class="field">
        <span class="field-label">邮箱（登录名）</span>
        <input id="new-email" v-model="form.email" class="input" type="email" placeholder="name@example.com" autocomplete="off" />
        <span v-if="errors.email" class="field-error">{{ errors.email }}</span>
      </label>

      <label class="field">
        <span class="field-label">初始密码</span>
        <div class="input-row">
          <input
            id="new-pass"
            v-model="form.password"
            class="input"
            :type="showPassword ? 'text' : 'password'"
            autocomplete="new-password"
          />
          <button class="btn btn-sm" type="button" @click="showPassword = !showPassword">
            {{ showPassword ? '隐藏' : '显示' }}
          </button>
          <button class="btn btn-sm" type="button" @click="form.password = genPassword()">重新生成</button>
        </div>
        <span v-if="errors.password" class="field-error">{{ errors.password }}</span>
        <span v-else class="field-hint">密码只显示一次，创建后请通过可信渠道告知对方。</span>
      </label>

      <div class="field">
        <span class="field-label">角色</span>
        <div class="role-pick">
          <label class="role-card" :class="{ active: form.role === 'member' }">
            <input v-model="form.role" type="radio" name="role" value="member" />
            <span>
              <strong>成员</strong>
              <small>只能看到自己名下的环境与设备，可以配对和添加主机。</small>
            </span>
          </label>
          <label class="role-card" :class="{ active: form.role === 'admin' }">
            <input v-model="form.role" type="radio" name="role" value="admin" />
            <span>
              <strong>管理员</strong>
              <small>可以管理用户、域名与证书，并查看审计日志。</small>
            </span>
          </label>
        </div>
      </div>

      <div class="modal-actions">
        <button class="btn" type="button" @click="closeModal">取消</button>
        <button class="btn btn-primary" type="submit">创建账号</button>
      </div>
    </form>
  </Modal>
</template>
