<script setup lang="ts">
import { computed, ref } from 'vue'
import { api, type Device } from '../api'
import { store, act } from '../store'
import { ago, connLabel } from '../util'
import Icon from '../components/Icon.vue'
import AddDevice from '../components/AddDevice.vue'
import { t } from '../i18n'

const s = computed(() => store.state!)
const adding = ref(false)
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
</script>

<template>
  <div class="between head">
    <div><h1>{{ t('我的设备') }}</h1><p class="muted sub">{{ t('登录同一账号的电脑会自动互相信任、自动同步') }}</p></div>
    <button class="btn primary" @click="adding = true"><Icon name="plus" /> {{ t('添加电脑') }}</button>
  </div>

  <div class="grid">
    <div v-for="d in s.devices" :key="d.id" class="dev card">
      <div class="row">
        <div class="dicon" :class="{ on: d.online }"><Icon name="laptop" :size="22" /></div>
        <div class="grow">
          <div v-if="editing === d.id" class="row"><input class="input" v-model="newName" @keyup.enter="saveName(d)" autofocus /><button class="btn sm primary" @click="saveName(d)">{{ t('保存') }}</button></div>
          <div v-else class="row"><b class="ellipsis">{{ d.name }}</b><span v-if="d.isMe" class="badge blue">{{ t('本机') }}</span></div>
          <div class="small muted">{{ d.platform || t('未知系统') }}<template v-if="d.version"> · v{{ d.version }}</template></div>
        </div>
      </div>
      <div class="info small">
        <div v-if="d.isMe" class="row"><span class="dot on" /> {{ t('在线') }}</div>
        <div v-else-if="d.connected" class="row"><span class="dot on" /> {{ t('已连接') }} · <Icon :name="icon(d.connection)" :size="14" /> {{ connLabel(d.connection) }}</div>
        <div v-else-if="d.online" class="row"><span class="dot on" /> {{ t('在线，正在建立连接…') }}</div>
        <div v-else class="row muted"><span class="dot" /> {{ t('离线 · 最后在线 {when}', { when: ago(d.lastSeen) }) }}</div>
        <div class="muted">{{ t('同步 {n} 个空间', { n: d.spaces }) }}</div>
      </div>
      <div class="actions">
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

  <AddDevice v-if="adding" @close="adding = false" />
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
</style>
