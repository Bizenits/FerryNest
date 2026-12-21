<script setup lang="ts">
import { computed } from 'vue'
import { store, go } from '../store'
import { bytes, rate, duration, kindLabel } from '../util'
import Icon from '../components/Icon.vue'
import { t } from '../i18n'

const s = computed(() => store.state!)
const o = computed(() => s.value.overall)

const W = 600, H = 110
const chart = computed(() => {
  const h = o.value.history || []
  const peak = Math.max(1024, ...h.map(p => Math.max(p.up, p.down)))
  const n = Math.max(h.length - 1, 1)
  const pts = (k: 'up' | 'down') => h.map((p, i) => `${(i / n) * W},${H - 4 - (p[k] / peak) * (H - 12)}`).join(' ')
  const area = (k: 'up' | 'down') => h.length ? `0,${H} ${pts(k)} ${W},${H}` : ''
  return { up: pts('up'), down: pts('down'), downArea: area('down'), peak }
})

const downloads = computed(() => s.value.spaces.filter(x => x.localPath && x.needBytes > 0 && x.state !== 'paused'))
const uploads = computed(() => {
  const out: { key: string; space: string; id: string; device: string; need: number; completion: number }[] = []
  for (const x of s.value.spaces) {
    if (!x.localPath) continue
    for (const m of x.members) {
      if (!m.isMe && m.connected && m.status === 'joined' && m.needBytes > 0 && m.completion >= 0 && m.completion < 100) {
        out.push({ key: x.id + m.deviceRowId, space: x.name, id: x.id, device: m.name, need: m.needBytes, completion: m.completion })
      }
    }
  }
  return out
})
const problems = computed(() => s.value.health.filter(h => h.level === 'error' || h.level === 'warn'))
const icon = (l: string) => ({ ok: 'check', info: 'pulse', warn: 'alert', error: 'alert' }[l] || 'pulse')
function open(route?: string) {
  if (!route) return
  const [name, id] = route.split('/')
  go(name, id || '')
}
const heroIcon = computed(() => ({ synced: 'check', syncing: 'sync', paused: 'pause', error: 'alert', offline: 'cloudoff', starting: 'sync', pending: 'history' }[o.value.state] || 'sync'))
const usable = computed(() => s.value.network.interfaces.filter(i => i.kind === 'lan' || i.kind === 'vpn'))
const ignored = computed(() => s.value.network.interfaces.filter(i => i.kind !== 'lan' && i.kind !== 'vpn'))
</script>

<template>
  <h1>{{ t('概览') }}</h1>
  <p class="muted sub">{{ t('同步状态、传输速度和健康检查') }}</p>

  <div class="hero card" :class="o.state">
    <div class="hicon"><Icon :name="heroIcon" :size="30" :class="{ spin: o.state === 'syncing' || o.state === 'starting' }" /></div>
    <div class="grow">
      <div class="big">{{ o.text }}</div>
      <div class="muted small">
        <template v-if="o.state === 'pending'">{{ t('服务器管理员批准这台电脑后，会自动开始同步你的空间。') }}</template>
        <template v-else-if="o.needBytes > 0 && o.eta > 0">{{ t('预计还需 {d}', { d: duration(o.eta) }) }} · </template>
        <template v-if="o.state === 'pending'" />
        <template v-else-if="problems.length">{{ t('{n} 个问题需要处理', { n: problems.length }) }}</template>
        <template v-else>{{ t('一切正常') }}</template>
      </div>
    </div>
    <div class="speeds">
      <div><span class="dot up" />{{ t('上传') }} <b>{{ rate(o.upRate) }}</b></div>
      <div><span class="dot down" />{{ t('下载') }} <b>{{ rate(o.downRate) }}</b></div>
    </div>
  </div>

  <div class="card chart">
    <div class="between small muted"><span>{{ t('最近 3 分钟的传输速度') }}</span><span>{{ t('峰值 {v}', { v: rate(chart.peak) }) }}</span></div>
    <svg :viewBox="`0 0 ${W} ${H}`" preserveAspectRatio="none" class="svg">
      <polygon v-if="chart.downArea" :points="chart.downArea" class="area" />
      <polyline :points="chart.down" class="line down" />
      <polyline :points="chart.up" class="line up" />
    </svg>
  </div>

  <div class="cols">
    <div>
      <h2>{{ t('正在传输') }}</h2>
      <div class="card list">
        <div v-for="x in downloads" :key="x.id" class="item click" @click="go('space', x.id)">
          <Icon name="down" class="cdown" />
          <div class="grow">
            <div class="between"><b class="ellipsis">{{ x.name }}</b><span class="small muted">{{ Math.floor(x.progress) }}%</span></div>
            <div class="bar"><i :style="{ width: Math.max(2, x.progress) + '%' }" /></div>
            <div class="small muted">{{ t('剩余 {size}', { size: bytes(x.needBytes) }) }}<template v-if="x.rate"> · {{ rate(x.rate) }}</template><template v-if="x.eta > 0"> · {{ duration(x.eta) }}</template><template v-if="x.state === 'waiting'"> · {{ t('等待其它电脑上线') }}</template></div>
          </div>
        </div>
        <div v-for="u in uploads" :key="u.key" class="item click" @click="go('space', u.id)">
          <Icon name="up" class="cup" />
          <div class="grow">
            <div class="between"><b class="ellipsis">{{ t('{space} → {device}', { space: u.space, device: u.device }) }}</b><span class="small muted">{{ Math.floor(u.completion) }}%</span></div>
            <div class="bar"><i :style="{ width: Math.max(2, u.completion) + '%' }" /></div>
            <div class="small muted">{{ t('对方还需接收 {size}', { size: bytes(u.need) }) }}</div>
          </div>
        </div>
        <div v-if="!downloads.length && !uploads.length" class="empty">{{ t('没有正在进行的传输') }}</div>
      </div>
    </div>
    <div>
      <h2>{{ t('健康检查') }}</h2>
      <div class="card list">
        <div v-for="h in s.health" :key="h.id" class="item" :class="['lv-' + h.level, { click: !!h.route }]" @click="open(h.route)">
          <Icon :name="icon(h.level)" class="lvicon" />
          <div class="grow"><div>{{ h.title }}</div><div v-if="h.detail" class="small muted detail">{{ h.detail }}</div></div>
          <Icon v-if="h.route" name="chevron" :size="14" class="faint" />
        </div>
      </div>
    </div>
  </div>

  <h2>{{ t('本机网络') }}</h2>
  <div class="card net">
    <div v-for="i in usable" :key="i.name" class="nrow">
      <span class="chip on">{{ kindLabel(i.kind) }}</span><b>{{ i.label }}</b><span class="muted small mono">{{ i.addrs.join(', ') }}</span>
    </div>
    <div v-for="i in ignored" :key="i.name" class="nrow faint">
      <span class="chip">{{ kindLabel(i.kind) }}</span><span>{{ i.label }}</span><span class="small mono">{{ i.addrs.join(', ') }}</span><span class="small">{{ t('已忽略') }}</span>
    </div>
    <div v-if="!s.network.interfaces.length" class="muted small">{{ t('正在检测网络…') }}</div>
    <div class="small muted foot">
      {{ t('同步端口 {p}', { p: s.network.listenPort }) }}
      <template v-if="s.network.hubLatencyMs"> · {{ t('到服务器延迟 {n} 毫秒', { n: s.network.hubLatencyMs }) }}</template>
      <template v-if="s.lan.host"> · {{ t('本机是局域网主机（{addr}）', { addr: (s.lan.addresses || []).join(', ') }) }}</template>
    </div>
    <p class="small muted">{{ t('FerryNest 会测量到每台电脑的每条链路（局域网、Tailscale 等虚拟组网、公网），自动使用最快的一条；网络变化时立即重新选择。') }}</p>
  </div>
</template>

<style scoped>
.sub { margin: 4px 0 18px; }
h2 { margin: 24px 0 10px; font-size: 15px; }
.hero { display: flex; align-items: center; gap: 16px; padding: 18px 20px; box-shadow: none; }
.hicon { width: 56px; height: 56px; border-radius: 16px; display: grid; place-items: center; background: var(--primary-weak); color: var(--primary); flex: none; }
.hero.synced .hicon { background: var(--ok-weak); color: var(--ok); }
.hero.error .hicon, .hero.offline .hicon { background: var(--danger-weak); color: var(--danger); }
.hero.paused .hicon { background: var(--hover); color: var(--muted); }
.hero.pending .hicon { background: var(--warn-weak); color: var(--warn); }
.big { font-size: 18px; font-weight: 650; }
.speeds { display: grid; gap: 4px; text-align: right; font-size: 13px; }
.dot { display: inline-block; width: 8px; height: 8px; border-radius: 50%; margin-right: 6px; }
.dot.up { background: var(--primary); }
.dot.down { background: var(--ok); }
.chart { padding: 12px 16px; margin-top: 12px; box-shadow: none; }
.svg { width: 100%; height: 110px; display: block; margin-top: 6px; }
.line { fill: none; stroke-width: 2; vector-effect: non-scaling-stroke; }
.line.up { stroke: var(--primary); }
.line.down { stroke: var(--ok); }
.area { fill: var(--ok-weak); opacity: .7; }
.cols { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); gap: 16px; }
.cols h2 { margin-top: 24px; }
.item.click { cursor: pointer; }
.item.click:hover { background: var(--hover); }
.cdown { color: var(--ok); } .cup { color: var(--primary); }
.bar { margin: 6px 0 4px; }
.lvicon { flex: none; }
.lv-ok .lvicon { color: var(--ok); }
.lv-info .lvicon { color: var(--primary); }
.lv-warn .lvicon { color: var(--warn); }
.lv-error .lvicon { color: var(--danger); }
.lv-error > .grow > div:first-child { color: var(--danger); font-weight: 600; }
.detail { word-break: break-all; }
.net { padding: 14px 18px; box-shadow: none; display: grid; gap: 8px; }
.nrow { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
.chip { font-size: 11px; padding: 1px 8px; }
.foot { border-top: 1px solid var(--line); padding-top: 8px; }
.net p { margin: 0; }
@media (max-width: 900px) { .cols { grid-template-columns: 1fr; } }
</style>
