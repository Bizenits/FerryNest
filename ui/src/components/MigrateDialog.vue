<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { api } from '../api'
import { act, refresh, tplNames } from '../store'
import { t } from '../i18n'
import { modeLabel, shortPath } from '../util'
import Modal from './Modal.vue'
import Icon from './Icon.vue'

interface LegacyFolder {
  id: string; label: string; path: string; mode: string; exists: boolean; paused: boolean
  sharedWith: string[]; spaceId?: string; spaceName?: string; migrated: boolean; problem?: string
}
interface Scan { found: boolean; configDir?: string; running: boolean; folders: LegacyFolder[]; pending: number }
interface Result { id: string; label: string; ok: boolean; action?: string; error?: string; templates?: string[] }

const props = defineProps<{ preselect?: string }>()
const emit = defineEmits<{ close: [] }>()
const scan = ref<Scan | null>(null)
const picked = ref<string[]>([])
const pauseOld = ref(true)
const busy = ref(false)
const results = ref<Result[] | null>(null)

onMounted(async () => {
  scan.value = await api<Scan>('GET', '/legacy')
  const ok = scan.value.folders.filter(f => !f.migrated && !f.problem)
  picked.value = props.preselect ? ok.filter(f => f.id === props.preselect || f.path === props.preselect).map(f => f.id) : ok.map(f => f.id)
})

const others = computed(() => {
  const s = new Set<string>()
  scan.value?.folders.filter(f => picked.value.includes(f.id)).forEach(f => f.sharedWith.forEach(d => s.add(d)))
  return [...s]
})
function toggle(id: string) { const i = picked.value.indexOf(id); i >= 0 ? picked.value.splice(i, 1) : picked.value.push(id) }


async function migrate() {
  busy.value = true
  const r = await act(() => api<Result[]>('POST', '/legacy/migrate', { ids: picked.value, pauseOld: pauseOld.value }))
  busy.value = false
  if (r) { results.value = r; await refresh() }
}
</script>

<template>
  <Modal :title="t('从 Syncthing 迁移')" :width="600" @close="emit('close')">
    <div v-if="!scan" class="muted">{{ t('正在查找…') }}</div>

    <template v-else-if="results">
      <div class="list card">
        <div v-for="r in results" :key="r.id" class="item">
          <Icon :name="r.ok ? 'check' : 'alert'" :class="r.ok ? 'ok' : 'bad'" />
          <div class="grow"><b>{{ r.label || r.id }}</b>
            <div class="small muted">{{ r.ok ? (r.action === 'joined' ? t('已接管账号中的已有空间') : t('已成为同步空间，其它电脑会自动同步')) : r.error }}</div>
            <div v-if="r.templates?.length" class="small muted">{{ t('已自动排除：{names}。可在空间的「设置」中修改', { names: tplNames(r.templates) }) }}</div>
          </div>
        </div>
      </div>
      <p class="small muted">{{ t('文件都留在原来的位置，不需要重新下载。旧 Syncthing 中对应的文件夹已暂停，随时可以在它的界面中恢复。') }}</p>
    </template>

    <template v-else>
      <p class="muted lead">{{ t('把 Syncthing 里的文件夹直接变成 FerryNest 空间：文件留在原地，不需要重新下载。在其它电脑上做同样的操作，会自动识别出是同一个文件夹。') }}</p>
      <div class="list card">
        <label v-for="f in scan.folders" :key="f.id" class="item" :class="{ off: f.migrated || !!f.problem }">
          <input type="checkbox" :checked="picked.includes(f.id)" :disabled="f.migrated || !!f.problem" @change="toggle(f.id)" />
          <div class="grow">
            <div class="row"><b class="ellipsis">{{ f.label }}</b>
              <span v-if="f.migrated" class="badge ok">{{ t('已迁移') }}</span>
              <span v-else-if="f.spaceId" class="badge blue">{{ t('接管已有空间「{name}」', { name: f.spaceName }) }}</span>
              <span v-if="f.mode && f.mode !== 'sendreceive'" class="badge">{{ modeLabel(f.mode) }}</span>
            </div>
            <div class="small muted mono ellipsis">{{ shortPath(f.path) }}</div>
            <div v-if="f.problem" class="small bad">{{ f.problem }}</div>
            <div v-else-if="f.sharedWith.length" class="small muted">{{ t('原来同步给：{devices}', { devices: f.sharedWith.join(', ') }) }}</div>
          </div>
        </label>
      </div>
      <label class="chk"><input type="checkbox" v-model="pauseOld" />
        <span>{{ t('同时暂停旧 Syncthing 中的这些文件夹（推荐，避免两个程序同时处理同一批文件）') }}</span></label>
      <div v-if="others.length" class="warn small">{{ t('这些文件夹原来还和 {devices} 同步。迁移后，只有安装了 FerryNest 并登录同一账号的电脑会继续同步；手机等设备暂不支持。', { devices: others.join(', ') }) }}</div>
    </template>

    <template #footer>
      <button class="btn" @click="emit('close')">{{ results ? t('完成') : t('取消') }}</button>
      <button v-if="!results" class="btn primary" :disabled="busy || !picked.length" @click="migrate">
        {{ busy ? t('正在迁移…') : t('迁移 {n} 个文件夹', { n: picked.length }) }}</button>
    </template>
  </Modal>
</template>

<style scoped>
.lead { margin-top: 0; }
.list { box-shadow: none; max-height: 320px; overflow: auto; margin-bottom: 14px; }
.item { cursor: pointer; align-items: flex-start; }
.item.off { opacity: .6; cursor: default; }
.item input { margin-top: 4px; }
.chk { display: flex; gap: 8px; align-items: flex-start; font-size: 13px; cursor: pointer; margin-bottom: 10px; }
.warn { background: var(--warn-weak); color: var(--warn); border-radius: 10px; padding: 10px 12px; }
.ok { color: var(--ok); } .bad { color: var(--danger); }
</style>
