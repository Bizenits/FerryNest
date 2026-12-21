<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { store, go, act } from '../store'
import { api, type Space } from '../api'
import { bytes, num, stateLabel, shortPath, rate, duration } from '../util'
import FleetStatus from '../components/FleetStatus.vue'
import Icon from '../components/Icon.vue'
import { t } from '../i18n'
import JoinDialog from '../components/JoinDialog.vue'
import MigrateDialog from '../components/MigrateDialog.vue'

const emit = defineEmits<{ create: [path: string] }>()
const s = computed(() => store.state!)
const mine = computed(() => s.value.spaces.filter(x => x.localPath || x.joining || x.membership === 'joined'))
const others = computed(() => s.value.spaces.filter(x => !x.localPath && !x.joining && x.membership !== 'joined'))
const joinSpace = ref<Space | null>(null)
const migrate = ref<{ preselect?: string } | null>(null)
const legacy = ref<{ found: boolean; pending: number } | null>(null)
async function loadLegacy() { try { legacy.value = await api('GET', '/legacy') } catch {} }
onMounted(loadLegacy)
function closeMigrate() { migrate.value = null; loadLegacy() }

async function pick() {
  try {
    const r = await api<{ path: string }>('POST', '/pick-folder')
    if (r.path) emit('create', r.path)
  } catch {
    emit('create', '') // headless: in-app folder browser
  }
}

function statusClass(x: Space) {
  return { synced: 'ok', syncing: 'blue', scanning: 'blue', starting: 'blue', moving: 'blue', error: 'err', waiting: 'warn', paused: '' }[x.state] ?? ''
}
function statusText(x: Space) {
  if (x.moving) return t('正在移动到新位置…')
  if (x.state === 'syncing') {
    let txt = x.needBytes ? t('正在同步 {p}% · 剩余 {size}', { p: Math.floor(x.progress), size: bytes(x.needBytes) }) : t('正在同步 {p}%', { p: Math.floor(x.progress) })
    if (x.rate) txt += ' · ' + rate(x.rate)
    if (x.eta > 0) txt += ' · ' + duration(x.eta)
    return txt
  }
  if (x.state === 'error') return (x.errors?.length ? t('{n} 个文件同步失败', { n: x.errors.length }) : t('出现问题'))
  return stateLabel(x.state)
}
const onlinePeers = (x: Space) => x.members.filter(m => !m.isMe && m.status === 'joined')
function open(x: Space) { act(() => api('POST', '/open', { spaceId: x.id })) }
</script>

<template>
  <div class="head between">
    <div>
      <h1>{{ t('同步空间') }}</h1>
      <p class="muted sub">{{ mine.length ? t('{n} 个文件夹在这台电脑上保持同步', { n: mine.length }) : t('把任意文件夹变成在所有电脑间自动同步的空间') }}</p>
    </div>
    <button class="btn primary" @click="pick"><Icon name="plus" /> {{ t('添加文件夹') }}</button>
  </div>

  <div v-if="legacy?.found && legacy.pending > 0" class="legacy card">
    <Icon name="sync" :size="22" />
    <div class="grow"><b>{{ t('发现 Syncthing 中的 {n} 个文件夹', { n: legacy.pending }) }}</b>
      <div class="small muted">{{ t('一键迁移到 FerryNest，文件留在原地，不需要重新下载。') }}</div></div>
    <button class="btn primary" @click="migrate = {}">{{ t('一键迁移') }}</button>
  </div>

  <div v-if="!mine.length && !others.length" class="hero card" @click="pick">
    <div class="ring"><Icon name="drop" :size="34" /></div>
    <h2>{{ t('拖入一个文件夹，或点击选择') }}</h2>
    <p class="muted">{{ t('比如你的项目目录。它会自动同步到你登录的其它电脑，') }}<br />{{ t('常见的依赖和缓存文件（如 node_modules）会被自动排除。') }}</p>
    <button class="btn primary lg" @click.stop="pick">{{ t('选择文件夹') }}</button>
  </div>

  <div v-else class="grid">
    <div v-for="x in mine" :key="x.id" class="sp card" @click="go('space', x.id)">
      <div class="top">
        <div class="ficon" :class="x.state"><Icon name="folder" :size="22" /></div>
        <div class="grow">
          <div class="name ellipsis">{{ x.name }} <FleetStatus :space="x" compact /></div>
          <div class="small muted ellipsis" :title="x.localPath">{{ shortPath(x.localPath) || t('正在准备…') }}</div>
        </div>
        <button class="btn ghost icon" :title="t('打开文件夹')" @click.stop="open(x)"><Icon name="open" /></button>
      </div>
      <div class="bar" v-if="x.state === 'syncing' || x.state === 'scanning'"><i :style="{ width: Math.max(3, x.progress) + '%' }" /></div>
      <div class="meta between">
        <span class="badge" :class="statusClass(x)">
          <Icon v-if="x.state === 'synced'" name="check" :size="12" />
          <Icon v-else-if="x.state === 'syncing' || x.state === 'scanning' || x.state === 'starting' || x.state === 'moving'" name="sync" :size="12" class="spin" />
          <Icon v-else-if="x.state === 'paused'" name="pause" :size="12" />
          <Icon v-else-if="x.state === 'error' || x.state === 'waiting'" name="alert" :size="12" />
          {{ statusText(x) }}
        </span>
        <span class="small muted">{{ t('{size} · {n} 个文件', { size: bytes(x.globalBytes), n: num(x.globalFiles) }) }}<template v-if="x.conflicts"> · <span class="warnc">{{ t('{n} 个冲突', { n: x.conflicts }) }}</span></template></span>
      </div>
      <div class="peers small muted">
        <template v-if="onlinePeers(x).length">
          <span v-for="m in onlinePeers(x)" :key="m.deviceRowId" class="peer"><span class="dot" :class="{ on: m.connected }" />{{ m.name }}</span>
        </template>
        <span v-else>{{ t('仅在本机') }} · <a @click.stop="go('devices')">{{ t('添加其它电脑') }}</a></span>
      </div>
    </div>
    <div class="sp add card" @click="pick">
      <Icon name="plus" :size="26" />
      <div>{{ t('添加文件夹') }}</div>
      <div class="small faint">{{ t('也可以直接拖进窗口') }}</div>
    </div>
  </div>

  <template v-if="others.length">
    <h2 class="sec">{{ t('其它电脑上的空间') }} <span class="muted small">· {{ t('尚未在这台电脑同步') }}</span></h2>
    <div class="card list">
      <div v-for="x in others" :key="x.id" class="item">
        <div class="ficon notHere"><Icon name="folder" /></div>
        <div class="grow">
          <div class="ellipsis"><b>{{ x.name }}</b> <span v-if="x.membership === 'invited'" class="badge blue">{{ t('邀请你加入') }}</span></div>
          <div class="small muted">{{ x.globalBytes ? bytes(x.globalBytes) + ' · ' : '' }}{{ t('在 {devices} 上同步', { devices: x.members.filter(m => m.status === 'joined').map(m => m.name).join(', ') || '—' }) }}</div>
        </div>
        <button v-if="x.legacyPath" class="btn primary sm" :title="x.legacyPath" @click="migrate = { preselect: x.legacyPath }">{{ t('接管本机已有的文件夹') }}</button>
        <button v-else class="btn primary sm" @click="joinSpace = x">{{ t('在本机同步') }}</button>
      </div>
    </div>
  </template>

  <JoinDialog v-if="joinSpace" :space="joinSpace" @close="joinSpace = null" />
  <MigrateDialog v-if="migrate" :preselect="migrate.preselect" @close="closeMigrate" />
</template>

<style scoped>
.head { margin-bottom: 22px; }
.sub { margin: 4px 0 0; }
.hero { padding: 56px 24px; text-align: center; cursor: pointer; border: 2px dashed var(--line); box-shadow: none; transition: border-color .15s, background .15s; }
.hero:hover { border-color: var(--primary); background: var(--primary-weak); }
.hero h2 { font-size: 18px; margin: 16px 0 6px; }
.hero p { margin: 0 0 20px; }
.ring { width: 76px; height: 76px; border-radius: 50%; background: var(--primary-weak); color: var(--primary); display: grid; place-items: center; margin: 0 auto; }
.grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(280px, 1fr)); gap: 16px; }
.sp { padding: 16px; cursor: pointer; display: grid; grid-template-columns: minmax(0, 1fr); gap: 12px; transition: transform .12s, box-shadow .12s; }
.sp:hover { transform: translateY(-2px); }
.top { display: flex; align-items: center; gap: 12px; }
.name { font-weight: 600; font-size: 15px; }
.ficon { width: 42px; height: 42px; border-radius: 11px; display: grid; place-items: center; background: var(--primary-weak); color: var(--primary); flex: none; }
.ficon.synced { background: var(--ok-weak); color: var(--ok); }
.ficon.error { background: var(--danger-weak); color: var(--danger); }
.ficon.paused, .ficon.notHere { background: var(--hover); color: var(--muted); }
.ficon.waiting { background: var(--warn-weak); color: var(--warn); }
.peers { display: flex; flex-wrap: wrap; gap: 4px 12px; min-height: 20px; }
.peer { display: inline-flex; align-items: center; gap: 6px; }
.add { place-content: center; justify-items: center; text-align: center; border: 2px dashed var(--line); box-shadow: none; color: var(--muted); min-height: 150px; gap: 4px; }
.add:hover { border-color: var(--primary); color: var(--primary); }
.sec { margin: 32px 0 12px; }
.legacy { display: flex; align-items: center; gap: 14px; padding: 14px 18px; margin-bottom: 18px; box-shadow: none; border-color: var(--primary); background: var(--primary-weak); color: var(--primary); }
.legacy .grow { color: var(--text); }
.list .ficon { width: 36px; height: 36px; }
.warnc { color: var(--warn); }
</style>
