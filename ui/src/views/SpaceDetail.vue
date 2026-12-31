<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '../api'
import { store, act, go, tplNames } from '../store'
import { bytes, num, stateLabel, modeLabel, modeDesc, time, ago, shortPath, connLabel, rate, duration } from '../util'
import Icon from '../components/Icon.vue'
import JoinDialog from '../components/JoinDialog.vue'
import RelocateDialog from '../components/RelocateDialog.vue'
import SpaceGuard from '../components/SpaceGuard.vue'
import FleetStatus from '../components/FleetStatus.vue'
import { t } from '../i18n'

const props = defineProps<{ id: string }>()
const s = computed(() => store.state!)
const sp = computed(() => s.value.spaces.find(x => x.id === props.id))
const tab = ref('overview')
const here = computed(() => !!sp.value?.localPath)
const joining = ref(false)
const relocating = ref(false)

// --- activity
const activity = ref<any[]>([])
// --- versions
const versions = ref<any[] | null>(null)
const vq = ref('')
const vOpen = ref<string>('')
// --- conflicts
const conflicts = ref<any[] | null>(null)
// --- settings
const name = ref('')
const custom = ref('')
const tpl = ref<string[]>([])
const days = ref(30)

watch(sp, x => {
  if (x && !name.value) { name.value = x.name; custom.value = x.ignore.custom || ''; tpl.value = [...(x.ignore.templates || [])]; days.value = x.versioningDays }
}, { immediate: true })

watch(tab, loadTab)
async function loadTab() {
  if (!sp.value) return
  if (tab.value === 'activity') activity.value = await api('GET', '/activity?folder=' + sp.value.folderId)
  if (tab.value === 'history') { versions.value = null; versions.value = await act(() => api<any[]>('GET', `/spaces/${props.id}/versions`)) || [] }
  if (tab.value === 'conflicts') { conflicts.value = null; conflicts.value = await act(() => api<any[]>('GET', `/spaces/${props.id}/conflicts`)) || [] }
}
const filteredVersions = computed(() => (versions.value || []).filter(v => !vq.value || v.path.toLowerCase().includes(vq.value.toLowerCase())).slice(0, 300))

async function restore(path: string, vt: string, generation?: string) {
  await act(() => api('POST', `/spaces/${props.id}/restore`, { path, versionTime: vt, generation }), t('已恢复，当前文件已存入历史版本'))
  loadTab()
}
async function resolve(path: string, keep: string) {
  await act(() => api('POST', `/spaces/${props.id}/conflicts`, { path, keep }), t('冲突已处理'))
  loadTab()
}
const patch = (body: any, msg?: string) => act(() => api('PATCH', `/spaces/${props.id}`, body), msg)
function toggleTpl(id: string) { const i = tpl.value.indexOf(id); i >= 0 ? tpl.value.splice(i, 1) : tpl.value.push(id) }
async function saveIgnore() { await patch({ ignore: { templates: tpl.value, custom: custom.value } }, t('忽略规则已更新，所有电脑同时生效')) }
async function excludeSuggested() {
  const ig = sp.value!.ignore
  tpl.value = [...new Set([...(ig.templates || []), ...(sp.value!.suggestIgnore || [])])]
  await patch({ ignore: { templates: tpl.value, custom: ig.custom || '' } }, t('忽略规则已更新，所有电脑同时生效'))
}
async function leave() {
  if (!confirm(t('在这台电脑上停止同步「{name}」？\n本地文件会保留，其它电脑不受影响。', { name: sp.value!.name }))) return
  await act(() => api('POST', `/spaces/${props.id}/leave`), t('已停止在本机同步'))
  go('spaces')
}
async function remove() {
  if (!confirm(t('删除空间「{name}」？\n所有电脑都会停止同步它，但每台电脑上的文件都会保留。', { name: sp.value!.name }))) return
  await act(() => api('DELETE', `/spaces/${props.id}`), t('空间已删除，文件已保留'))
  go('spaces')
}
const others = computed(() => s.value.devices.filter(d => !d.isMe && !sp.value?.members.some(m => m.deviceRowId === d.id)))
const devConn = (rowId: string) => s.value.devices.find(d => d.id === rowId)
</script>

<template>
  <div v-if="!sp" class="empty">{{ t('空间不存在或已被删除。') }}<a @click="go('spaces')">{{ t('返回') }}</a></div>
  <template v-else>
    <a class="back small" @click="go('spaces')"><Icon name="back" :size="14" /> {{ t('同步空间') }}</a>
    <div class="head">
      <div class="ficon" :class="sp.state"><Icon name="folder" :size="26" /></div>
      <div class="grow">
        <h1 class="ellipsis">{{ sp.name }}</h1>
        <div class="muted small ellipsis mono">{{ here ? sp.localPath : t('尚未在这台电脑上同步') }}<a v-if="here && !sp.moving" class="chg" @click="relocating = true">{{ t('更改位置') }}</a></div>
      </div>
      <template v-if="here">
        <button class="btn" @click="act(() => api('POST', '/open', { spaceId: sp!.id }))"><Icon name="open" /> {{ t('打开') }}</button>
        <button class="btn" @click="patch({ paused: !sp.paused }, sp.paused ? t('已继续同步') : t('已暂停'))"><Icon :name="sp.paused ? 'play' : 'pause'" /> {{ sp.paused ? t('继续') : t('暂停') }}</button>
        <button class="btn icon" :title="t('立即检查本地改动')" @click="act(() => api('POST', `/spaces/${sp!.id}/scan`), t('正在检查文件…'))"><Icon name="scan" /></button>
      </template>
      <button v-else class="btn primary" @click="joining = true">{{ t('在本机同步') }}</button>
    </div>

    <FleetStatus v-if="here" :space="sp" />
    <div v-if="sp.moving" class="msg info"><Icon name="move" /> {{ t('正在把文件夹移动到新位置，期间暂停同步，完成后自动继续。') }}</div>
    <div v-if="sp.moveError" class="msg err between"><span>{{ t('更改位置失败：{err}', { err: sp.moveError }) }}</span><a @click="act(() => api('POST', `/spaces/${sp!.id}/relocate/clear`))">{{ t('知道了') }}</a></div>
    <div class="stats card" v-if="here">
      <div><span class="muted small">{{ t('状态') }}</span><b :class="'st-' + sp.state">{{ stateLabel(sp.state) }}{{ sp.state === 'syncing' ? ' ' + Math.floor(sp.progress) + '%' : '' }}</b></div>
      <div><span class="muted small">{{ t('大小') }}</span><b>{{ bytes(sp.globalBytes) }}</b></div>
      <div><span class="muted small">{{ t('文件') }}</span><b>{{ num(sp.globalFiles) }}</b></div>
      <div><span class="muted small">{{ t('待同步') }}</span><b>{{ sp.needFiles ? t('{n} 个 · {size}', { n: num(sp.needFiles), size: bytes(sp.needBytes) }) : t('无') }}</b></div>
      <div><span class="muted small">{{ t('速度') }}</span><b>{{ sp.rate ? rate(sp.rate) : '—' }}<span v-if="sp.eta > 0" class="small muted"> · {{ duration(sp.eta) }}</span></b></div>
      <div><span class="muted small">{{ t('磁盘剩余') }}</span><b :class="{ 'st-error': sp.diskTotal && sp.diskFree < 2 * 1024 ** 3 }">{{ sp.diskTotal ? bytes(sp.diskFree) : '—' }}</b></div>
      <div><span class="muted small">{{ t('本机方式') }}</span><b>{{ modeLabel(sp.mode) }}</b></div>
    </div>
    <div v-if="here && (sp.state === 'syncing' || sp.state === 'scanning')" class="bar big"><i :style="{ width: Math.max(2, sp.progress) + '%' }" /></div>
    <div v-if="sp.engineError" class="msg err"><Icon name="alert" /> {{ sp.engineError }}</div>
    <div v-if="sp.errors.length" class="msg err">
      <div><b>{{ t('{n} 个文件同步失败', { n: sp.errors.length }) }}</b></div>
      <div v-for="e in sp.errors.slice(0, 5)" :key="e.path" class="small mono">{{ e.path }}：{{ e.error }}</div>
    </div>
    <div v-if="sp.localChanged > 0" class="msg warn between">
      <span>{{ t('本机有 {n} 处修改没有被同步出去（{mode}模式）。', { n: sp.localChanged, mode: modeLabel(sp.mode) }) }}</span>
      <button class="btn sm" @click="act(() => api('POST', `/spaces/${sp!.id}/fix-local`), t('已处理'))">{{ sp.mode === 'receiveonly' ? t('还原为其它电脑的版本') : t('以本机为准覆盖') }}</button>
    </div>

    <div v-if="here && sp.suggestIgnore?.length" class="msg warn between">
      <span>{{ t('正在同步 {n} 个依赖或 Git 仓库文件，会占用大量 CPU 和磁盘。建议排除：{names}。每台电脑上已有的文件都会保留。', { n: num(sp.suggestFiles || 0), names: tplNames(sp.suggestIgnore) }) }}</span>
      <button class="btn sm" @click="excludeSuggested">{{ t('一键排除') }}</button>
    </div>

    <div class="tabs">
      <button :class="{ on: tab === 'overview' }" @click="tab = 'overview'">{{ t('同步到哪些电脑') }}</button>
      <button v-if="here" :class="{ on: tab === 'activity' }" @click="tab = 'activity'">{{ t('动态') }}</button>
      <button v-if="here" :class="{ on: tab === 'history' }" @click="tab = 'history'">{{ t('历史版本') }}</button>
      <button v-if="here" :class="{ on: tab === 'guard' }" @click="tab = 'guard'">{{ t('检查点') }}<span v-if="sp.guard?.held" class="cnt">!</span></button>
      <button v-if="here" :class="{ on: tab === 'conflicts' }" @click="tab = 'conflicts'">{{ t('冲突') }}<span v-if="sp.conflicts" class="cnt">{{ sp.conflicts }}</span></button>
      <button :class="{ on: tab === 'settings' }" @click="tab = 'settings'">{{ t('设置') }}</button>
    </div>

    <!-- devices -->
    <p v-if="tab === 'overview'" class="small muted tabhint">{{ t('不是每台电脑都需要这个空间：可以只同步到选中的电脑。移除后对方的文件会保留，只是不再更新。') }}</p>
    <div v-if="tab === 'overview'" class="card list">
      <div v-for="m in sp.members" :key="m.deviceRowId" class="item">
        <span class="dot" :class="{ on: m.isMe || m.connected }" />
        <div class="grow">
          <div><b>{{ m.name }}</b> <span v-if="m.isMe" class="badge">{{ t('本机') }}</span> <span v-if="m.status === 'invited'" class="badge warn">{{ t('等待加入') }}</span></div>
          <div class="small muted">
            {{ modeLabel(m.mode) }}
            <template v-if="!m.isMe && m.connected && devConn(m.deviceRowId)?.connection"> · {{ connLabel(devConn(m.deviceRowId)!.connection) }}</template>
            <template v-if="!m.isMe && !m.connected"> · {{ m.online ? t('在线，正在建立连接') : t('离线') }}</template>
            <template v-if="!m.isMe && m.connected && m.needBytes > 0"> · {{ t('还需发送 {size}', { size: bytes(m.needBytes) }) }}</template>
          </div>
        </div>
        <div v-if="m.status === 'joined' && !m.isMe && m.completion >= 0" class="comp">
          <div class="bar"><i :style="{ width: m.completion + '%' }" /></div><span class="small muted">{{ Math.floor(m.completion) }}%</span>
        </div>
        <button v-if="!m.isMe" class="btn ghost sm" @click="act(() => api('DELETE', `/spaces/${sp!.id}/members/${m.deviceRowId}`), t('已停止同步到「{name}」', { name: m.name }))">{{ t('不再同步到它') }}</button>
      </div>
      <div v-for="d in others" :key="d.id" class="item">
        <span class="dot" :class="{ on: d.online }" />
        <div class="grow"><b>{{ d.name }}</b><div class="small muted">{{ t('未同步此空间') }}</div></div>
        <button class="btn sm" @click="act(() => api('PUT', `/spaces/${sp!.id}/members/${d.id}`), t('已邀请，对方会自动开始同步'))">{{ t('同步到这台电脑') }}</button>
      </div>
    </div>

    <!-- activity -->
    <div v-if="tab === 'activity'" class="card list">
      <div v-for="(a, i) in activity" :key="i" class="item">
        <Icon :name="a.dir === 'up' ? 'up' : 'down'" :class="a.dir" />
        <div class="grow ellipsis"><span class="mono">{{ a.path }}</span><div v-if="a.error" class="small" style="color:var(--danger)">{{ a.error }}</div></div>
        <span class="small muted">{{ a.action === 'delete' ? t('删除') : a.dir === 'up' ? t('本机修改') : a.dir === 'agent' ? t('智能体操作') : t('已接收') }} · {{ time(a.time) }}</span>
      </div>
      <div v-if="!activity.length" class="empty">{{ t('暂时没有文件变动') }}</div>
    </div>

    <!-- history -->
    <div v-if="tab === 'history'">
      <div class="row" style="margin-bottom:12px"><input class="input" v-model="vq" :placeholder="t('搜索文件名')" /><span class="small muted nowrap">{{ t('保留 {n} 天', { n: sp.versioningDays }) }}</span></div>
      <div class="card list">
        <div v-if="versions === null" class="empty">{{ t('正在加载…') }}</div>
        <template v-for="v in filteredVersions" :key="v.path">
          <div class="item click" @click="vOpen = vOpen === v.path ? '' : v.path">
            <Icon name="history" />
            <div class="grow ellipsis"><span class="mono">{{ v.path }}</span> <span v-if="v.deleted" class="badge err">{{ t('已删除') }}</span></div>
            <span class="small muted">{{ t('{n} 个版本 · {when}', { n: v.versions.length, when: ago(v.latest) }) }}</span>
          </div>
          <div v-if="vOpen === v.path" class="versions">
            <div v-for="x in v.versions" :key="x.versionTime + (x.generation || '')" class="between vrow">
              <span class="small">{{ x.source === 'guard' ? t('{when} 本机改动前保存 · {size}', { when: time(x.versionTime), size: bytes(x.size) }) : t('{when} 被替换 · {size}', { when: time(x.versionTime), size: bytes(x.size) }) }}</span>
              <button class="btn sm" @click="restore(v.path, x.versionTime, x.generation)">{{ t('恢复这个版本') }}</button>
            </div>
          </div>
        </template>
        <div v-if="versions && !versions.length" class="empty">{{ t('还没有历史版本。') }}<br /><span class="small">{{ t('其它电脑修改或删除文件时，旧版本会保存在这里 {n} 天。', { n: sp.versioningDays }) }}</span></div>
      </div>
    </div>

    <SpaceGuard v-if="tab === 'guard'" :space="sp" />

    <!-- conflicts -->
    <div v-if="tab === 'conflicts'" class="card list">
      <div v-if="conflicts === null" class="empty">{{ t('正在查找…') }}</div>
      <div v-for="c in conflicts || []" :key="c.path" class="item conflict">
        <Icon name="conflict" />
        <div class="grow">
          <div class="mono ellipsis">{{ c.original }}</div>
          <div class="small muted">{{ t('「{device}」的版本 {when} · {size}', { device: c.device, when: time(c.modTime), size: bytes(c.size) }) }}<template v-if="c.originalExists">　{{ t('当前版本 {when} · {size}', { when: time(c.originalModTime), size: bytes(c.originalSize) }) }}</template></div>
        </div>
        <button class="btn sm" @click="act(() => api('POST', '/open', { spaceId: sp!.id, path: c.path }))">{{ t('查看') }}</button>
        <button class="btn sm" @click="resolve(c.path, 'original')">{{ t('保留当前') }}</button>
        <button class="btn sm" @click="resolve(c.path, 'conflict')">{{ t('用对方的') }}</button>
        <button class="btn sm" @click="resolve(c.path, 'both')">{{ t('都保留') }}</button>
      </div>
      <div v-if="conflicts && !conflicts.length" class="empty">{{ t('没有冲突') }} 🎉<br /><span class="small">{{ t('当同一个文件在两台电脑上同时被修改时，两个版本都会被保留，并出现在这里。') }}</span></div>
    </div>

    <!-- settings -->
    <div v-if="tab === 'settings'" class="settings">
      <div class="card pad">
        <div class="field"><label>{{ t('空间名称') }}</label>
          <div class="row"><input class="input" v-model="name" /><button class="btn" :disabled="name === sp.name" @click="patch({ name }, t('已重命名'))">{{ t('保存') }}</button></div>
        </div>
        <div class="field" v-if="here"><label>{{ t('本机位置') }}</label>
          <div class="row"><input class="input mono" :value="sp.localPath" readonly /><button class="btn" :disabled="sp.moving" @click="relocating = true">{{ t('更改…') }}</button></div>
        </div>
        <div class="field" v-if="here"><label>{{ t('本机同步方式') }}</label>
          <div class="modes">
            <div v-for="m in ['sendreceive', 'sendonly', 'receiveonly']" :key="m" class="mode" :class="{ on: sp.mode === m }" @click="patch({ mode: m }, t('已切换为{mode}', { mode: modeLabel(m) }))">
              <b>{{ modeLabel(m) }}</b><span class="small muted">{{ modeDesc(m) }}</span>
            </div>
          </div>
        </div>
        <div class="field"><label>{{ t('历史版本保留') }}</label>
          <select class="input" v-model.number="days" @change="patch({ versioningDays: days }, t('已更新'))">
            <option :value="0">{{ t('不保留') }}</option><option :value="7">{{ t('{n} 天', { n: 7 }) }}</option><option :value="30">{{ t('{n} 天', { n: 30 }) }}</option><option :value="90">{{ t('{n} 天', { n: 90 }) }}</option><option :value="365">{{ t('1 年') }}</option>
          </select>
        </div>
      </div>
      <div class="card pad">
        <h2>{{ t('不同步的内容') }} <span class="small muted">· {{ t('修改后所有电脑同时生效') }}</span></h2>
        <div class="chips">
          <span v-for="t in store.templates" :key="t.id" class="chip" :class="{ on: tpl.includes(t.id) }" :title="t.description" @click="toggleTpl(t.id)"><Icon v-if="tpl.includes(t.id)" name="check" :size="14" /> {{ t.name }}</span>
        </div>
        <div class="field" style="margin-top:14px"><label>{{ t('自定义规则（每行一个，例如 *.log、/private）') }}</label>
          <textarea class="input mono" rows="4" v-model="custom" spellcheck="false" />
        </div>
        <button class="btn primary" @click="saveIgnore">{{ t('保存忽略规则') }}</button>
      </div>
      <div class="card pad danger">
        <h2>{{ t('危险操作') }}</h2>
        <div class="between" v-if="here"><div><b>{{ t('在这台电脑上停止同步') }}</b><div class="small muted">{{ t('本地文件会保留，其它电脑不受影响') }}</div></div><button class="btn danger" @click="leave">{{ t('停止同步') }}</button></div>
        <div class="between"><div><b>{{ t('删除空间') }}</b><div class="small muted">{{ t('所有电脑都停止同步它，每台电脑上的文件都会保留') }}</div></div><button class="btn danger" @click="remove">{{ t('删除空间') }}</button></div>
      </div>
    </div>

    <JoinDialog v-if="joining" :space="sp" @close="joining = false" />
    <RelocateDialog v-if="relocating" :space="sp" @close="relocating = false" />
  </template>
</template>

<style scoped>
.back { display: inline-flex; align-items: center; gap: 4px; color: var(--muted); margin-bottom: 12px; }
.head { display: flex; align-items: center; gap: 14px; margin-bottom: 18px; }
.ficon { width: 52px; height: 52px; border-radius: 14px; display: grid; place-items: center; background: var(--primary-weak); color: var(--primary); flex: none; }
.ficon.synced { background: var(--ok-weak); color: var(--ok); }
.ficon.error { background: var(--danger-weak); color: var(--danger); }
.ficon.paused, .ficon.notHere { background: var(--hover); color: var(--muted); }
.chg { margin-left: 10px; font-family: var(--font, inherit); }
.msg.info { background: var(--primary-weak); color: var(--primary); display: flex; align-items: center; gap: 8px; }
.cnt { margin-left: 6px; background: var(--warn); color: #fff; border-radius: 8px; font-size: 11px; padding: 0 6px; }
.tabhint { margin: 0 0 8px; }
.stats { display: grid; grid-template-columns: repeat(7, 1fr); padding: 14px 18px; gap: 12px; box-shadow: none; margin-bottom: 12px; }
.stats > div { display: grid; gap: 2px; }
.stats b { font-weight: 600; }
.st-synced { color: var(--ok); } .st-error { color: var(--danger); } .st-syncing { color: var(--primary); }
.bar.big { margin-bottom: 14px; }
.msg { padding: 10px 14px; border-radius: 10px; margin-bottom: 12px; display: grid; gap: 4px; }
.msg.err { background: var(--danger-weak); color: var(--danger); }
.msg.warn { background: var(--warn-weak); color: var(--warn); display: flex; }
.comp { width: 140px; display: flex; align-items: center; gap: 8px; }
.comp .bar { flex: 1; }
.item.click { cursor: pointer; }
.item.click:hover { background: var(--hover); }
.versions { padding: 4px 16px 10px 46px; background: var(--hover); }
.vrow { padding: 6px 0; }
.up { color: var(--primary); } .down { color: var(--ok); }
.nowrap { white-space: nowrap; }
.settings { display: grid; gap: 16px; }
.pad { padding: 18px 20px; box-shadow: none; }
.chips { display: flex; flex-wrap: wrap; gap: 8px; }
.modes { display: grid; grid-template-columns: repeat(3, 1fr); gap: 8px; }
.mode { display: grid; gap: 2px; padding: 10px 12px; border: 1px solid var(--line); border-radius: 10px; cursor: pointer; }
.mode.on { border-color: var(--primary); background: var(--primary-weak); }
.danger .between { padding: 10px 0; border-top: 1px solid var(--line); }
.danger .between:first-of-type { border-top: 0; }
@media (max-width: 900px) { .stats { grid-template-columns: repeat(2, 1fr); } .modes { grid-template-columns: 1fr; } }
</style>
