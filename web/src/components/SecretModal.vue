<script setup>
import Modal from './Modal.vue'
import { closeModal, copyText } from '../store.js'

defineProps({
  title: { type: String, default: '' },
  subtitle: { type: String, default: '' },
  secretLabel: { type: String, default: '' },
  secret: { type: String, default: '' },
  note: { type: String, default: '' },
})
</script>

<template>
  <Modal :title="title" :subtitle="subtitle" @close="closeModal">
    <div class="modal-body">
      <div class="token-row">
        <div style="min-width: 0">
          <span class="field-label">{{ secretLabel || '凭据' }}</span>
          <code class="token-value" data-testid="secret-value">{{ secret }}</code>
        </div>
        <button class="btn btn-sm" type="button" @click="copyText(secret)">
          <svg class="ic"><use href="#i-copy" /></svg>复制
        </button>
      </div>
      <p v-if="note" class="modal-note">{{ note }}</p>
      <div class="modal-actions">
        <button class="btn btn-primary" type="button" @click="closeModal">我已保存</button>
      </div>
    </div>
  </Modal>
</template>
