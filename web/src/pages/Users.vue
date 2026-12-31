<script setup>
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import {
  deleteUser,
  fmtDate,
  fmtRelative,
  openConfirm,
  openModal,
  resetUserPassword,
  roleLabel,
  state,
  toast,
  updateUser,
} from '../store.js'

const query = ref('')
const menuId = ref('')
const busyId = ref('')

const filtered = computed(() => {
  const q = query.value.trim().toLowerCase()
  if (!q) return state.users
  return state.users.filter((u) =>
    [u.name, u.username, u.role].some((v) => String(v || '').toLowerCase().includes(q)),
  )
})

function initial(u) {
  const s = (u.name || u.username || '?').trim()
  return s.slice(0, 1).toUpperCase()
}

function toggleMenu(id) {
  menuId.value = menuId.value === id ? '' : id
}

function onWindowClick() {
  menuId.value = ''
}

function openAdd() {
  openModal({ kind: 'adduser' })
}

async function changeRole(u) {
  menuId.value = ''
  const next = u.role === 'admin' ? 'member' : 'admin'
  busyId.value = u.id
  try {
    await updateUser(u.id, { role: next })
    toast(`已将 ${u.name} 设为${roleLabel(next)}`)
  } catch (err) {
    toast(err?.message || '修改角色失败')
  } finally {
    busyId.value = ''
  }
}

async function toggleDisabled(u) {
  menuId.value = ''
  if (u.disabled) {
    busyId.value = u.id
    try {
      await updateUser(u.id, { disabled: false })
      toast(`已启用账号 ${u.name}`)
    } catch (err) {
      toast(err?.message || '操作失败')
    } finally {
      busyId.value = ''
    }
    return
  }
  openConfirm({
    title: `停用账号 ${u.name}`,
    message: `停用后 ${u.username} 会立即退出登录，且无法再次登录；TA 名下的主机和环境会保留。`,
    confirmText: '停用账号',
    tone: 'danger',
    onConfirm: async () => {
      await updateUser(u.id, { disabled: true })
      toast(`已停用账号 ${u.name}`)
    },
  })
}

function resetPassword(u) {
  menuId.value = ''
  openConfirm({
    title: `重置 ${u.name} 的密码`,
    message: `将生成一个新的 12 位随机密码；${u.username} 的所有登录会话会立即失效，需要用新密码重新登录。`,
    confirmText: '生成新密码',
    onConfirm: async () => {
      const password = await resetUserPassword(u.id, '')
      openModal({
        kind: 'secret',
        title: '新密码已生成',
        subtitle: `${u.name}（${u.username}）的密码已重置`,
        secretLabel: '新密码（只显示一次）',
        secret: password,
        note: '请通过安全渠道把新密码告知对方，并提醒对方登录后尽快修改。',
      })
    },
  })
}

function removeUser(u) {
  menuId.value = ''
  openConfirm({
    title: `删除用户 ${u.name}`,
    message: `删除后 ${u.username} 将无法登录。TA 名下的主机和环境会转交给当前管理员账号；此操作不可撤销。`,
    confirmText: '删除用户',
    tone: 'danger',
    onConfirm: async () => {
      await deleteUser(u.id)
      toast(`已删除用户 ${u.name}`)
    },
  })
}

onMounted(() => window.addEventListener('click', onWindowClick))
onBeforeUnmount(() => window.removeEventListener('click', onWindowClick))
</script>

<template>
  <div class="page active">
    <div class="page-head">
      <div class="page-head-text">
        <h1>用户</h1>
        <p>内建账号，不提供自助注册。管理员可以创建用户、调整角色、停用账号、重置密码，或删除用户并转交其资源。</p>
      </div>
      <div class="page-head-actions">
        <button class="btn btn-primary" type="button" @click="openAdd">
          <svg class="ic"><use href="#i-plus" /></svg>添加用户
        </button>
      </div>
    </div>

    <div class="card">
      <div class="toolbar">
        <div class="search-box">
          <svg class="ic"><use href="#i-search" /></svg>
          <input v-model="query" type="text" placeholder="搜索姓名或用户名…" autocomplete="off" spellcheck="false" />
        </div>
        <span class="toolbar-note">
          <svg class="ic"><use href="#i-users" /></svg>共 {{ state.users.length }} 个账号
        </span>
      </div>

      <div v-if="filtered.length" class="table-wrap">
        <table class="data">
          <thead>
            <tr>
              <th>用户</th>
              <th>角色</th>
              <th>状态</th>
              <th>最近登录</th>
              <th>创建时间</th>
              <th class="right">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="u in filtered" :key="u.id">
              <td>
                <div class="cell-main">
                  <span class="avatar avatar-sm">{{ initial(u) }}</span>
                  <div class="cell-text">
                    <strong>{{ u.name }}<em v-if="u.self" class="you">你</em></strong>
                    <small>@{{ u.username }}</small>
                  </div>
                </div>
              </td>
              <td>
                <span class="badge" :class="u.role === 'admin' ? 'accent' : ''">{{ roleLabel(u.role) }}</span>
              </td>
              <td>
                <span class="badge" :class="u.disabled ? 'warn' : 'ok'">
                  <span class="dot" :class="u.disabled ? 'warn' : 'ok'"></span>{{ u.disabled ? '已停用' : '正常' }}
                </span>
              </td>
              <td>{{ u.lastLoginAt ? fmtRelative(u.lastLoginAt) : '从未登录' }}</td>
              <td class="dim">{{ fmtDate(u.createdAt) }}</td>
              <td class="right">
                <div v-if="!u.self" class="row-actions">
                  <button class="btn btn-sm" type="button" :disabled="busyId === u.id" @click="resetPassword(u)">重置密码</button>
                  <span class="row-menu-wrap" @click.stop>
                    <button class="icon-btn icon-btn-sm" type="button" aria-label="更多操作" @click="toggleMenu(u.id)">
                      <svg class="ic"><use href="#i-more" /></svg>
                    </button>
                    <div v-if="menuId === u.id" class="row-menu">
                      <button type="button" @click="changeRole(u)">
                        {{ u.role === 'admin' ? '设为成员' : '设为管理员' }}
                      </button>
                      <button type="button" @click="toggleDisabled(u)">{{ u.disabled ? '启用账号' : '停用账号' }}</button>
                      <button class="danger" type="button" @click="removeUser(u)">删除用户</button>
                    </div>
                  </span>
                </div>
                <span v-else class="dim">在右上角菜单修改密码</span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <div v-else class="table-empty">没有匹配的用户</div>

      <div class="table-foot">
        <span>至少保留一个可用的管理员账号</span>
        <span>密码使用 Argon2id 哈希保存</span>
      </div>
    </div>
  </div>
</template>
