<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { api } from '../api'
import { store, refresh } from '../store'

interface ConnectResult { done: boolean; step?: string; hubUrl: string; hubName: string; invite?: string; registration?: string }

const link = ref('')
const fromClipboard = ref(false)
const busy = ref(false)
const err = ref('')
const step = ref<ConnectResult | null>(null)
const username = ref('')
const password = ref('')
const s = computed(() => store.state)

onMounted(async () => {
  if (s.value?.pendingLink) {
    link.value = s.value.pendingLink
    connect()
    return
  }
  try {
    const r = await api<{ link: string }>('GET', '/clipboard-link')
    if (r.link) { link.value = r.link; fromClipboard.value = true }
  } catch {}
})

async function connect() {
  if (!link.value.trim()) { err.value = '请粘贴连接链接或输入服务器地址'; return }
  busy.value = true; err.value = ''
  try {
    const r = await api<ConnectResult>('POST', '/connect', { link: link.value })
    if (r.done) await refresh()
    else step.value = r
  } catch (e: any) { err.value = e.message } finally { busy.value = false }
}

async function account() {
  if (!step.value) return
  busy.value = true; err.value = ''
  try {
    await api('POST', '/connect/account', { step: step.value.step, hubUrl: step.value.hubUrl, username: username.value, password: password.value, invite: step.value.invite || '' })
    await refresh()
  } catch (e: any) { err.value = e.message } finally { busy.value = false }
}

const titles: Record<string, [string, string, string]> = {
  setup: ['初始化你的服务器', '这是一台全新的 OpenSync 服务器。设置管理员账号，这台电脑会自动加入。', '完成并开始使用'],
  login: ['登录', '使用你在该服务器上的账号登录。', '登录'],
  register: ['创建账号', '你收到了邀请，创建一个账号即可开始同步。', '创建账号并连接'],
}
</script>

<template>
  <div class="onb">
    <div class="panel card">
      <div class="logo">⇅</div>

      <template v-if="!step">
        <h1>连接你的私有同步服务</h1>
        <p class="muted lead">粘贴连接链接，一步完成。文件只在你的设备之间点对点传输。</p>
        <div v-if="s?.revoked" class="revoked">此电脑已被从账号中移除，同步已停止，本地文件都还在。重新连接即可恢复。</div>
        <form @submit.prevent="connect">
          <input class="input big" v-model="link" placeholder="https://你的服务器/j/XXXXXXXX" autofocus spellcheck="false" />
          <div v-if="fromClipboard" class="hint ok">已从剪贴板读取连接链接</div>
          <button class="btn primary lg block" :disabled="busy">{{ busy ? '正在连接…' : '连接' }}</button>
        </form>
        <div v-if="err" class="err">{{ err }}</div>
        <div class="help small muted">
          <p><b>怎么获取连接链接？</b>在已连接的电脑上打开 OpenSync →「我的设备」→「添加电脑」；或在服务器网页里点「添加电脑」。</p>
          <p>也可以直接输入服务器地址（例如 <span class="mono">sync.example.com:8080</span>），用账号密码登录。还没有服务器？查看部署文档，一条命令即可部署。</p>
        </div>
      </template>

      <template v-else>
        <h1>{{ titles[step.step || 'login'][0] }}</h1>
        <p class="muted lead">{{ titles[step.step || 'login'][1] }}<br /><span class="small">服务器：{{ step.hubName }} · {{ step.hubUrl }}</span></p>
        <form @submit.prevent="account">
          <div class="field"><label>用户名</label><input class="input" v-model="username" autocomplete="username" autofocus /></div>
          <div class="field"><label>密码{{ step.step === 'login' ? '' : '（至少 6 位）' }}</label><input class="input" type="password" v-model="password" :autocomplete="step.step === 'login' ? 'current-password' : 'new-password'" /></div>
          <button class="btn primary lg block" :disabled="busy">{{ busy ? '请稍候…' : titles[step.step || 'login'][2] }}</button>
        </form>
        <div v-if="err" class="err">{{ err }}</div>
        <p v-if="step.step === 'login' && step.registration === 'open'" class="small muted">没有账号？<a @click="step = { ...step!, step: 'register' }">注册一个</a></p>
        <p class="small"><a @click="step = null; err = ''">← 返回</a></p>
      </template>
    </div>
    <p class="foot small faint">OpenSync {{ s?.app.version }} · 引擎 Syncthing {{ s?.app.engineVersion || '启动中' }}</p>
  </div>
</template>

<style scoped>
.onb { min-height: 100%; display: grid; place-content: center; justify-items: center; padding: 32px 16px; --wails-draggable: drag; }
.panel { width: min(480px, 92vw); padding: 36px 36px 28px; --wails-draggable: no-drag; }
.logo { width: 52px; height: 52px; border-radius: 15px; background: linear-gradient(135deg, #2f6bff, #22c1c3); color: #fff; display: grid; place-items: center; font-size: 26px; font-weight: 700; margin-bottom: 18px; }
.lead { margin: 8px 0 22px; }
.input.big { height: 46px; font-size: 15px; }
.block { width: 100%; margin-top: 14px; }
.hint { font-size: 12px; margin-top: 6px; }
.hint.ok { color: var(--ok); }
.err { color: var(--danger); margin-top: 12px; }
.help { margin-top: 22px; border-top: 1px solid var(--line); padding-top: 14px; }
.help p { margin: 0 0 8px; }
.revoked { background: var(--warn-weak); color: var(--warn); padding: 10px 12px; border-radius: 10px; margin-bottom: 14px; font-size: 13px; }
.foot { margin-top: 16px; }
</style>
