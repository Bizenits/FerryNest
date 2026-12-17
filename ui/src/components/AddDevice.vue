<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { api } from '../api'
import { store, copyText, refresh } from '../store'
import Modal from './Modal.vue'
import Icon from './Icon.vue'
import { t } from '../i18n'

const emit = defineEmits<{ close: [] }>()
const s = computed(() => store.state!)
const code = ref('')
const expires = ref(0)
const hubUrl = ref('')
const joined = ref('')
const err = ref('')
const link = ref('')
const showLink = ref(false)
const now = ref(Date.now())
let poll: number | undefined, tick: number | undefined

async function newCode() {
  err.value = ''; joined.value = ''
  try {
    const r = await api<{ code: string; expiresAt: string; hubUrl: string }>('POST', '/pair-code')
    code.value = r.code; expires.value = new Date(r.expiresAt).getTime(); hubUrl.value = r.hubUrl
  } catch (e: any) { err.value = e.message }
}
async function check() {
  if (!code.value || joined.value) return
  try {
    const r = await api<{ status: string; deviceName?: string }>('GET', '/pair-code/' + code.value)
    if (r.status === 'used') { joined.value = r.deviceName || ''; refresh() }
  } catch {}
}
async function loadLink() {
  showLink.value = true
  if (!link.value) try { link.value = (await api<{ url: string }>('POST', '/link')).url } catch (e: any) { err.value = e.message }
}
onMounted(() => {
  newCode()
  poll = window.setInterval(check, 2000)
  tick = window.setInterval(() => (now.value = Date.now()), 1000)
})
onUnmounted(() => { clearInterval(poll); clearInterval(tick) })
const left = computed(() => Math.max(0, Math.round((expires.value - now.value) / 1000)))
const pretty = computed(() => code.value.replace(/(\d{3})(\d{3})/, '$1 $2'))
async function undo() {
  const d = s.value.devices.find(x => x.name === joined.value && !x.isMe)
  if (d && confirm(t('移除「{name}」？', { name: d.name }))) { await api('DELETE', '/devices/' + d.id); await refresh(); emit('close') }
}
</script>
<template>
  <Modal :title="t('添加电脑')" @close="emit('close')">
    <div v-if="err" class="msg">{{ err }}</div>
    <template v-if="joined">
      <div class="done"><Icon name="check" :size="34" /><h2>{{ t('「{name}」已加入', { name: joined }) }}</h2>
        <p class="muted">{{ t('它会显示要同步哪些空间、保存到哪里，确认后开始同步。') }}</p>
        <p class="small muted">{{ t('不是你的电脑？') }}<a @click="undo">{{ t('立即移除') }}</a></p></div>
    </template>
    <template v-else>
      <ol class="steps">
        <li>{{ t('在新电脑上安装并打开 FerryNest。') }}</li>
        <li v-if="s.lan.host || s.account.hubUrl.startsWith('https://127.')">{{ t('在“局域网中的主机”里选择「{name}」。', { name: s.account.hubName }) }}</li>
        <li v-else>{{ t('在连接页输入服务器地址 {url}。', { url: hubUrl || s.account.hubUrl }) }}</li>
        <li>{{ t('输入下面的配对码：') }}</li>
      </ol>
      <div class="code mono">{{ pretty || '······' }}</div>
      <div class="small muted center">
        <template v-if="left > 0">{{ t('{m}:{s} 后失效 · 只能使用一次', { m: Math.floor(left / 60), s: String(left % 60).padStart(2, '0') }) }}</template>
        <template v-else>{{ t('配对码已失效') }}</template>
        · <a @click="newCode">{{ t('换一个') }}</a>
      </div>
      <p class="small muted safe"><Icon name="vpn" :size="14" /> {{ t('只有输入了这个码的电脑才能加入你的账号；配对码本身不会在网络上传输。') }}</p>
      <div class="alt">
        <a v-if="!showLink" class="small" @click="loadLink">{{ t('不在同一个网络？改用连接链接') }}</a>
        <div v-else class="link">
          <span class="mono selectable grow small">{{ link || t('正在生成…') }}</span>
          <button class="btn sm" :disabled="!link" @click="copyText(link)"><Icon name="copy" :size="14" /> {{ t('复制') }}</button>
        </div>
      </div>
    </template>
    <template #footer><button class="btn" @click="emit('close')">{{ t('完成') }}</button></template>
  </Modal>
</template>
<style scoped>
.steps { padding-left: 20px; margin: 0 0 14px; display: grid; gap: 6px; color: var(--muted); }
.code { font-size: 44px; font-weight: 700; letter-spacing: 10px; text-align: center; padding: 14px; border-radius: 14px; background: var(--primary-weak); color: var(--primary); user-select: all; }
.center { text-align: center; margin-top: 8px; }
.safe { margin: 16px 0 0; display: flex; gap: 6px; align-items: flex-start; }
.alt { margin-top: 14px; border-top: 1px solid var(--line); padding-top: 12px; }
.link { display: flex; align-items: center; gap: 10px; background: var(--hover); border-radius: 10px; padding: 10px 12px; word-break: break-all; }
.done { text-align: center; color: var(--ok); padding: 10px 0; }
.done h2 { color: var(--text); margin: 10px 0 6px; }
.msg { color: var(--danger); margin-bottom: 10px; }
</style>
