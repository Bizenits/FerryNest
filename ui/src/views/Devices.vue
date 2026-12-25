<script setup lang="ts">
import { computed, ref } from 'vue'
import { api, type Device, type Space } from '../api'
import { store, act } from '../store'
import { ago, connLabel, rate, ms, kindLabel, time, modeLabel } from '../util'
import Icon from '../components/Icon.vue'
import AddDevice from '../components/AddDevice.vue'
import JoinDialog from '../components/JoinDialog.vue'
import AgentLinkDialog from '../components/AgentLinkDialog.vue'
import NewDeviceDialog from '../components/NewDeviceDialog.vue'
import { t } from '../i18n'

const s = computed(() => store.state!)
const adding = ref(false)
const agentLink = ref(false)
const confirming = ref('')
const editing = ref('')
const newName = ref('')

function rename(d: Device) { editing.value = d.id; newName.value = d.name }
async function saveName(d: Device) {
  if (newName.value.trim() && newName.value !== d.name) await act(() => api('PATCH', '/devices/' + d.id, { name: newName.value.trim() }), t('已重命名'))
  editing.value = ''
}
async function remove(d: Device) {
  const msg = d.isMe
    ? t('断开这台电脑？\n它会从你的账号中移除并停止同步，本地文件会保留。')
    : t('移除「{name}」？\n它会立即与其它电脑断开，不再收到任何更新（它本地已有的文件不会被删除）。\n如果电脑丢失，请立即移除。', { name: d.name })
  if (!confirm(msg)) return
  await act(() => api('DELETE', '/devices/' + d.id), t('已移除'))
}
const icon = (c: string) => ({ lan: 'lan', wan: 'globe', relay: 'relay' }[c] || 'link')
const openPaths = ref('')
const joinSpace = ref<Space | null>(null)
const spaces = computed(() => s.value.spaces)
function cell(d: Device, sp: Space): 'joined' | 'invited' | '' {
  if (d.isMe) return sp.localPath || sp.joining ? 'joined' : ''
  return d.spaceIds.includes(sp.id) ? 'joined' : d.invited.includes(sp.id) ? 'invited' : ''
}
async function toggle(d: Device, sp: Space) {
  const c = cell(d, sp)
  if (d.isMe) {
    if (!c) { joinSpace.value = sp; return }
    if (!confirm(t('在这台电脑上停止同步「{name}」？\n本地文件会保留，其它电脑不受影响。', { name: sp.name }))) return
    await act(() => api('POST', `/spaces/${sp.id}/leave`), t('已停止在本机同步'))
    return
  }
  if (c) await act(() => api('DELETE', `/spaces/${sp.id}/members/${d.id}`), t('已停止同步到「{name}」', { name: d.name }))
  else await act(() => api('PUT', `/spaces/${sp.id}/members/${d.id}`), t('已邀请，对方会自动开始同步'))
}
async function setTrust() {
  const off = !s.value.settings.trustNew
  if (off && !confirm(t('关闭后，任何加入账号的电脑都会立刻和你的所有电脑同步。确定关闭吗？'))) return
  await act(() => api('PATCH', '/settings', { trustNew: off }), t('已保存'))
}
const pathErr = (e?: string) => t(({ timeout: '超时', refused: '拒绝连接', 'wrong-peer': '不是这台电脑', unreachable: '不可达' } as Record<string, string>)[e || ''] || '不可达')
</script>

<template>
  <div class="between head">
    <div><h1>{{ t('我的设备') }}</h1><p class="muted sub">{{ t('新电脑加入后，在任意一台已连接的电脑上确认一次，就会自动同步') }}</p></div>
    <div class="row"><button v-if="!s.me.agent" class="btn" @click="agentLink = true"><Icon name="key" /> {{ t('智能体设备链接') }}</button>
    <button class="btn primary" @click="adding = true"><Icon name="plus" /> {{ t('添加电脑') }}</button></div>
  </div>

  <div class="grid">
    <div v-for="d in s.devices" :key="d.id" class="dev card">
      <div class="row">
        <div class="dicon" :class="{ on: d.online }"><Icon name="laptop" :size="22" /></div>
        <div class="grow">
          <div v-if="editing === d.id" class="row"><input class="input" v-model="newName" @keyup.enter="saveName(d)" autofocus /><button class="btn sm primary" @click="saveName(d)">{{ t('保存') }}</button></div>
          <div v-else class="row"><b class="ellipsis">{{ d.name }}</b><span v-if="d.isMe" class="badge blue">{{ t('本机') }}</span><span v-if="d.agent" class="badge warn" :title="d.agent.label || ''">{{ t('智能体设备') }}</span><span v-if="d.unconfirmed" class="badge warn">{{ t('等待确认') }}</span></div>
          <div class="small muted">{{ d.platform || t('未知系统') }}<template v-if="d.version"> · v{{ d.version }}</template></div>
        </div>
      </div>
      <div class="info small">
        <div v-if="d.isMe" class="row"><span class="dot on" /> {{ t('在线') }}</div>
        <div v-else-if="d.unconfirmed" class="row"><span class="dot" /> {{ t('确认之前不会和它同步') }}</div>
        <div v-else-if="d.connected" class="row"><span class="dot on" /> {{ t('已连接') }} · <Icon :name="icon(d.connection)" :size="14" /> {{ connLabel(d.connection) }}<template v-if="d.pathLabel"> · {{ d.pathLabel }}</template><template v-if="d.latencyMs"> · {{ ms(d.latencyMs) }}</template></div>
        <div v-else-if="d.online" class="row"><span class="dot on" /> {{ t('在线，正在建立连接…') }}</div>
        <div v-else class="row muted"><span class="dot" /> {{ t('离线 · 最后在线 {when}', { when: ago(d.lastSeen) }) }}</div>
        <div v-if="d.connected && !d.isMe" class="row muted"><Icon name="up" :size="12" /> {{ rate(d.upRate) }} <Icon name="down" :size="12" /> {{ rate(d.downRate) }}</div>
        <div class="muted">{{ t('同步 {n} 个空间', { n: d.spaces }) }}</div>
        <div v-if="d.isMe || d.unconfirmed" class="muted">{{ t('识别码') }} <span class="mono">{{ d.fingerprint }}</span></div>
        <div v-if="d.agent" class="muted">{{ modeLabel(d.agent.mode) }} · {{ t('{time} 自动移除', { time: time(d.agent.expiresAt) }) }}</div>
        <a v-if="!d.isMe && d.paths.length" class="small" @click="openPaths = openPaths === d.id ? '' : d.id">{{ openPaths === d.id ? t('收起链路') : t('{n} 条可用链路', { n: d.paths.filter(p => p.ok).length }) }}</a>
        <div v-if="openPaths === d.id" class="paths">
          <div v-for="p in d.paths" :key="p.addr" class="prow" :class="{ bad: !p.ok }">
            <span class="chip" :class="{ on: p.best }">{{ kindLabel(p.kind) }}</span>
            <span class="grow ellipsis">{{ p.label || kindLabel(p.kind) }} <span class="mono faint">{{ p.addr }}</span></span>
            <span>{{ p.ok ? ms(p.rttMs) : pathErr(p.error) }}</span>
            <span v-if="p.best" class="badge ok">{{ t('最优') }}</span>
          </div>
          <div class="small faint">{{ t('每 3 分钟和网络变化时重新测量，自动使用最优链路。') }}</div>
        </div>
      </div>
      <div class="actions">
        <button v-if="d.unconfirmed" class="btn sm primary" @click="confirming = d.id">{{ t('确认…') }}</button>
        <button class="btn sm ghost" @click="rename(d)">{{ t('重命名') }}</button>
        <button class="btn sm ghost danger" @click="remove(d)">{{ d.isMe ? t('断开此电脑') : t('移除') }}</button>
      </div>
    </div>
    <div class="dev add card" @click="adding = true">
      <Icon name="plus" :size="26" /><div>{{ t('添加电脑') }}</div><div class="small faint">{{ t('生成一个连接链接，在新电脑上打开即可') }}</div>
    </div>
  </div>

  <div class="card tip">
    <div class="row"><Icon name="link" /><b>{{ t('新电脑自动同步所有空间') }}</b>
      <span class="grow" />
      <button class="switch" :class="{ on: s.me.autoJoin }" @click="act(() => api('PATCH', '/devices/me', { autoJoin: !s.me.autoJoin }))" />
    </div>
    <p class="small muted">{{ t('开启后，其它电脑上新建的空间也会自动出现在这台电脑上（保存到 {path}）。关闭后需要手动选择要同步的空间。', { path: s.settings.syncRoot }) }}</p>
  </div>

  <div class="card tip">
    <div class="row"><Icon name="vpn" /><b>{{ t('新电脑需要我确认') }}</b>
      <span class="grow" />
      <button class="switch" :class="{ on: !s.settings.trustNew }" @click="setTrust" />
    </div>
    <p class="small muted">{{ t('有电脑加入账号时，先问你是不是你的电脑，确认前不会同步任何文件。即使服务器或密码落到别人手里，别人的电脑也不会自动拿到文件。') }}</p>
  </div>

  <template v-if="spaces.length && s.devices.length > 1">
    <h2 class="sec">{{ t('哪些电脑同步哪些空间') }}</h2>
    <p class="small muted">{{ t('点格子切换。不需要的空间可以不同步到某台电脑，对方已有的文件会保留。') }}</p>
    <div class="card matrix">
      <table>
        <thead><tr><th></th><th v-for="d in s.devices" :key="d.id"><div class="ellipsis dn">{{ d.name }}</div><span v-if="d.isMe" class="small faint">{{ t('本机') }}</span></th></tr></thead>
        <tbody>
          <tr v-for="sp in spaces" :key="sp.id">
            <td class="sn ellipsis"><Icon name="folder" :size="14" /> {{ sp.name }}</td>
            <td v-for="d in s.devices" :key="d.id" class="c" @click="toggle(d, sp)" :title="cell(d, sp) === 'invited' ? t('已邀请，等待它加入') : ''">
              <span class="box" :class="cell(d, sp)"><Icon v-if="cell(d, sp)" :name="cell(d, sp) === 'joined' ? 'check' : 'sync'" :size="13" /></span>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </template>

  <AddDevice v-if="adding" @close="adding = false" />
  <AgentLinkDialog v-if="agentLink" @close="agentLink = false" />
  <NewDeviceDialog v-if="confirming" :devices="s.newDevices" :pick="confirming" @close="confirming = ''" />
  <JoinDialog v-if="joinSpace" :space="joinSpace" @close="joinSpace = null" />
</template>

<style scoped>
.head { margin-bottom: 22px; }
.sub { margin: 4px 0 0; }
.grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(280px, 1fr)); gap: 16px; }
.dev { padding: 16px; display: grid; grid-template-columns: minmax(0, 1fr); gap: 12px; }
.dicon { width: 44px; height: 44px; border-radius: 12px; display: grid; place-items: center; background: var(--hover); color: var(--muted); flex: none; }
.dicon.on { background: var(--primary-weak); color: var(--primary); }
.info { display: grid; gap: 4px; }
.actions { display: flex; gap: 4px; border-top: 1px solid var(--line); padding-top: 8px; }
.add { place-content: center; justify-items: center; text-align: center; border: 2px dashed var(--line); box-shadow: none; color: var(--muted); cursor: pointer; min-height: 170px; gap: 4px; }
.add:hover { border-color: var(--primary); color: var(--primary); }
.tip { margin-top: 20px; padding: 16px 18px; box-shadow: none; }
.tip p { margin: 6px 0 0 28px; }
.paths { display: grid; gap: 6px; padding: 8px; background: var(--hover); border-radius: 10px; }
.prow { display: flex; align-items: center; gap: 8px; font-size: 12px; }
.prow.bad { opacity: .55; }
.prow .chip { font-size: 11px; padding: 0 6px; }
.sec { margin: 28px 0 4px; }
.matrix { overflow-x: auto; padding: 6px 10px; box-shadow: none; margin-top: 10px; }
table { border-collapse: collapse; width: 100%; }
th { font-weight: 500; font-size: 12px; padding: 8px; max-width: 120px; text-align: center; }
.dn { max-width: 120px; }
td { padding: 6px 8px; border-top: 1px solid var(--line); }
.sn { max-width: 240px; }
.c { text-align: center; cursor: pointer; }
.c:hover { background: var(--hover); }
.box { display: inline-grid; place-items: center; width: 22px; height: 22px; border-radius: 6px; border: 1.5px solid var(--line); }
.box.joined { background: var(--ok); border-color: var(--ok); color: #fff; }
.box.invited { border-color: var(--primary); color: var(--primary); }
</style>
