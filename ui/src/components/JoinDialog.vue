<script setup lang="ts">
import { computed, ref } from 'vue'
import { api, type Space } from '../api'
import { store, act } from '../store'
import { bytes } from '../util'
import Modal from './Modal.vue'
import FolderBrowser from './FolderBrowser.vue'
import { t } from '../i18n'

const props = defineProps<{ space: Space }>()
const emit = defineEmits<{ close: [] }>()
const s = computed(() => store.state!)
const sep = computed(() => (s.value.app.os === 'windows' ? '\\' : '/'))
const path = ref(s.value.settings.syncRoot + sep.value + props.space.name)
const browsing = ref(false)
const busy = ref(false)

async function choose() {
  if (s.value.app.mode === 'gui') {
    try { const r = await api<{ path: string }>('POST', '/pick-folder'); if (r.path) path.value = r.path + sep.value + props.space.name; return } catch {}
  }
  browsing.value = true
}
async function join() {
  busy.value = true
  const ok = await act(() => api('POST', `/spaces/${props.space.id}/join`, { path: path.value }), t('「{name}」开始同步', { name: props.space.name }))
  busy.value = false
  if (ok) emit('close')
}
</script>
<template>
  <Modal :title="t('在本机同步「{name}」', { name: space.name })" @close="emit('close')">
    <FolderBrowser v-if="browsing" :start="s.settings.syncRoot" @pick="p => { path = p + sep + space.name; browsing = false }" />
    <template v-else>
      <p class="muted" style="margin-top:0">{{ space.globalBytes ? t('大约 {size}，将下载到下面的位置，之后自动保持同步。', { size: bytes(space.globalBytes) }) : t('将下载到下面的位置，之后自动保持同步。') }}</p>
      <div class="field"><label>{{ t('保存位置') }}</label>
        <div class="row"><input class="input mono" v-model="path" spellcheck="false" /><button class="btn" @click="choose">{{ t('选择…') }}</button></div>
      </div>
    </template>
    <template #footer v-if="!browsing">
      <button class="btn" @click="emit('close')">{{ t('取消') }}</button>
      <button class="btn primary" :disabled="busy" @click="join">{{ busy ? t('请稍候…') : t('开始同步') }}</button>
    </template>
  </Modal>
</template>
