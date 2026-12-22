<script setup lang="ts">
// Why the server can't be reached, in plain words, with the one thing to do
// about it (for most people: let FerryNest run the server on this computer).
import { computed, onMounted, ref, watch } from 'vue'
import { api } from '../api'
import { store, act, refresh } from '../store'
import { ago } from '../util'
import Icon from './Icon.vue'
import { t } from '../i18n'

interface Diagnosis {
  kind: 'ok' | 'no-network' | 'refused' | 'timeout' | 'dns' | 'error'
  host: string; port: number; local: boolean; detail: string; canHost: boolean; lanHost: boolean
  hosted: { dataDir?: string; running: boolean; port?: number; error?: string }
}
interface Candidate { path: string; hubId: string; name: string; users: number; modified: string; ours: boolean }

const s = computed(() => store.state!)
const d = ref<Diagnosis | null>(null)
const found = ref<Candidate[] | null>(null)
const checking = ref(false)
const busy = ref(false)
const err = ref('')
const manual = ref('')
const showDetail = ref(false)

async function check() {
  checking.value = true
  try { d.value = await api<Diagnosis>('GET', '/hub/diagnose') } catch { /* keep last */ } finally { checking.value = false }
  if (d.value?.canHost && d.value.kind === 'refused' && found.value === null) {
    try { found.value = await api<Candidate[]>('GET', '/hub/server-data') } catch { found.value = [] }
  }
}
onMounted(check)
watch(() => s.value.hubOnline, on => { if (!on) check() })

const addr = computed(() => d.value ? `${d.value.host}:${d.value.port}` : '')
const best = computed(() => found.value?.find(c => c.ours))

async function host(dir: string) {
  err.value = ''
  busy.value = true
  try {
    await api('POST', '/hub/host', { dir })
    await refresh()
    setTimeout(check, 1500)
  } catch (e: any) { err.value = e.message } finally { busy.value = false }
}
async function pick() {
  try {
    const r = await api<{ path: string }>('POST', '/hub/pick-server-data')
    if (r.path) host(r.path)
  } catch { /* no native dialog (headless): the path field below works */ }
}
async function stopHosting() {
  await act(() => api('DELETE', '/hub/host'))
  check()
}
</script>

<template>
  <div v-if="d && d.kind !== 'ok'" class="trouble card pad">
    <div class="row"><Icon name="cloudoff" :size="20" />
      <b class="grow" v-if="d.kind === 'refused' && d.local">{{ t('服务器没有在这台电脑上运行') }}</b>
      <b class="grow" v-else-if="d.kind === 'refused'">{{ t('服务器所在的电脑开着，但服务器没有运行') }}</b>
      <b class="grow" v-else-if="d.kind === 'timeout'">{{ t('找不到服务器所在的电脑') }}</b>
      <b class="grow" v-else-if="d.kind === 'dns'">{{ t('找不到服务器地址 {host}', { host: d.host }) }}</b>
      <b class="grow" v-else-if="d.kind === 'no-network'">{{ t('这台电脑没有连上网络') }}</b>
      <b class="grow" v-else>{{ t('服务器有响应，但出了错误') }}</b>
      <button class="btn sm ghost" :disabled="checking" @click="check"><Icon name="sync" :size="14" :class="{ spin: checking }" /> {{ t('重新检测') }}</button>
    </div>

    <!-- the server lives on this computer and nothing answers: run it here -->
    <template v-if="d.kind === 'refused' && d.local && d.canHost">
      <p class="small">{{ t('其它电脑连接的服务器（{addr}）就在这台电脑上，但它现在没有运行，通常是启动它的终端窗口关了或电脑重启过。', { addr }) }}</p>
      <p v-if="d.hosted.dataDir && d.hosted.error" class="small warnline">{{ d.hosted.error }}</p>
      <template v-if="d.hosted.dataDir">
        <div class="row"><span class="small muted mono grow ellipsis">{{ d.hosted.dataDir }}</span>
          <button class="btn primary" :disabled="busy" @click="host(d.hosted.dataDir!)">{{ busy ? t('正在启动…') : t('启动服务器') }}</button></div>
      </template>
      <template v-else>
        <p class="small">{{ t('FerryNest 可以替你运行它：使用原来的数据，地址不变，账号和其它电脑都不用重新设置；以后随 FerryNest 自动启动。') }}</p>
        <div v-if="found === null" class="small muted">{{ t('正在这台电脑上寻找原来的服务器数据…') }}</div>
        <div v-else-if="found.length" class="list">
          <div v-for="c in found" :key="c.path" class="item">
            <Icon name="server" />
            <div class="grow"><b>{{ c.name || 'FerryNest' }}</b>
              <span v-if="c.ours" class="badge ok" style="margin-left:6px">{{ t('就是你连接的服务器') }}</span>
              <div class="small muted mono ellipsis">{{ c.path }}</div>
              <div class="small muted">{{ t('{n} 个用户 · {when}更新', { n: c.users, when: ago(c.modified) }) }}</div></div>
            <button class="btn" :class="{ primary: c === best || (!best && found.length === 1) }" :disabled="busy" @click="host(c.path)">{{ t('在这里启动') }}</button>
          </div>
        </div>
        <div v-else class="small muted">{{ t('没有自动找到原来的服务器数据。它在你当初运行启动命令的文件夹里，名为 data，里面有 hub.json。') }}</div>
        <div class="row mt">
          <button class="btn ghost sm" :disabled="busy" @click="pick"><Icon name="folder" :size="14" /> {{ t('手动选择数据文件夹') }}</button>
          <input class="input grow" v-model="manual" :placeholder="t('或粘贴数据文件夹路径')" />
          <button class="btn sm" :disabled="busy || !manual" @click="host(manual)">{{ t('启动') }}</button>
        </div>
      </template>
    </template>

    <p v-else-if="d.kind === 'refused'" class="small">{{ t('{host} 这台电脑能连上，但服务器程序没有运行。请在那台电脑上重新启动服务器；如果服务器是由那台电脑上的 FerryNest 运行的，打开那台电脑上的 FerryNest 即可。', { host: d.host }) }}</p>
    <p v-else-if="d.kind === 'timeout'" class="small">{{ t('{host} 可能关机或睡眠了，也可能换了 IP 地址或不在同一个网络。FerryNest 会自动在局域网里按服务器标识重新寻找它；已配对的电脑之间仍会继续同步。', { host: d.host }) }}</p>
    <p v-else-if="d.kind === 'dns'" class="small">{{ t('请检查网络连接，或确认服务器的域名没有过期、解析没有改动。') }}</p>
    <p v-else-if="d.kind === 'no-network'" class="small">{{ t('连上 Wi-Fi 或有线网络后会自动重新连接。') }}</p>
    <p v-else class="small">{{ t('可能是服务器正在升级或数据出了问题，稍后会自动重试。') }}</p>

    <div v-if="err" class="msg">{{ err }}</div>
    <div v-if="d.detail" class="small faint">
      <a @click="showDetail = !showDetail">{{ showDetail ? t('收起技术信息') : t('技术信息') }}</a>
      <div v-if="showDetail" class="mono selectable">{{ d.detail }}</div>
    </div>
  </div>

  <div v-else-if="d && d.hosted.running" class="card pad hosted">
    <div class="row"><Icon name="server" :size="20" /><b class="grow">{{ t('服务器由这台电脑上的 FerryNest 运行') }}</b><span class="badge ok">{{ t('在线') }}</span></div>
    <div class="small muted">{{ t('随 FerryNest 自动启动；退出 FerryNest 或关机时，其它电脑会暂时连不上服务器，但已配对的电脑之间仍会继续同步。') }}</div>
    <div class="small muted mono ellipsis">{{ d.hosted.dataDir }} · {{ t('端口 {p}', { p: d.hosted.port || 0 }) }}</div>
    <div class="row"><span class="grow" /><button class="btn sm ghost danger" @click="stopHosting">{{ t('不再由 FerryNest 运行') }}</button></div>
  </div>
</template>

<style scoped>
.trouble { border-color: var(--warn); display: flex; flex-direction: column; gap: 10px; }
.hosted { border-color: var(--ok); display: flex; flex-direction: column; gap: 6px; }
.mt { margin-top: 4px; }
.list .item { display: flex; gap: 10px; align-items: center; padding: 8px 0; }
p { margin: 0; }
</style>
