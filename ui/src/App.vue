<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { store, startPolling, go, readHash, loadTemplates, act } from './store'
import { api } from './api'
import { t, lang } from './i18n'
import { rate, duration } from './util'
import Icon from './components/Icon.vue'
import Onboarding from './views/Onboarding.vue'
import Spaces from './views/Spaces.vue'
import SpaceDetail from './views/SpaceDetail.vue'
import Devices from './views/Devices.vue'
import Activity from './views/Activity.vue'
import Settings from './views/Settings.vue'
import Overview from './views/Overview.vue'
import Admin from './views/Admin.vue'
import CreateSpace from './components/CreateSpace.vue'
import ApprovalDialog from './components/ApprovalDialog.vue'
import SetupDialog from './components/SetupDialog.vue'
import BrakeDialog from './components/BrakeDialog.vue'
import NewDeviceDialog from './components/NewDeviceDialog.vue'

const s = computed(() => store.state)
// agent requests time out, so they come first; held deletions wait (BrakeDialog)
const ask = computed(() => s.value?.approvals?.find(a => a.kind !== 'brake'))
const brakes = computed(() => (s.value?.approvals || []).filter(a => a.kind === 'brake'))
const createPath = ref<string | null>(null)
const dragging = ref(false)

onMounted(() => {
  readHash()
  window.addEventListener('hashchange', readHash)
  startPolling()
})

// In the desktop app, load the Wails runtime so native file drop works.
let wailsLoaded = false
watch(() => s.value?.app.mode, mode => {
  if (mode === 'gui' && !wailsLoaded) {
    wailsLoaded = true
    const u = '/wails/runtime.js'
    import(/* @vite-ignore */ u).catch(() => {})
  }
})

// folders dropped on the native window arrive through the agent
watch(() => store.dropPaths, p => {
  if (p.length && s.value?.connected) {
    createPath.value = p[0]
    store.dropPaths = []
  }
})

// ignore template names come from the client in the current language
watch(lang, () => loadTemplates())

function openCreate(path = '') { createPath.value = path }
defineExpose({ openCreate })

const nav = computed(() => [
  { name: 'overview', label: '概览', icon: 'pulse' },
  { name: 'spaces', label: '同步空间', icon: 'folder' },
  { name: 'devices', label: '我的设备', icon: 'devices' },
  { name: 'activity', label: '文件动态', icon: 'activity' },
  ...(s.value?.account.isAdmin ? [{ name: 'admin', label: '服务器管理', icon: 'server' }] : []),
  { name: 'settings', label: '设置', icon: 'settings' },
])
const overallIcon = computed(() => ({
  synced: 'check', syncing: 'sync', paused: 'pause', error: 'alert', offline: 'cloudoff', starting: 'sync', pending: 'history',
}[s.value?.overall.state || ''] || 'sync'))

function onDragOver(e: DragEvent) {
  if (!s.value?.connected) return
  e.preventDefault()
  dragging.value = true
}
</script>

<template>
  <div v-if="!s" class="boot">
    <div class="logo big">⇅</div>
    <p class="muted">{{ store.loadError ? t('无法连接本地服务：{err}', { err: store.loadError }) : t('正在启动…') }}</p>
  </div>

  <Onboarding v-else-if="!s.connected" />

  <div v-else class="shell" :class="{ mac: s.app.mode === 'gui' && s.app.os === 'darwin' }" data-file-drop-target @dragover="onDragOver" @dragleave.self="dragging = false" @drop="dragging = false">
    <aside class="side">
      <div class="brand">
        <div class="logo">⇅</div>
        <div class="grow">
          <div class="name ellipsis">{{ s.account.hubName || 'FerryNest' }}</div>
          <div class="small muted ellipsis">{{ s.account.username }} · {{ s.me.name }}</div>
        </div>
      </div>
      <nav>
        <a v-for="n in nav" :key="n.name" :class="{ on: store.route.name === n.name || (n.name === 'spaces' && store.route.name === 'space') }" @click="go(n.name)">
          <Icon :name="n.icon" /> {{ t(n.label) }}
          <span v-if="n.name === 'overview' && s.overall.issues" class="count">{{ s.overall.issues }}</span>
        </a>
      </nav>
      <div class="grow" />
      <div class="status" :class="s.overall.state" @click="go('overview')" :title="t('查看概览')">
        <div class="row">
          <Icon :name="overallIcon" :class="{ spin: s.overall.state === 'syncing' || s.overall.state === 'starting' }" />
          <b class="grow ellipsis">{{ s.overall.text }}</b>
        </div>
        <div class="rates small muted">
          <span><Icon name="up" :size="12" /> {{ rate(s.overall.upRate) }}</span>
          <span><Icon name="down" :size="12" /> {{ rate(s.overall.downRate) }}</span>
          <span v-if="s.overall.eta > 0">{{ duration(s.overall.eta) }}</span>
        </div>
        <div v-if="!s.hubOnline && s.hubError" class="small warnline">{{ t('服务器暂时无法连接，已配对的设备仍会继续同步') }}
          <a @click.stop="go(s.account.isAdmin ? 'admin' : 'settings')">{{ t('查看原因') }}</a></div>
      </div>
    </aside>

    <main class="main">
      <div v-if="s.engine.error && !s.engine.running" class="banner err"><Icon name="alert" /> <span class="grow">{{ t('同步引擎异常：{err}（正在自动重试）', { err: s.engine.error }) }}</span>
        <button v-if="s.app.mac?.applicable" class="btn sm" @click="act(() => api('POST', '/mac/repair'), t('修复完成，同步引擎已重新启动'))">{{ t('一键修复') }}</button></div>
      <div v-else-if="s.app.mac?.applicable && !s.app.mac.signatureOk" class="banner warn"><Icon name="alert" /> <span class="grow">{{ t('macOS 可能会阻止 FerryNest 的组件运行（应用是下载或拷贝来的）。') }}</span>
        <button class="btn sm" @click="act(() => api('POST', '/mac/repair'), t('修复完成，同步引擎已重新启动'))">{{ t('一键修复') }}</button></div>
      <div v-else-if="s.configError" class="banner warn"><Icon name="alert" /> {{ s.configError }}</div>
      <div v-if="s.me.unconfirmed" class="banner warn"><Icon name="laptop" /> <span class="grow">{{ t('在你另一台已连接的电脑上打开 FerryNest，点“是我的电脑”，就会开始同步。这台电脑的识别码：') }}<b class="mono">{{ s.me.fingerprint }}</b></span></div>
      <Spaces v-if="store.route.name === 'spaces'" @create="openCreate" />
      <SpaceDetail v-else-if="store.route.name === 'space'" :id="store.route.id" />
      <Devices v-else-if="store.route.name === 'devices'" />
      <Activity v-else-if="store.route.name === 'activity'" />
      <Settings v-else-if="store.route.name === 'settings'" />
      <Overview v-else-if="store.route.name === 'overview'" />
      <Admin v-else-if="store.route.name === 'admin' && s.account.isAdmin" />
      <Spaces v-else @create="openCreate" />
    </main>

    <div v-if="dragging" class="dropzone" @dragleave="dragging = false" @drop.prevent="dragging = false">
      <div class="dropcard"><Icon name="drop" :size="40" /><h1>{{ t('松开即可开始同步') }}</h1><p class="muted">{{ t('把文件夹拖到这里，就会自动同步到你的其它电脑') }}</p></div>
    </div>
  </div>

  <CreateSpace v-if="createPath !== null && s?.connected" :initial-path="createPath" @close="createPath = null" />
  <ApprovalDialog v-if="ask" :approval="ask" />
  <BrakeDialog v-else-if="brakes.length" :approvals="brakes" />
  <NewDeviceDialog v-else-if="s?.connected && s.newDevices?.length && !store.confirming" :devices="s.newDevices" />
  <SetupDialog v-else-if="s?.connected && s.setupPending" />

  <transition name="fade">
    <div v-if="store.toast" class="toast" :class="store.toastKind">{{ store.toast }}</div>
  </transition>
</template>

<style scoped>
.boot { height: 100%; display: grid; place-content: center; justify-items: center; gap: 8px; }
.shell { display: flex; height: 100%; }
.side { width: 232px; flex: none; background: var(--side); border-right: 1px solid var(--line); display: flex; flex-direction: column; padding: 18px 12px 12px; --wails-draggable: drag; }
.shell.mac .side { padding-top: 46px; }
.brand { display: flex; align-items: center; gap: 10px; padding: 4px 8px 18px; }
.brand .name { font-weight: 650; }
.logo { width: 34px; height: 34px; border-radius: 10px; background: linear-gradient(135deg, #2f6bff, #22c1c3); color: #fff; display: grid; place-items: center; font-weight: 700; font-size: 18px; flex: none; }
.logo.big { width: 56px; height: 56px; font-size: 28px; border-radius: 16px; }
nav { display: grid; gap: 2px; --wails-draggable: no-drag; }
nav a { display: flex; align-items: center; gap: 10px; padding: 9px 12px; border-radius: 9px; color: var(--text); font-weight: 500; }
nav a:hover { background: var(--hover); }
nav a.on { background: var(--card); box-shadow: var(--shadow); color: var(--primary); }
.status { padding: 12px; border-radius: 12px; background: var(--card); border: 1px solid var(--line); --wails-draggable: no-drag; cursor: pointer; }
.status:hover { border-color: var(--primary); }
nav .count { margin-left: auto; background: var(--warn); color: #fff; border-radius: 9px; font-size: 11px; padding: 0 7px; line-height: 18px; }
.status.synced svg { color: var(--ok); }
.status.syncing svg, .status.starting svg { color: var(--primary); }
.status.error svg, .status.offline svg { color: var(--danger); }
.status.pending svg { color: var(--warn); }
.status .rates { display: flex; gap: 12px; margin-top: 6px; }
.status .rates span { display: inline-flex; align-items: center; gap: 3px; }
.warnline { color: var(--warn); margin-top: 6px; }
.main { flex: 1; overflow: auto; padding: 28px 32px 40px; }
.banner { display: flex; align-items: center; gap: 8px; padding: 10px 14px; border-radius: 10px; margin-bottom: 16px; }
.banner.err { background: var(--danger-weak); color: var(--danger); }
.banner.warn { background: var(--warn-weak); color: var(--warn); }
.dropzone { position: fixed; inset: 0; background: rgba(47, 107, 255, .12); backdrop-filter: blur(2px); display: grid; place-items: center; z-index: 50; }
.dropcard { background: var(--card); border: 2px dashed var(--primary); border-radius: 20px; padding: 40px 56px; text-align: center; color: var(--primary); box-shadow: var(--shadow); pointer-events: none; }
.dropcard h1 { color: var(--text); margin: 12px 0 4px; }
.toast { position: fixed; left: 50%; bottom: 28px; transform: translateX(-50%); padding: 10px 18px; border-radius: 10px; background: #111827; color: #fff; z-index: 100; box-shadow: var(--shadow); max-width: 80vw; }
.toast.error { background: var(--danger); }
.fade-enter-active, .fade-leave-active { transition: opacity .2s; }
.fade-enter-from, .fade-leave-to { opacity: 0; }
</style>
