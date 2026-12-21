<script setup lang="ts">
// Agent guard of one space: on/off, storage, files too large to protect,
// held deletions, delete brake thresholds and checkpoints (create, compare,
// restore, delete). Mounted as a tab of SpaceDetail.
import { computed, onMounted, ref, watch } from 'vue'
import { api, type Checkpoint, type Space } from '../api'
import { act, store } from '../store'
import { t } from '../i18n'
import { bytes, num, time, ago } from '../util'
import Icon from './Icon.vue'

const props = defineProps<{ space: Space }>()
const g = computed(() => props.space.guard)
const mcpOff = computed(() => store.state?.settings.mcp === 'off')
const base = computed(() => `/spaces/${props.space.id}`)

const cps = ref<Checkpoint[] | null>(null)
const all = ref(false)
const label = ref('')
const open = ref('')
const diff = ref<{ added: string[]; modified: string[]; deleted: string[] } | null>(null)
const removeNew = ref(false)
const brakeFiles = ref(50)
const brakePct = ref(25)

watch(() => g.value?.brake, b => { if (b) { brakeFiles.value = b.files; brakePct.value = b.percent } }, { immediate: true })

async function load() {
  if (!g.value?.active && !g.value?.held && !(g.value?.generations)) { cps.value = []; return }
  try { cps.value = await api<Checkpoint[]>('GET', `${base.value}/checkpoints${all.value ? '?all=1' : ''}`) } catch { cps.value = [] }
}
onMounted(load)
watch(all, load)
watch(() => g.value?.generations, load)

const setGuard = (enabled: boolean) => act(() => api('PATCH', `${base.value}/guard`, { enabled }),
  enabled ? t('已开启智能体防护') : t('已关闭智能体防护'))
const saveBrake = () => act(() => api('PATCH', `${base.value}/guard`, { brake: { files: brakeFiles.value, percent: brakePct.value, min: g.value?.brake.min ?? 10 } }), t('已更新'))
const hold = (choice: 'sync' | 'restore') => act(() => api('POST', `${base.value}/guard/hold`, { choice }),
  choice === 'sync' ? t('已同步这些删除') : t('正在恢复被删除的文件…'))

async function create() {
  const r = await act(() => api('POST', `${base.value}/checkpoints`, { label: label.value.trim() }), t('已创建检查点'))
  if (r) { label.value = ''; load() }
}
async function toggle(c: Checkpoint) {
  if (open.value === c.id) { open.value = ''; return }
  open.value = c.id; diff.value = null; removeNew.value = false
  diff.value = await act(() => api('GET', `${base.value}/checkpoints/${encodeURIComponent(c.id)}/diff`)) || null
}
async function restore(c: Checkpoint) {
  if (!confirm(t('把「{space}」恢复到 {when} 的状态？\n当前状态会先保存为“恢复前”检查点，可以随时撤销。', { space: props.space.name, when: time(c.time) }))) return
  const r: any = await act(() => api('POST', `${base.value}/checkpoints/${encodeURIComponent(c.id)}/restore`, { removeNew: removeNew.value }),
    t('已恢复，改动会同步到其它电脑'))
  if (r?.skipped?.length) alert(t('{n} 个文件无法恢复（可能超过大小上限，未保存副本）：\n{files}', { n: r.skipped.length, files: r.skipped.slice(0, 10).map((x: any) => x.path).join('\n') }))
  open.value = ''
  load()
}
async function remove(c: Checkpoint) {
  if (!confirm(t('删除检查点「{label}」？', { label: c.label || time(c.time) }))) return
  await act(() => api('DELETE', `${base.value}/checkpoints/${encodeURIComponent(c.id)}`), t('已删除检查点'))
  load()
}
function origin(o: string): string {
  if (o === 'user') return t('你创建的')
  if (o === 'before-restore') return t('恢复前')
  if (o === 'brake') return t('删除保护')
  if (o === 'auto') return t('自动记录')
  if (o.startsWith('agent:')) return t('智能体 {name}', { name: o.slice(6) })
  return o
}
</script>

<template>
  <div class="gd">
    <div class="card pad">
      <div class="between">
        <div class="grow">
          <h2>{{ t('智能体防护') }}</h2>
          <div class="small muted">{{ t('在本机保留每个改动前的文件副本，可以一键恢复到任意检查点；大量删除会先暂停同步，等你确认。') }}</div>
        </div>
        <label class="sw"><input type="checkbox" :checked="g?.enabled" @change="setGuard(($event.target as HTMLInputElement).checked)" /> {{ g?.enabled ? t('已开启') : t('已关闭') }}</label>
      </div>
      <div v-if="!g?.enabled && mcpOff" class="small muted note">{{ t('智能体权限为“关闭”时默认不开启；开启智能体权限后，所有空间会自动开启防护。') }}</div>
      <div v-if="g?.failed" class="msg err small"><Icon name="alert" :size="14" /> {{ t('防护暂时停止，已交还同步引擎自行监控：{err}', { err: g.failed }) }}</div>
      <div v-else-if="g?.error" class="msg warn small">{{ g.error }}</div>
      <div v-if="g && (g.enabled || g.generations)" class="stats">
        <div><span class="muted small">{{ t('副本占用') }}</span><b>{{ bytes(g.storageBytes) }}</b><span class="small faint">{{ t('上限 {size}', { size: bytes(g.quota) }) }}</span></div>
        <div><span class="muted small">{{ t('受保护的文件') }}</span><b>{{ num(g.files - g.unprotected) }}</b></div>
        <div><span class="muted small">{{ t('检查点') }}</span><b>{{ num(g.checkpoints) }}</b><span class="small faint">{{ t('{n} 次自动记录', { n: num(g.generations) }) }}</span></div>
        <div><span class="muted small">{{ t('最近改动') }}</span><b>{{ g.lastChange && !g.lastChange.startsWith('0001') ? ago(g.lastChange) : '—' }}</b></div>
      </div>
      <div v-if="g?.unprotected" class="msg warn small col">
        <b>{{ t('{n} 个文件超过 {size}，没有保存副本，检查点无法恢复它们', { n: num(g.unprotected), size: bytes(g.maxFileSize) }) }}</b>
        <div v-for="p in g.unprotectedSample || []" :key="p" class="mono ellipsis">{{ p }}</div>
      </div>
    </div>

    <div v-if="g?.held" class="msg warn col">
      <b>{{ t('{n} 个文件的删除已暂停同步，等待你确认', { n: num(g.holdCount || 0) }) }}</b>
      <div v-for="p in g.holdSample || []" :key="p" class="mono small ellipsis">{{ p }}</div>
      <div class="row">
        <button class="btn sm primary" @click="hold('restore')">{{ t('恢复这些文件') }}</button>
        <button class="btn sm" @click="hold('sync')">{{ t('同步这些删除') }}</button>
      </div>
    </div>

    <div v-if="g?.enabled" class="card pad">
      <h2>{{ t('检查点') }}</h2>
      <div class="row create">
        <input class="input" v-model="label" :placeholder="t('检查点名称（可选），例如：重构之前')" @keyup.enter="create" />
        <button class="btn primary" :disabled="!g.active" @click="create"><Icon name="plus" /> {{ t('创建检查点') }}</button>
      </div>
      <label class="chk small muted"><input type="checkbox" v-model="all" /> {{ t('显示每次改动的自动记录（保留 7 天）') }}</label>
      <div class="list">
        <div v-if="cps === null" class="empty">{{ t('正在加载…') }}</div>
        <template v-for="c in cps || []" :key="c.id">
          <div class="item click" @click="toggle(c)">
            <Icon name="history" />
            <div class="grow ellipsis">
              <b>{{ c.label || time(c.time) }}</b> <span class="badge">{{ origin(c.origin) }}</span>
              <div class="small muted">{{ time(c.time) }} · {{ t('{n} 个文件', { n: num(c.files) }) }}<template v-if="c.added || c.modified || c.deleted"> · {{ t('新增 {a} · 修改 {m} · 删除 {d}', { a: c.added, m: c.modified, d: c.deleted }) }}</template></div>
            </div>
          </div>
          <div v-if="open === c.id" class="detail">
            <div v-if="!diff" class="small muted">{{ t('正在比较…') }}</div>
            <template v-else>
              <div class="small">{{ t('与现在相比：新增 {a} · 修改 {m} · 删除 {d}', { a: diff.added.length, m: diff.modified.length, d: diff.deleted.length }) }}</div>
              <div class="files mono small">
                <div v-for="p in diff.added.slice(0, 50)" :key="'a' + p" class="ellipsis add">+ {{ p }}</div>
                <div v-for="p in diff.modified.slice(0, 50)" :key="'m' + p" class="ellipsis">~ {{ p }}</div>
                <div v-for="p in diff.deleted.slice(0, 50)" :key="'d' + p" class="ellipsis del">− {{ p }}</div>
              </div>
              <div class="row">
                <label class="chk small"><input type="checkbox" v-model="removeNew" /> {{ t('同时移除之后新建的文件') }}</label>
                <span class="grow" />
                <button v-if="c.checkpoint" class="btn sm ghost" @click="remove(c)"><Icon name="trash" /> {{ t('删除') }}</button>
                <button class="btn sm primary" @click="restore(c)">{{ t('恢复到这里') }}</button>
              </div>
            </template>
          </div>
        </template>
        <div v-if="cps && !cps.length" class="empty small">{{ t('还没有检查点。智能体或你可以在大改动之前创建一个。') }}</div>
      </div>
    </div>

    <div v-if="g?.enabled" class="card pad">
      <h2>{{ t('删除保护') }}</h2>
      <div class="small muted">{{ t('一次删除的文件达到下面任一数量时，先暂停同步并请你确认。') }}</div>
      <div class="row brake">
        <label class="small">{{ t('文件数') }} <input class="input num" type="number" min="1" v-model.number="brakeFiles" /></label>
        <label class="small">{{ t('占比 %') }} <input class="input num" type="number" min="1" max="100" v-model.number="brakePct" /></label>
        <button class="btn sm" @click="saveBrake">{{ t('保存') }}</button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.gd { display: grid; gap: 16px; }
.pad { padding: 18px 20px; box-shadow: none; display: grid; gap: 10px; }
h2 { font-size: 15px; margin: 0 0 2px; }
.sw { display: flex; align-items: center; gap: 6px; white-space: nowrap; cursor: pointer; }
.note { margin-top: 2px; }
.stats { display: grid; grid-template-columns: repeat(4, 1fr); gap: 12px; }
.stats > div { display: grid; gap: 2px; }
.msg { padding: 10px 14px; border-radius: 10px; display: flex; gap: 6px; align-items: center; }
.msg.col { display: grid; gap: 4px; }
.msg.err { background: var(--danger-weak); color: var(--danger); }
.msg.warn { background: var(--warn-weak); color: var(--warn); }
.create .input { flex: 1; }
.chk { display: flex; gap: 6px; align-items: center; cursor: pointer; }
.item.click { cursor: pointer; }
.item.click:hover { background: var(--hover); }
.detail { padding: 8px 16px 12px 46px; background: var(--hover); display: grid; gap: 8px; }
.files { max-height: 200px; overflow: auto; display: grid; gap: 1px; }
.add { color: var(--ok); } .del { color: var(--danger); }
.brake { gap: 14px; align-items: center; }
.num { width: 80px; }
@media (max-width: 900px) { .stats { grid-template-columns: repeat(2, 1fr); } }
</style>
