<script setup lang="ts">
// Delete brake ("删除保护"): the agent guard held a large batch of
// deletions. Only the user decides whether they reach the other computers.
import { computed, ref } from 'vue'
import { api, type Approval } from '../api'
import { act, go, store } from '../store'
import { t } from '../i18n'
import { num } from '../util'
import Icon from './Icon.vue'

const props = defineProps<{ approvals: Approval[] }>()
const later = ref<string[]>([])
const busy = ref(false)
const ap = computed(() => props.approvals.find(a => !later.value.includes(a.id)))
const more = computed(() => Math.max(0, (ap.value?.count || 0) - (ap.value?.sample?.length || 0)))

async function answer(syncDeletes: boolean) {
  const a = ap.value
  if (!a) return
  if (syncDeletes && !confirm(t('确定同步这些删除？其它电脑上的这 {n} 个文件也会被删除（它们的旧版本会进入历史版本）。', { n: num(a.count || 0) }))) return
  busy.value = true
  await act(() => api('POST', '/approvals/' + a.id, { approve: syncDeletes }),
    syncDeletes ? t('已同步这些删除') : t('正在恢复被删除的文件…'))
  busy.value = false
}
function inspect() {
  const a = ap.value
  if (!a) return
  later.value.push(a.id)
  const sp = store.state?.spaces.find(x => x.folderId === a.folderId)
  if (sp) go('space', sp.id) // the space's guard tab lists the held files
}
</script>

<template>
  <div v-if="ap" class="mask">
    <div class="dlg card">
      <div class="ic"><Icon name="alert" :size="26" /></div>
      <h2>{{ t('已暂停同步大量删除') }}</h2>
      <p>{{ t('「{space}」中有 {n} 个文件被删除（原有 {total} 个）。为防止误删扩散到你的其它电脑，这些删除暂时没有同步出去。', { space: ap.space || '', n: num(ap.count || 0), total: num(ap.total || 0) }) }}</p>
      <div class="files mono small">
        <div v-for="p in ap.sample || []" :key="p" class="ellipsis">{{ p }}</div>
        <div v-if="more > 0" class="muted">{{ t('……还有 {n} 个', { n: num(more) }) }}</div>
      </div>
      <p class="small muted">{{ t('如果是你或智能体有意删除的，选择“同步这些删除”。如果不是，选择“恢复这些文件”，文件会放回原处。智能体不能替你做这个决定；在你选择之前，这个空间的其它改动也会暂停同步。') }}</p>
      <div class="btns">
        <a class="small grow" @click="inspect">{{ t('稍后决定') }}</a>
        <button class="btn" :disabled="busy" @click="answer(true)">{{ t('同步这些删除') }}</button>
        <button class="btn primary" :disabled="busy" @click="answer(false)" autofocus><Icon name="history" /> {{ t('恢复这些文件') }}</button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.mask { position: fixed; inset: 0; background: rgba(15, 20, 30, .45); display: grid; place-items: center; z-index: 90; padding: 20px; }
.dlg { width: min(500px, 94vw); padding: 24px; display: grid; gap: 12px; }
.ic { width: 48px; height: 48px; border-radius: 14px; background: var(--warn-weak); color: var(--warn); display: grid; place-items: center; }
h2 { font-size: 17px; margin: 0; }
.files { background: var(--hover); border-radius: 10px; padding: 10px 14px; max-height: 180px; overflow: auto; display: grid; gap: 2px; }
.btns { display: flex; align-items: center; gap: 10px; margin-top: 4px; }
p { margin: 0; }
</style>
