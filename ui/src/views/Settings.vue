<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '../api'
import { store, act, copyText, go } from '../store'
import { t, languages } from '../i18n'
import HubTrouble from '../components/HubTrouble.vue'
import Icon from '../components/Icon.vue'
import AgentClients from '../components/AgentClients.vue'

const s = computed(() => store.state!)
const deviceName = ref(s.value.me.name)
const syncRoot = ref(s.value.settings.syncRoot)
const up = ref(s.value.settings.maxSendKbps)
const down = ref(s.value.settings.maxRecvKbps)
const adv = ref<any>(null)
const mcp = ref<any>(null)
const mcpLevels = computed(() => [
  { v: 'off', t: t('关闭'), d: t('智能体无法访问 FerryNest；需要时会弹窗请你允许') },
  { v: 'read', t: t('只读'), d: t('查看同步状态、等待同步完成、查看历史版本') },
  { v: 'manage', t: t('可管理'), d: t('另外可以新建空间、暂停、恢复历史版本、处理冲突') },
])
watch(() => s.value.me.name, v => (deviceName.value = v))
// show the copy-paste setup as soon as agent access is on
watch(() => s.value.settings.mcp, async l => {
  if (l !== 'off' && !mcp.value) { try { mcp.value = await api('GET', '/mcp') } catch {} }
}, { immediate: true })

const set = (body: any, msg = t('已保存')) => act(() => api('PATCH', '/settings', body), msg)
async function logout() {
  if (!confirm(t('断开这台电脑？\n它会从账号中移除并停止同步，本地文件全部保留。'))) return
  await act(() => api('POST', '/logout'), t('已断开'))
}
async function showAdvanced() { adv.value = await api('GET', '/advanced') }
const repairing = ref(false)
async function repairMac() {
  repairing.value = true
  await act(() => api('POST', '/mac/repair'), t('修复完成，同步引擎已重新启动'))
  repairing.value = false
}
const mac = computed(() => s.value.app.mac)
</script>

<template>
  <h1>{{ t('设置') }}</h1>
  <p class="muted sub">{{ t('大多数情况下保持默认即可') }}</p>

  <div v-if="mac?.applicable" class="card sec">
    <h2>{{ t('macOS 应用修复') }}</h2>
    <div class="line"><div class="grow"><b>{{ mac.signatureOk ? t('应用签名正常') : t('应用签名对这台 Mac 无效') }}</b>
      <div class="small muted">{{ t('从其它电脑拷贝或从网上下载的 FerryNest，可能被 macOS 提示“已损坏”或悄悄阻止同步引擎运行。一键修复会去掉下载隔离标记，并在这台 Mac 上重新签名。') }}</div>
      <div v-if="mac.detail" class="small mono faint">{{ mac.detail }}</div></div>
      <button class="btn" :class="{ primary: !mac.signatureOk }" :disabled="repairing" @click="repairMac"><Icon name="vpn" /> {{ repairing ? t('正在修复…') : t('一键修复（重新签名）') }}</button></div>
  </div>

  <div class="card sec">
    <h2>{{ t('这台电脑') }}</h2>
    <div class="line"><div class="grow"><b>{{ t('语言') }}</b><div class="small muted">Language</div></div>
      <select class="input w" :value="s.settings.language" @change="set({ language: ($event.target as HTMLSelectElement).value })">
        <option v-for="l in languages" :key="l.code" :value="l.code">{{ l.name }}</option>
      </select></div>
    <div class="line"><div class="grow"><b>{{ t('电脑名称') }}</b><div class="small muted">{{ t('在其它电脑上显示的名字') }}</div></div>
      <input class="input w" v-model="deviceName" /><button class="btn" :disabled="deviceName === s.me.name" @click="set({ deviceName }, t('已重命名'))">{{ t('保存') }}</button></div>
    <div class="line"><div class="grow"><b>{{ t('开机自动启动') }}</b><div class="small muted">{{ s.app.mode === 'headless' ? t('写入 systemd 用户服务（需执行一次 systemctl --user enable --now ferrynest）') : t('登录系统后在后台自动同步') }}</div></div>
      <button class="switch" :class="{ on: s.settings.autostart }" @click="set({ autostart: !s.settings.autostart })" /></div>
    <div v-if="s.app.mode === 'gui'" class="line"><div class="grow"><b>{{ t('关闭窗口时保持后台同步') }}</b><div class="small muted">{{ s.app.os === 'darwin' ? t('可以从菜单栏图标重新打开') : t('可以从系统托盘图标重新打开') }}</div></div>
      <button class="switch" :class="{ on: s.settings.closeToTray }" @click="set({ closeToTray: !s.settings.closeToTray })" /></div>
    <div class="line"><div class="grow"><b>{{ t('桌面通知') }}</b><div class="small muted">{{ t('新空间、冲突文件等重要事件') }}</div></div>
      <button class="switch" :class="{ on: s.settings.notifications }" @click="set({ notifications: !s.settings.notifications })" /></div>
    <div class="line"><div class="grow"><b>{{ t('新空间的默认保存位置') }}</b><div class="small muted">{{ t('其它电脑上的空间自动同步到这里') }}</div></div>
      <input class="input w mono" v-model="syncRoot" /><button class="btn" :disabled="syncRoot === s.settings.syncRoot" @click="set({ syncRoot })">{{ t('保存') }}</button></div>
  </div>

  <div class="card sec">
    <h2>{{ t('网络') }}</h2>
    <div class="line"><div class="grow"><b>{{ t('上传限速') }}</b><div class="small muted">{{ t('KB/s，0 表示不限制') }}</div></div>
      <input class="input n" type="number" min="0" v-model.number="up" /><button class="btn" @click="set({ maxSendKbps: up })">{{ t('保存') }}</button></div>
    <div class="line"><div class="grow"><b>{{ t('下载限速') }}</b><div class="small muted">{{ t('KB/s，0 表示不限制') }}</div></div>
      <input class="input n" type="number" min="0" v-model.number="down" /><button class="btn" @click="set({ maxRecvKbps: down })">{{ t('保存') }}</button></div>
    <p class="small muted note">{{ t('局域网内的电脑会优先直接传输；不在同一网络时自动打洞直连，失败时通过你的服务器中继，全程端到端加密。') }}</p>
  </div>

  <div class="card sec">
    <h2>{{ t('智能体（MCP）') }}</h2>
    <p class="small muted note">{{ t('让 Claude Code、Claude Desktop、Cursor 等 AI 智能体查询和管理同步，例如“把这个项目同步到工作站，同步完告诉我”。智能体不能删除文件、移除设备或修改账号；它的每次操作都会出现在文件动态中，并发送通知。') }}</p>
    <div class="levels">
      <div v-for="l in mcpLevels" :key="l.v" class="lvl" :class="{ on: s.settings.mcp === l.v }" @click="set({ mcp: l.v }, t('智能体权限：{level}', { level: l.t }))">
        <b>{{ l.t }}</b><span class="small muted">{{ l.d }}</span>
      </div>
    </div>
    <AgentClients />
    <div class="mcpcfg" v-if="mcp">
      <div class="small muted">{{ t('接入配置：复制到你的智能体工具中即可（只需一次）') }}</div>
      <div class="small muted">{{ t('Claude Code（终端执行）') }}</div>
      <div class="code"><span class="mono selectable grow">{{ mcp.claudeCode }}</span><button class="btn sm" @click="copyText(mcp.claudeCode)">{{ t('复制') }}</button></div>
      <div class="small muted">{{ t('Claude Desktop / Cursor 等（加入 MCP 配置文件）') }}</div>
      <div class="code"><pre class="mono selectable grow">{{ mcp.claudeDesktop }}</pre><button class="btn sm" @click="copyText(mcp.claudeDesktop)">{{ t('复制') }}</button></div>
    </div>
  </div>

  <div class="card sec">
    <h2>{{ t('账号与服务器') }}</h2>
    <div class="line"><div class="grow"><b>{{ s.account.username }}</b><span v-if="s.account.isAdmin" class="badge blue" style="margin-left:6px">{{ t('管理员') }}</span>
      <div class="small muted mono">{{ s.account.hubName }} · {{ s.lan.host ? t('本机是局域网主机') : s.account.hubUrl }}</div></div>
      <span class="badge" :class="s.hubOnline ? 'ok' : 'warn'">{{ s.hubOnline ? t('已连接') : t('连接中断') }}</span>
      <button v-if="s.account.isAdmin" class="btn" @click="go('admin')"><Icon name="server" /> {{ t('服务器管理') }}</button>
      <button v-else-if="!s.lan.host" class="btn" @click="act(() => api('POST', '/open', { url: s.account.hubUrl }))"><Icon name="open" /> {{ t('服务器网页') }}</button></div>
    <div v-if="s.settings.insecure" class="line"><Icon name="alert" /><div class="grow small">{{ t('到服务器的连接没有加密（HTTP），在公网上登录信息可能被别人看到。请给服务器配置域名和 HTTPS，再断开并用新地址重新连接。') }}</div></div>
    <HubTrouble v-if="!s.hubOnline && !s.lan.host" />
    <div class="line"><div class="grow"><b>{{ t('断开这台电脑') }}</b><div class="small muted">{{ t('从账号中移除并停止同步，本地文件保留') }}</div></div>
      <button class="btn danger" @click="logout">{{ t('断开') }}</button></div>
  </div>

  <div class="card sec">
    <h2>{{ t('关于') }}</h2>
    <div class="line"><div class="grow">{{ t('FerryNest {v} · 同步引擎 Syncthing {e} · {p}', { v: s.app.version, e: s.app.engineVersion, p: s.app.platform }) }}</div>
      <button v-if="s.app.latest" class="btn primary" @click="act(() => api('POST', '/open', { url: s.app.latestUrl }))">{{ t('更新到 {v}', { v: s.app.latest }) }}</button>
      <button class="btn ghost" @click="showAdvanced">{{ t('高级信息') }}</button></div>
    <div class="line"><div class="grow"><b>{{ t('有新版本时提醒我') }}</b><div class="small muted">{{ t('每天向 GitHub 查询一次最新版本号，不发送任何关于你或文件的信息；不会自动下载或安装') }}</div></div>
      <button class="switch" :class="{ on: s.settings.updateCheck }" @click="set({ updateCheck: !s.settings.updateCheck })" /></div>
    <div v-if="adv" class="adv">
      <div class="small">{{ t('设备 ID：') }}<span class="mono selectable">{{ adv.deviceId }}</span> <a @click="copyText(adv.deviceId)">{{ t('复制') }}</a></div>
      <div class="small">{{ t('配置目录：{dir} · 监听端口 {port}', { dir: adv.configDir, port: adv.listenPort }) }}</div>
      <div class="small" v-if="adv.url">{{ t('引擎原生界面：') }}<a @click="act(() => api('POST', '/open', { url: adv.url }))">{{ adv.url }}</a> {{ t('（用户名 ferrynest，密码 {pw}）。仅供排查问题，修改可能会被 FerryNest 覆盖。', { pw: adv.password }) }}</div>
      <pre class="logs mono selectable">{{ (adv.logs || []).join('\n') }}</pre>
    </div>
  </div>
</template>

<style scoped>
.sub { margin: 4px 0 20px; }
.sec { padding: 6px 20px 10px; margin-bottom: 16px; box-shadow: none; }
.sec h2 { margin: 14px 0 4px; }
.line { display: flex; align-items: center; gap: 10px; padding: 12px 0; border-top: 1px solid var(--line); }
.sec h2 + .line { border-top: 0; }
.w { width: 260px; }
.n { width: 110px; }
.note { margin: 4px 0 8px; }
.levels { display: grid; grid-template-columns: repeat(3, 1fr); gap: 8px; margin: 4px 0 8px; }
.lvl { display: grid; gap: 2px; padding: 10px 12px; border: 1px solid var(--line); border-radius: 10px; cursor: pointer; }
.lvl.on { border-color: var(--primary); background: var(--primary-weak); }
.mcpcfg { display: grid; gap: 6px; padding-bottom: 12px; }
.code { display: flex; gap: 8px; align-items: flex-start; background: var(--hover); border-radius: 8px; padding: 8px 10px; }
.code pre { margin: 0; white-space: pre-wrap; word-break: break-all; }
.adv { display: grid; gap: 6px; padding-bottom: 10px; }
.logs { max-height: 220px; overflow: auto; background: var(--hover); padding: 10px; border-radius: 8px; white-space: pre-wrap; margin: 0; }
</style>
