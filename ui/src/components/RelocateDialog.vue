<script setup lang="ts">
import { computed, ref } from 'vue'
import { api, type Space } from '../api'
import { store, act } from '../store'
import { basename } from '../util'
import Modal from './Modal.vue'
import FolderBrowser from './FolderBrowser.vue'
import Icon from './Icon.vue'
import { t } from '../i18n'

const props = defineProps<{ space: Space }>()
const emit = defineEmits<{ close: [] }>()
const s = computed(() => store.state!)
const sep = computed(() => (s.value.app.os === 'windows' ? '\\' : '/'))
const move = ref(true)
const target = ref('')
const browsing = ref(false)
const busy = ref(false)
const folderName = computed(() => basename(props.space.localPath) || props.space.name)

function picked(p: string) {
  target.value = move.value ? p.replace(/[\\/]+$/, '') + sep.value + folderName.value : p
  browsing.value = false
}
async function choose() {
  if (s.value.app.mode === 'gui') {
    try { const r = await api<{ path: string }>('POST', '/pick-folder'); if (r.path) picked(r.path); return } catch {}
  }
  browsing.value = true
}
async function submit() {
  busy.value = true
  const ok = await act(() => api('POST', `/spaces/${props.space.id}/relocate`, { path: target.value, move: move.value }),
    move.value ? t('正在移动，完成后会通知你') : t('已切换到新位置'))
  busy.value = false
  if (ok !== undefined) emit('close')
}
</script>

<template>
  <Modal :title="t('更改「{name}」在本机的位置', { name: space.name })" :width="560" @close="emit('close')">
    <FolderBrowser v-if="browsing" :start="s.settings.syncRoot" @pick="picked" />
    <template v-else>
      <div class="small muted">{{ t('当前位置') }}</div>
      <div class="mono cur">{{ space.localPath }}</div>
      <div class="opts">
        <label class="opt card" :class="{ on: move }" @click="move = true; target = ''">
          <Icon name="move" /><div><b>{{ t('移动到新位置') }}</b><div class="small muted">{{ t('整个文件夹搬过去，不会重新下载，其它电脑不受影响。') }}</div></div>
        </label>
        <label class="opt card" :class="{ on: !move }" @click="move = false; target = ''">
          <Icon name="folder" /><div><b>{{ t('改用另一个已有的文件夹') }}</b><div class="small muted">{{ t('与其它电脑合并：缺的文件会下载，多出的会上传，内容不同的文件两份都保留。原文件夹保持不动。') }}</div></div>
        </label>
      </div>
      <div class="field"><label>{{ move ? t('新位置（选择要放到哪个文件夹里）') : t('要使用的文件夹') }}</label>
        <div class="row"><input class="input mono" v-model="target" spellcheck="false" :placeholder="t('点右边选择')" /><button class="btn" @click="choose">{{ t('选择…') }}</button></div>
      </div>
    </template>
    <template #footer v-if="!browsing">
      <button class="btn" @click="emit('close')">{{ t('取消') }}</button>
      <button class="btn primary" :disabled="busy || !target" @click="submit">{{ move ? t('移动') : t('切换') }}</button>
    </template>
  </Modal>
</template>

<style scoped>
.cur { margin: 2px 0 14px; word-break: break-all; }
.opts { display: grid; gap: 8px; margin-bottom: 14px; }
.opt { display: flex; gap: 12px; padding: 12px; box-shadow: none; cursor: pointer; align-items: flex-start; }
.opt.on { border-color: var(--primary); background: var(--primary-weak); }
</style>
