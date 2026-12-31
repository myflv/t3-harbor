<script setup>
import { computed, onMounted, ref } from 'vue'
import { state, goPage } from '../store.js'

const q = ref('')
const inputRef = ref(null)

const pages = [
  { label: '概览', hint: '页面', page: 'overview' },
  { label: '环境', hint: '页面', page: 'envs' },
  { label: '设备', hint: '页面', page: 'devices' },
  { label: '用户', hint: '页面', page: 'users' },
  { label: '域名与 HTTPS', hint: '页面', page: 'domain' },
  { label: '审计日志', hint: '页面', page: 'audit' },
]

const items = computed(() => {
  const needle = q.value.trim().toLowerCase()
  const envItems = state.envs.map((env) => ({ label: `环境 · ${env.name}`, hint: '跳转到环境', page: 'envs' }))
  return [...pages, ...envItems].filter((item) => !needle || item.label.toLowerCase().includes(needle))
})

function pick(item) {
  if (!item) return
  goPage(item.page)
  state.palette = false
}

function onKeydown(e) {
  if (e.key === 'Enter') {
    e.preventDefault()
    pick(items.value[0])
  }
}

onMounted(() => inputRef.value?.focus())
</script>

<template>
  <div class="modal-backdrop palette-backdrop" @mousedown.self="state.palette = false">
    <div class="palette" role="dialog" aria-modal="true" aria-label="命令面板">
      <div class="palette-input">
        <svg class="ic"><use href="#i-search" /></svg>
        <input ref="inputRef" v-model="q" type="text" placeholder="搜索页面或环境…" aria-label="搜索页面" @keydown="onKeydown" />
      </div>
      <div class="palette-list">
        <button v-for="(item, i) in items" :key="i" type="button" @click="pick(item)">
          <span>{{ item.label }}</span>
          <small>{{ item.hint }}</small>
        </button>
        <div v-if="!items.length" class="palette-empty">没有匹配项</div>
      </div>
    </div>
  </div>
</template>
