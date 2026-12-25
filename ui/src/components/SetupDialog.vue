<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { api, type Space } from '../api'
import { store, refresh, toast } from '../store'
import { bytes } from '../util'
import { t } from '../i18n'
import Modal from './Modal.vue'
import FolderBrowser from './FolderBrowser.vue'
import Icon from './Icon.vue'

const s = computed(() => store.state!)
const offered = computed(() => s.value.spaces.filter(x => !x.localPath && x.membership !== 'none'))
const rows = reactive<Record<string, { sync: boolean; path: string }>>({})
const autoJoin = ref(true)
const busy = ref(false)
const err = ref('')
const browsing = ref<Space | null>(null)
const sep = computed(() => (s.value.app.os === 'windows' ? '\\' : '/'))

onMounted(async () => {
  for (const x of offered.value) {
    rows[x.id] = { sync: true, path: '' }
    try { rows[x.id].path = (await api<{ path: string }>('GET', '/setup/suggest?id=' + encodeURIComponent(x.id) + '&name=' + encodeURIComponent(x.name))).path } catch {}
  }
})

async function choose(x: Space) {
  if (s.value.app.mode === 'gui') {
    try { const r = await api<{ path: string }>('POST', '/pick-folder'); if (r.path) rows[x.id].path = r.path + sep.value + x.name; return } catch {}
  }
  browsing.value = x
}
async function start() {
  busy.value = true; err.value = ''
  try {
    await api('POST', '/setup', { autoJoin: autoJoin.value, spaces: offered.value.map(x => ({ id: x.id, sync: rows[x.id]?.sync, path: rows[x.id]?.path })) })
    toast(t('设置完成，开始同步'))
    await refresh()
  } catch (e: any) { err.value = e.message } finally { busy.value = false }
}
async function skip() { await api('POST', '/setup/skip'); await refresh() }
const total = computed(() => offered.value.filter(x => rows[x.id]?.sync).reduce((n, x) => n + (x.globalBytes || 0), 0))
const holders = (x: Space) => x.members.filter(m => m.status === 'joined' && !m.isMe).map(m => m.name).join('、')
</script>

<template>
  <Modal :title="t('选择要同步到这台电脑的内容')" :width="620" @close="skip">
    <FolderBrowser v-if="browsing" :start="s.settings.syncRoot" @pick="p => { rows[browsing!.id].path = p + sep + browsing!.name; browsing = null }" />
    <template v-else>
      <p class="muted" style="margin-top:0">{{ t('你的账号里有 {n} 个同步空间。勾选需要的，并选好每个空间放在这台电脑的哪里。', { n: offered.length }) }}</p>
      <div class="list">
        <div v-for="x in offered" :key="x.id" class="row-item" :class="{ off: !rows[x.id]?.sync }">
          <label class="check"><input type="checkbox" v-model="rows[x.id].sync" v-if="rows[x.id]" /></label>
          <div class="grow">
            <div class="between"><b class="ellipsis">{{ x.name }}</b><span class="small muted nowrap">{{ x.globalBytes ? bytes(x.globalBytes) : '' }}</span></div>
            <div class="small muted ellipsis">{{ holders(x) ? t('在 {devices} 上', { devices: holders(x) }) : '' }}</div>
            <div v-if="rows[x.id]?.sync" class="path row">
              <input class="input mono sm" v-model="rows[x.id].path" spellcheck="false" />
              <button class="btn sm" @click="choose(x)"><Icon name="folder" :size="14" /> {{ t('选择…') }}</button>
            </div>
          </div>
        </div>
      </div>
      <label class="auto"><input type="checkbox" v-model="autoJoin" /> {{ t('以后新建的空间也自动同步到这台电脑（保存到 {path}）', { path: s.settings.syncRoot }) }}</label>
      <div v-if="err" class="err">{{ err }}</div>
    </template>
    <template #footer v-if="!browsing">
      <span class="small muted grow">{{ total ? t('将下载约 {size}', { size: bytes(total) }) : '' }}</span>
      <button class="btn" @click="skip">{{ t('全部用默认位置') }}</button>
      <button class="btn primary" :disabled="busy" @click="start">{{ busy ? t('请稍候…') : t('开始同步') }}</button>
    </template>
  </Modal>
</template>

<style scoped>
.list { display: grid; gap: 8px; max-height: 52vh; overflow: auto; }
.row-item { display: flex; gap: 12px; padding: 12px; border: 1px solid var(--line); border-radius: 12px; }
.row-item.off { opacity: .6; }
.check { padding-top: 2px; }
.path { margin-top: 8px; }
.input.sm { height: 32px; font-size: 12px; }
.auto { display: flex; gap: 8px; align-items: center; margin-top: 14px; font-size: 13px; }
.nowrap { white-space: nowrap; }
.err { color: var(--danger); margin-top: 10px; white-space: pre-line; }
</style>
