<script setup lang="ts">
import Icon from './Icon.vue'
defineProps<{ title: string; width?: number }>()
const emit = defineEmits<{ close: [] }>()
</script>
<template>
  <div class="mask" @mousedown.self="emit('close')">
    <div class="modal card" :style="{ width: (width || 520) + 'px' }">
      <div class="between mh"><h2>{{ title }}</h2><button class="btn ghost icon" @click="emit('close')"><Icon name="x" /></button></div>
      <div class="mb"><slot /></div>
      <div v-if="$slots.footer" class="mf"><slot name="footer" /></div>
    </div>
  </div>
</template>
<style scoped>
.mask { position: fixed; inset: 0; background: rgba(15, 20, 30, .38); display: grid; place-items: center; z-index: 60; padding: 20px; animation: fade .15s; }
.modal { max-width: 94vw; max-height: 90vh; display: flex; flex-direction: column; animation: pop .18s; }
.mh { padding: 16px 16px 0 22px; }
.mh h2 { margin: 0; font-size: 16px; }
.mb { padding: 14px 22px 8px; overflow: auto; }
.mf { padding: 12px 22px 18px; display: flex; justify-content: flex-end; gap: 10px; }
@keyframes fade { from { opacity: 0 } }
@keyframes pop { from { transform: translateY(8px) scale(.98); opacity: 0 } }
</style>
