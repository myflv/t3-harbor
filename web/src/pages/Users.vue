<script setup>
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { state, openModal, toggleUserStatus, toast, genPassword } from '../store.js'

const menuFor = ref(null)

const admins = computed(() => state.users.filter((u) => u.role === 'admin').length)
const members = computed(() => state.users.length - admins.value)

function toggleMenu(id) {
  menuFor.value = menuFor.value === id ? null : id
}

function askReset(user) {
  menuFor.value = null
  const next = genPassword()
  openModal({
    kind: 'confirm',
    title: '重置初始密码',
    message: `为 ${user.name} 生成新的初始密码后，旧密码立即失效。新密码只显示一次：${next}`,
    confirmText: '重置密码',
    onConfirm: () => {
      toast(`已重置 ${user.name} 的密码，请通过可信渠道告知`)
    },
  })
}

function toggleStatus(user) {
  menuFor.value = null
  const disabling = user.status !== '已停用'
  openModal({
    kind: 'confirm',
    title: disabling ? '停用账号' : '启用账号',
    message: disabling
      ? `停用后 ${user.name} 无法登录控制台，已配对设备的会话不受影响。`
      : `启用后 ${user.name} 可以重新登录控制台。`,
    confirmText: disabling ? '停用账号' : '启用账号',
    tone: disabling ? 'danger' : 'primary',
    onConfirm: () => {
      toggleUserStatus(user.id)
      toast(disabling ? `已停用 ${user.name}` : `已启用 ${user.name}`)
    },
  })
}

function onDocClick() {
  if (menuFor.value !== null) menuFor.value = null
}

onMounted(() => document.addEventListener('click', onDocClick))
onBeforeUnmount(() => document.removeEventListener('click', onDocClick))
</script>

<template>
  <section class="page" :class="{ active: state.page === 'users' }" id="page-users">
    <div class="page-head">
      <div class="page-head-text">
        <h1>用户</h1>
        <p>账号只能由管理员在控制台内部创建，没有自助注册与邀请链接。每个账号只能看到自己名下的环境。</p>
      </div>
      <div class="page-head-actions">
        <button class="btn btn-primary" type="button" @click="openModal({ kind: 'adduser' })">
          <svg class="ic"><use href="#i-plus" /></svg>添加用户
        </button>
      </div>
    </div>

    <div class="callout">
      <svg class="ic"><use href="#i-lock" /></svg>
      <p>新用户创建后，初始密码只显示一次。建议通过可信渠道告知对方，并要求首次登录后自行修改。</p>
    </div>

    <section class="card">
      <div class="table-wrap">
        <table class="data">
          <thead>
            <tr><th>用户</th><th>角色</th><th>状态</th><th>最近登录</th><th class="right">操作</th></tr>
          </thead>
          <tbody>
            <tr v-for="u in state.users" :key="u.id" :data-user="u.email">
              <td>
                <div class="cell-main">
                  <span class="avatar avatar-sm">{{ u.initial }}</span>
                  <span class="cell-text">
                    <strong>{{ u.name }}<em v-if="u.self" class="you">你</em></strong>
                    <small>{{ u.email }}</small>
                  </span>
                </div>
              </td>
              <td>
                <span v-if="u.role === 'admin'" class="badge accent">管理员</span>
                <span v-else class="badge">成员</span>
              </td>
              <td>
                <span v-if="u.status === '正常'" class="badge ok"><i class="dot ok"></i>正常</span>
                <span v-else-if="u.status === '待首次登录'" class="badge"><i class="dot"></i>待首次登录</span>
                <span v-else class="badge warn"><i class="dot warn"></i>已停用</span>
              </td>
              <td class="dim">{{ u.login }}</td>
              <td class="right">
                <button class="btn btn-sm btn-quiet" type="button" @click="askReset(u)">重置密码</button>
                <div v-if="!u.self" class="row-menu-wrap">
                  <button
                    class="icon-btn icon-btn-sm"
                    type="button"
                    :aria-label="`${u.name} 的更多操作`"
                    :aria-expanded="menuFor === u.id"
                    @click.stop="toggleMenu(u.id)"
                  >
                    <svg class="ic"><use href="#i-more" /></svg>
                  </button>
                  <div v-if="menuFor === u.id" class="row-menu" role="menu" @click.stop>
                    <button role="menuitem" type="button" @click="toggleStatus(u)">
                      {{ u.status === '已停用' ? '启用账号' : '停用账号' }}
                    </button>
                  </div>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <div class="table-foot">
        <span>共 {{ state.users.length }} 个账号</span>
        <span>管理员 {{ admins }} · 成员 {{ members }}</span>
      </div>
    </section>
  </section>
</template>
