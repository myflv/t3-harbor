<script setup>
import Modal from './Modal.vue'
import { closeModal } from '../store.js'

const props = defineProps({
  title: { type: String, default: '' },
  message: { type: String, default: '' },
  confirmText: { type: String, default: '确认' },
  tone: { type: String, default: 'primary' },
  onConfirm: { type: Function, default: null },
})

function confirm() {
  if (props.onConfirm) props.onConfirm()
  closeModal()
}
</script>

<template>
  <Modal :title="title" @close="closeModal">
    <div class="modal-body">
      <p class="confirm-text">{{ message }}</p>
      <div class="modal-actions">
        <button class="btn" type="button" @click="closeModal">取消</button>
        <button class="btn" :class="tone === 'danger' ? 'btn-danger' : 'btn-primary'" type="button" @click="confirm">
          {{ confirmText }}
        </button>
      </div>
    </div>
  </Modal>
</template>
