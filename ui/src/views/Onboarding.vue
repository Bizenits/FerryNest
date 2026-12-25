<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { api } from '../api'
import { store, refresh } from '../store'
import { t, languages } from '../i18n'
import Icon from '../components/Icon.vue'

interface ConnectResult { done: boolean; step?: string; hubUrl: string; hubPin?: string; hubName: string; lan?: boolean; invite?: string; registration?: string; setupCode?: boolean; insecure?: boolean }
interface LanHost { hubId: string; name: string; owner: string; device: string; url: string; ip: string; self: boolean }

const link = ref('')
const fromClipboard = ref(false)
const busy = ref(false)
const err = ref('')
const step = ref<ConnectResult | null>(null)
const username = ref('')
const password = ref('')
const code = ref('')
const setupCode = ref('')
const hosts = ref<LanHost[]>([])
const searching = ref(true)
const confirmHost = ref(false)
const s = computed(() => store.state)
let timer: number | undefined

async function search() {
  try { hosts.value = (await api<LanHost[]>('GET', '/lan/hosts')).filter(h => !h.self) } catch {}
  searching.value = false
}

onMounted(async () => {
  search()
  timer = window.setInterval(() => { if (!step.value) search() }, 6000)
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
onUnmounted(() => clearInterval(timer))

// Opened from an ferrynest:// link while this page is already showing.
watch(() => s.value?.pendingLink, l => {
  if (l && l !== link.value && !busy.value) { link.value = l; connect() }
})

async function run(fn: () => Promise<unknown>) {
  busy.value = true; err.value = ''
  try { await fn() } catch (e: any) { err.value = e.message } finally { busy.value = false }
}

function connect() {
  if (!link.value.trim()) { err.value = t('请粘贴连接链接或输入服务器地址'); return }
  return run(async () => {
    const r = await api<ConnectResult>('POST', '/connect', { link: link.value })
    if (r.done) await refresh()
    else { step.value = r; code.value = '' }
  })
}

function pickHost(h: LanHost) {
  err.value = ''; code.value = ''
  step.value = { done: false, step: 'pair', hubUrl: h.url, hubPin: h.hubId, hubName: h.name, lan: true }
}

function pair() {
  if (!step.value) return
  return run(async () => {
    await api('POST', '/pair', { hubUrl: step.value!.hubUrl, hubPin: step.value!.hubPin || '', code: code.value })
    await refresh()
  })
}

function account() {
  if (!step.value) return
  return run(async () => {
    await api('POST', '/connect/account', { step: step.value!.step, hubUrl: step.value!.hubUrl, hubPin: step.value!.hubPin || '', username: username.value, password: password.value, invite: step.value!.invite || '', code: setupCode.value })
    await refresh()
  })
}

function becomeHost() {
  return run(async () => { await api('POST', '/lan/host'); await refresh() })
}

async function setLanguage(c: string) {
  try { await api('PATCH', '/settings', { language: c }); await refresh() } catch {}
}

function onCode(e: Event) {
  code.value = (e.target as HTMLInputElement).value.replace(/\D/g, '').slice(0, 6)
  if (code.value.length === 6 && !busy.value) pair()
}

const titles = computed<Record<string, [string, string, string]>>(() => ({
  setup: [t('初始化你的服务器'), t('这是一台全新的 FerryNest 服务器。设置管理员账号，这台电脑会自动加入。'), t('完成并开始使用')],
  login: [t('登录'), t('使用你在该服务器上的账号登录。'), t('登录')],
  register: [t('创建账号'), t('你收到了邀请，创建一个账号即可开始同步。'), t('创建账号并连接')],
}))
const short = (id?: string) => (id || '').slice(0, 7)
</script>

<template>
  <div class="onb">
    <div class="panel card">
      <div class="top">
        <div class="brand"><div class="logo">⇅</div><div><b>FerryNest</b> <span class="muted">{{ t('同舟') }}</span></div></div>
        <select class="lang" :value="s?.settings.language || ''" @change="setLanguage(($event.target as HTMLSelectElement).value)" :title="t('语言')">
          <option v-for="l in languages" :key="l.code" :value="l.code">{{ l.name }}</option>
        </select>
      </div>

      <!-- home -->
      <template v-if="!step">
        <h1>{{ t('连接你的其它电脑') }}</h1>
        <p class="muted lead">{{ t('文件只在你的电脑之间点对点传输，不经过任何网盘。') }}</p>
        <div v-if="s?.revoked" class="revoked">{{ t('此电脑已被从账号中移除，同步已停止，本地文件都还在。重新连接即可恢复。') }}</div>

        <div class="sec">
          <div class="between"><b>{{ t('局域网中的主机') }}</b><a class="small" @click="searching = true; search()">{{ searching ? t('正在搜索…') : t('刷新') }}</a></div>
          <div v-for="h in hosts" :key="h.hubId" class="host" @click="pickHost(h)">
            <div class="hicon"><Icon name="server" /></div>
            <div class="grow"><div class="ellipsis"><b>{{ h.name }}</b></div><div class="small muted ellipsis">{{ h.owner }} · {{ h.device }} · {{ h.ip }}</div></div>
            <Icon name="chevron" />
          </div>
          <div v-if="!hosts.length && !searching" class="small muted none">{{ t('没有发现主机。可以让这台电脑来当主机，或粘贴连接链接。') }}</div>
        </div>

        <form class="sec" @submit.prevent="connect">
          <b>{{ t('连接链接或服务器地址') }}</b>
          <input class="input big" v-model="link" :placeholder="t('粘贴链接，或输入 192.168.1.5 / sync.example.com')" spellcheck="false" />
          <div v-if="fromClipboard" class="hint ok">{{ t('已从剪贴板读取连接链接') }}</div>
          <button class="btn primary block" :disabled="busy">{{ busy ? t('正在连接…') : t('连接') }}</button>
        </form>

        <div class="sec hostcard" v-if="!confirmHost" @click="confirmHost = true">
          <Icon name="home" :size="22" />
          <div class="grow"><b>{{ t('让这台电脑作为主机') }}</b><div class="small muted">{{ t('没有服务器也能用：家里或办公室的其它电脑在同一网络里输入配对码就能加入。') }}</div></div>
          <Icon name="chevron" />
        </div>
        <div v-else class="sec confirm">
          <p class="small">{{ t('这台电脑会成为局域网主机：负责配对和协调，文件仍然在电脑之间直接传输。它关机时，已配对的电脑之间照常同步，只是暂时不能添加电脑或新建空间。') }}</p>
          <div class="row"><button class="btn primary" :disabled="busy" @click="becomeHost">{{ busy ? t('请稍候…') : t('确定，作为主机') }}</button><button class="btn" @click="confirmHost = false">{{ t('取消') }}</button></div>
        </div>
        <div v-if="err" class="err">{{ err }}</div>
      </template>

      <!-- pairing code -->
      <template v-else-if="step.step === 'pair'">
        <h1>{{ t('输入配对码') }}</h1>
        <p class="muted lead">{{ t('在「{name}」或任意已连接的电脑上打开 FerryNest →「我的设备」→「添加电脑」，输入显示的 6 位数字。', { name: step.hubName }) }}</p>
        <form @submit.prevent="pair">
          <input class="input code mono" :value="code" @input="onCode" inputmode="numeric" autocomplete="one-time-code" maxlength="6" placeholder="······" autofocus />
          <button class="btn primary lg block" :disabled="busy || code.length !== 6">{{ busy ? t('正在验证…') : t('配对') }}</button>
        </form>
        <div v-if="err" class="err">{{ err }}</div>
        <p class="small muted verify"><Icon name="vpn" :size="14" /> {{ t('配对码不会在网络上传输，两台电脑会互相验证对方知道它，选错主机也不会泄露任何内容。') }}<br />{{ step.hubUrl }}<template v-if="step.hubPin"> · {{ t('主机标识 {id}', { id: short(step.hubPin) }) }}</template></p>
        <p class="small"><a @click="step = null; err = ''">{{ t('← 返回') }}</a></p>
      </template>

      <!-- account -->
      <template v-else>
        <h1>{{ titles[step.step || 'login'][0] }}</h1>
        <p class="muted lead">{{ titles[step.step || 'login'][1] }}<br /><span class="small">{{ t('服务器：{name} · {url}', { name: step.hubName, url: step.hubUrl }) }}</span></p>
        <div v-if="step.insecure" class="revoked">{{ t('这个服务器用的是没有加密的 HTTP，在公网上密码可能被别人看到。建议先给服务器配置域名和 HTTPS，再连接。') }}</div>
        <form @submit.prevent="account">
          <div v-if="step.step === 'setup' && step.setupCode" class="field"><label>{{ t('初始化码') }}</label><input class="input mono" v-model="setupCode" autocomplete="off" spellcheck="false" placeholder="XXXX-XXXX-XXXX" />
            <div class="small muted">{{ t('显示在服务器的启动日志里，也保存在数据文件夹的 setup-code 文件中。') }}</div></div>
          <div class="field"><label>{{ t('用户名') }}</label><input class="input" v-model="username" autocomplete="username" autofocus /></div>
          <div class="field"><label>{{ step.step === 'login' ? t('密码') : t('密码（至少 10 位）') }}</label><input class="input" type="password" v-model="password" :autocomplete="step.step === 'login' ? 'current-password' : 'new-password'" /></div>
          <button class="btn primary lg block" :disabled="busy">{{ busy ? t('请稍候…') : titles[step.step || 'login'][2] }}</button>
        </form>
        <div v-if="err" class="err">{{ err }}</div>
        <p v-if="step.step === 'login'" class="small muted">{{ t('已有电脑连接了这个账号？') }}<a @click="step = { ...step!, step: 'pair' }; err = ''">{{ t('用配对码加入') }}</a></p>
        <p v-if="step.step === 'login' && step.registration === 'open'" class="small muted">{{ t('没有账号？') }}<a @click="step = { ...step!, step: 'register' }">{{ t('注册一个') }}</a></p>
        <p class="small"><a @click="step = null; err = ''">{{ t('← 返回') }}</a></p>
      </template>
    </div>
    <p class="foot small faint">{{ t('FerryNest {v} · 引擎 Syncthing {e}', { v: s?.app.version, e: s?.app.engineVersion || t('启动中') }) }}</p>
  </div>
</template>

<style scoped>
.onb { min-height: 100%; display: grid; place-content: center; justify-items: center; padding: 32px 16px; --wails-draggable: drag; }
.panel { width: min(500px, 92vw); padding: 30px 32px 24px; --wails-draggable: no-drag; }
.top { display: flex; justify-content: space-between; align-items: center; margin-bottom: 18px; }
.brand { display: flex; align-items: center; gap: 10px; }
.lang { border: 1px solid var(--line); border-radius: 8px; background: var(--card); padding: 4px 8px; font-size: 12px; color: var(--muted); }
.logo { width: 40px; height: 40px; border-radius: 12px; background: linear-gradient(135deg, #2f6bff, #22c1c3); color: #fff; display: grid; place-items: center; font-size: 20px; font-weight: 700; }
.lead { margin: 6px 0 16px; }
.sec { display: grid; gap: 8px; padding: 14px 0; border-top: 1px solid var(--line); }
.host { display: flex; align-items: center; gap: 12px; padding: 10px 12px; border: 1px solid var(--line); border-radius: 12px; cursor: pointer; }
.host:hover, .hostcard:hover { border-color: var(--primary); background: var(--primary-weak); }
.hicon { width: 36px; height: 36px; border-radius: 10px; display: grid; place-items: center; background: var(--primary-weak); color: var(--primary); flex: none; }
.none { padding: 4px 0; }
.hostcard { display: flex; align-items: center; gap: 12px; cursor: pointer; padding: 14px 12px; border: 1px dashed var(--line); border-radius: 12px; margin-top: 4px; color: var(--primary); }
.hostcard .grow { color: var(--text); }
.confirm p { margin: 0; }
.input.big { height: 44px; font-size: 15px; }
.input.code { height: 64px; font-size: 34px; letter-spacing: 14px; text-align: center; }
.block { width: 100%; margin-top: 6px; }
.lg.block { margin-top: 14px; }
.hint { font-size: 12px; }
.hint.ok { color: var(--ok); }
.err { color: var(--danger); margin-top: 12px; white-space: pre-line; }
.verify { margin-top: 18px; line-height: 1.7; }
.revoked { background: var(--warn-weak); color: var(--warn); padding: 10px 12px; border-radius: 10px; margin-bottom: 14px; font-size: 13px; }
.foot { margin-top: 16px; }
</style>
