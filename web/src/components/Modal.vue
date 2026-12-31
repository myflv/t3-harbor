<script setup>
defineProps({
  title: { type: String, default: '' },
  subtitle: { type: String, default: '' },
  wide: { type: Boolean, default: false },
})
defineEmits(['close'])
</script>

<template>
  <div class="modal-backdrop" @mousedown.self="$emit('close')">
    <div class="modal" :class="{ 'modal-wide': wide }" role="dialog" aria-modal="true" :aria-label="title">
      <div class="modal-head">
        <div class="modal-head-text">
          <h3>{{ title }}</h3>
          <p v-if="subtitle">{{ subtitle }}</p>
        </div>
        <button class="icon-btn icon-btn-sm" type="button" aria-label="关闭" @click="$emit('close')">
          <svg class="ic"><use href="#i-x" /></svg>
        </button>
      </div>
      <slot />
    </div>
  </div>
</template>
