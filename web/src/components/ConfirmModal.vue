<script setup>
import { ref } from 'vue'
import Modal from './Modal.vue'
import { closeModal, state, toast } from '../store.js'

const props = defineProps({
  id: { type: Number, default: 0 },
  title: { type: String, default: '' },
  message: { type: String, default: '' },
  confirmText: { type: String, default: '确认' },
  tone: { type: String, default: 'primary' },
  onConfirm: { type: Function, default: null },
})

const busy = ref(false)

async function confirm() {
  if (busy.value) return
  busy.value = true
  try {
    if (props.onConfirm) await props.onConfirm()
  } catch (err) {
    toast(err?.message || '操作失败')
    busy.value = false
    return
  }
  busy.value = false
  if (state.modal && state.modal.id === props.id) closeModal()
}
</script>

<template>
  <Modal :title="title" @close="closeModal">
    <div class="modal-body">
      <p class="confirm-text">{{ message }}</p>
      <div class="modal-actions">
        <button class="btn" type="button" :disabled="busy" @click="closeModal">取消</button>
        <button
          class="btn"
          :class="tone === 'danger' ? 'btn-danger' : 'btn-primary'"
          type="button"
          :disabled="busy"
          @click="confirm"
        >
          {{ busy ? '处理中…' : confirmText }}
        </button>
      </div>
    </div>
  </Modal>
</template>
