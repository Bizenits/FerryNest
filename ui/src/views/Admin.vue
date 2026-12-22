<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { api } from '../api'
import { store, act, copyText } from '../store'
import { bytes, ago } from '../util'
import Icon from '../components/Icon.vue'
import { t } from '../i18n'
import HubTrouble from '../components/HubTrouble.vue'

const s = computed(() => store.state!)
const ov = ref<any>(null)
const err = ref('')
const hubName = ref('')
const note = ref('')
const newInvite = ref('')

async function load() {
  try {
    ov.value = await api('GET', '/admin/overview')
    hubName.value = ov.value.settings.hubName
    err.value = ''
  } catch (e: any) { err.value = e.message }
}
onMounted(load)
// load again once the server is back (e.g. after starting it here)
watch(() => s.value.hubOnline, on => { if (on && !ov.value) load() })

async function setting(body: any, msg = t('已保存')) { await act(() => api('PATCH', '/admin/settings', body), msg); load() }
async function invite() {
  const r = await act(() => api<{ url: string }>('POST', '/admin/invites', { note: note.value }))
  if (r) { newInvite.value = r.url; note.value = ''; load() }
}
async function delUser(u: any) {
  if (!confirm(t('删除用户「{name}」？\n他的所有电脑会立即停止同步（本地文件保留），他的空间会被删除。', { name: u.username }))) return
  await act(() => api('DELETE', '/admin/users/' + u.id), t('已删除'))
  load()
}
async function stopHost() {
  if (!confirm(t('停止作为局域网主机？\n这台电脑会断开连接；其它电脑之间仍会继续同步已有的空间，但不能再添加电脑或新建空间，直到它们连接到新的主机或服务器。'))) return
  await act(() => api('DELETE', '/lan/host'), t('已停止'))
}
const regs = computed(() => [
  { v: 'invite', l: t('仅限邀请') }, { v: 'open', l: t('任何人可注册') }, { v: 'closed', l: t('关闭注册') },
])
</script>

<template>
  <h1>{{ t('服务器管理') }}</h1>
  <p class="muted sub">{{ s.lan.host ? t('这台电脑是局域网主机，在这里直接管理，不需要打开浏览器') : t('你是这台服务器的管理员') }}</p>
  <HubTrouble v-if="!s.lan.host" />
  <div v-if="err && s.hubOnline" class="msg">{{ err }}</div>

  <div v-if="s.lan.host" class="card pad lan">
    <div class="row"><Icon name="server" :size="22" /><b class="grow">{{ t('局域网主机运行中') }}</b><span class="badge ok">{{ t('在线') }}</span></div>
    <div class="small muted">{{ t('其它电脑打开 FerryNest 会自动在“局域网中的主机”里看到它；也可以手动输入下面任一地址。IP 变了也没关系，已配对的电脑会按主机标识自动重新找到它。') }}</div>
    <div class="addrs"><span v-for="a in s.lan.addresses || []" :key="a" class="chip mono" @click="copyText(a)">{{ a }}</span></div>
    <div class="small muted mono">{{ t('主机标识 {id}', { id: (s.lan.hubId || '').slice(0, 23) }) }}</div>
  </div>

  <template v-if="ov">
    <div class="stats card">
      <div><span class="muted small">{{ t('用户') }}</span><b>{{ ov.users.length }}</b></div>
      <div><span class="muted small">{{ t('在线电脑') }}</span><b>{{ ov.stats.onlineDevices }} / {{ ov.stats.devices }}</b></div>
      <div><span class="muted small">{{ t('同步空间') }}</span><b>{{ ov.stats.spaces }}</b></div>
      <div><span class="muted small">{{ t('中继连接') }}</span><b>{{ ov.stats.relaySessions }}</b></div>
      <div><span class="muted small">{{ t('中继流量') }}</span><b>{{ bytes(ov.stats.relayBytes) }}</b></div>
    </div>

    <div class="card pad">
      <h2>{{ t('设置') }}</h2>
      <div class="field"><label>{{ t('服务器名称') }}</label>
        <div class="row"><input class="input" v-model="hubName" /><button class="btn" :disabled="hubName === ov.settings.hubName" @click="setting({ hubName })">{{ t('保存') }}</button></div>
      </div>
      <div class="field"><label>{{ t('新用户注册') }}</label>
        <div class="seg"><button v-for="r in regs" :key="r.v" :class="{ on: ov.settings.registration === r.v }" @click="setting({ registration: r.v })">{{ r.l }}</button></div>
      </div>
      <div class="between">
        <div><b>{{ t('同时使用 Syncthing 公共网络') }}</b><div class="small muted">{{ t('自己的服务器不可达时，借助公共发现和中继服务器连接（数据仍然端到端加密）') }}</div></div>
        <button class="switch" :class="{ on: ov.settings.allowPublic }" @click="setting({ allowPublic: !ov.settings.allowPublic })" />
      </div>
    </div>

    <div class="card pad">
      <h2>{{ t('用户') }}</h2>
      <div class="list">
        <div v-for="u in ov.users" :key="u.id" class="item">
          <Icon name="user" />
          <div class="grow"><b>{{ u.username }}</b> <span v-if="u.isAdmin" class="badge blue">{{ t('管理员') }}</span>
            <div class="small muted">{{ t('{d} 台电脑 · {s} 个空间 · {when}加入', { d: u.devices, s: u.spaces, when: ago(u.createdAt) }) }}</div></div>
          <button v-if="u.username !== s.account.username" class="btn sm ghost danger" @click="delUser(u)">{{ t('删除') }}</button>
        </div>
      </div>
      <h2 class="mt">{{ t('邀请家人或同事') }}</h2>
      <p class="small muted">{{ t('他们会有自己独立的账号和空间，互相看不到。') }}</p>
      <div class="row"><input class="input" v-model="note" :placeholder="t('备注（可选），例如：小王')" /><button class="btn primary" @click="invite">{{ t('生成邀请链接') }}</button></div>
      <div v-if="newInvite" class="link"><span class="mono selectable grow small">{{ newInvite }}</span><button class="btn sm" @click="copyText(newInvite)"><Icon name="copy" :size="14" /> {{ t('复制') }}</button></div>
      <div v-for="i in ov.invites || []" :key="i.code" class="small muted inv">{{ i.note || t('未备注') }} · <span class="mono">{{ i.url }}</span></div>
    </div>

    <div v-if="s.lan.host" class="card pad danger">
      <div class="between"><div><b>{{ t('停止作为局域网主机') }}</b><div class="small muted">{{ t('这台电脑会断开连接，已有空间在其它电脑之间继续同步') }}</div></div><button class="btn danger" @click="stopHost">{{ t('停止') }}</button></div>
    </div>
  </template>
</template>

<style scoped>
.sub { margin: 4px 0 18px; }
.msg { color: var(--danger); margin-bottom: 12px; }
.pad { padding: 18px 20px; box-shadow: none; margin-bottom: 16px; display: grid; gap: 10px; }
.pad h2 { margin: 0; }
.mt { margin-top: 10px !important; }
.lan { border-color: var(--ok); }
.addrs { display: flex; flex-wrap: wrap; gap: 8px; }
.stats { display: grid; grid-template-columns: repeat(5, 1fr); padding: 14px 18px; gap: 12px; box-shadow: none; margin-bottom: 16px; }
.stats > div { display: grid; gap: 2px; }
.seg { display: inline-flex; border: 1px solid var(--line); border-radius: 10px; overflow: hidden; }
.seg button { border: 0; background: var(--card); padding: 7px 14px; cursor: pointer; color: var(--text); }
.seg button.on { background: var(--primary); color: #fff; }
.link { display: flex; align-items: center; gap: 10px; background: var(--primary-weak); border-radius: 10px; padding: 10px 12px; word-break: break-all; }
.inv { word-break: break-all; }
@media (max-width: 900px) { .stats { grid-template-columns: repeat(2, 1fr); } }
</style>
