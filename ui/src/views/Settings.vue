<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '../api'
import { store, act, copyText } from '../store'
import Icon from '../components/Icon.vue'

const s = computed(() => store.state!)
const deviceName = ref(s.value.me.name)
const syncRoot = ref(s.value.settings.syncRoot)
const up = ref(s.value.settings.maxSendKbps)
const down = ref(s.value.settings.maxRecvKbps)
const adv = ref<any>(null)
const mcp = ref<any>(null)
const showMcp = ref(false)
async function loadMcp() { mcp.value = await api('GET', '/mcp'); showMcp.value = true }
const mcpLevels = [
  { v: 'off', t: '关闭', d: '智能体无法访问 OpenSync' },
  { v: 'read', t: '只读', d: '查看同步状态、等待同步完成、查看历史版本' },
  { v: 'manage', t: '可管理', d: '另外可以新建空间、暂停、恢复历史版本、处理冲突' },
]
watch(() => s.value.me.name, v => (deviceName.value = v))

const set = (body: any, msg = '已保存') => act(() => api('PATCH', '/settings', body), msg)
async function logout() {
  if (!confirm('断开这台电脑？\n它会从账号中移除并停止同步，本地文件全部保留。')) return
  await act(() => api('POST', '/logout'), '已断开')
}
async function showAdvanced() { adv.value = await api('GET', '/advanced') }
</script>

<template>
  <h1>设置</h1>
  <p class="muted sub">大多数情况下保持默认即可</p>

  <div class="card sec">
    <h2>这台电脑</h2>
    <div class="line"><div class="grow"><b>电脑名称</b><div class="small muted">在其它电脑上显示的名字</div></div>
      <input class="input w" v-model="deviceName" /><button class="btn" :disabled="deviceName === s.me.name" @click="set({ deviceName }, '已重命名')">保存</button></div>
    <div class="line"><div class="grow"><b>开机自动启动</b><div class="small muted">{{ s.app.mode === 'headless' ? '写入 systemd 用户服务（需执行一次 systemctl --user enable --now opensync）' : '登录系统后在后台自动同步' }}</div></div>
      <button class="switch" :class="{ on: s.settings.autostart }" @click="set({ autostart: !s.settings.autostart })" /></div>
    <div v-if="s.app.mode === 'gui'" class="line"><div class="grow"><b>关闭窗口时保持后台同步</b><div class="small muted">可以从{{ s.app.os === 'darwin' ? '菜单栏' : '系统托盘' }}图标重新打开</div></div>
      <button class="switch" :class="{ on: s.settings.closeToTray }" @click="set({ closeToTray: !s.settings.closeToTray })" /></div>
    <div class="line"><div class="grow"><b>桌面通知</b><div class="small muted">新空间、冲突文件等重要事件</div></div>
      <button class="switch" :class="{ on: s.settings.notifications }" @click="set({ notifications: !s.settings.notifications })" /></div>
    <div class="line"><div class="grow"><b>新空间的默认保存位置</b><div class="small muted">其它电脑上的空间自动同步到这里</div></div>
      <input class="input w mono" v-model="syncRoot" /><button class="btn" :disabled="syncRoot === s.settings.syncRoot" @click="set({ syncRoot })">保存</button></div>
  </div>

  <div class="card sec">
    <h2>网络</h2>
    <div class="line"><div class="grow"><b>上传限速</b><div class="small muted">KB/s，0 表示不限制</div></div>
      <input class="input n" type="number" min="0" v-model.number="up" /><button class="btn" @click="set({ maxSendKbps: up })">保存</button></div>
    <div class="line"><div class="grow"><b>下载限速</b><div class="small muted">KB/s，0 表示不限制</div></div>
      <input class="input n" type="number" min="0" v-model.number="down" /><button class="btn" @click="set({ maxRecvKbps: down })">保存</button></div>
    <p class="small muted note">局域网内的电脑会优先直接传输；不在同一网络时自动打洞直连，失败时通过你的服务器中继，全程端到端加密。</p>
  </div>

  <div class="card sec">
    <h2>智能体（MCP）</h2>
    <p class="small muted note">让 Claude Code、Claude Desktop、Cursor 等 AI 智能体查询和管理同步，例如“把这个项目同步到工作站，同步完告诉我”。智能体不能删除文件、移除设备或修改账号；它的每次操作都会出现在文件动态中，并发送通知。</p>
    <div class="levels">
      <div v-for="l in mcpLevels" :key="l.v" class="lvl" :class="{ on: s.settings.mcp === l.v }" @click="set({ mcp: l.v }, '智能体权限：' + l.t)">
        <b>{{ l.t }}</b><span class="small muted">{{ l.d }}</span>
      </div>
    </div>
    <div class="line" v-if="s.settings.mcp !== 'off'"><div class="grow"><b>接入配置</b><div class="small muted">复制到你的智能体工具中即可</div></div>
      <button class="btn" @click="loadMcp">{{ showMcp ? '刷新' : '显示' }}</button></div>
    <div v-if="showMcp && mcp && s.settings.mcp !== 'off'" class="mcpcfg">
      <div class="small muted">Claude Code（终端执行）</div>
      <div class="code"><span class="mono selectable grow">{{ mcp.claudeCode }}</span><button class="btn sm" @click="copyText(mcp.claudeCode)">复制</button></div>
      <div class="small muted">Claude Desktop / Cursor 等（加入 MCP 配置文件）</div>
      <div class="code"><pre class="mono selectable grow">{{ mcp.claudeDesktop }}</pre><button class="btn sm" @click="copyText(mcp.claudeDesktop)">复制</button></div>
    </div>
  </div>

  <div class="card sec">
    <h2>账号与服务器</h2>
    <div class="line"><div class="grow"><b>{{ s.account.username }}</b><span v-if="s.account.isAdmin" class="badge blue" style="margin-left:6px">管理员</span>
      <div class="small muted mono">{{ s.account.hubName }} · {{ s.account.hubUrl }}</div></div>
      <span class="badge" :class="s.hubOnline ? 'ok' : 'warn'">{{ s.hubOnline ? '已连接' : '连接中断' }}</span>
      <button class="btn" @click="act(() => api('POST', '/open', { url: s.account.hubUrl }))"><Icon name="open" /> 服务器网页</button></div>
    <div class="line"><div class="grow"><b>断开这台电脑</b><div class="small muted">从账号中移除并停止同步，本地文件保留</div></div>
      <button class="btn danger" @click="logout">断开</button></div>
  </div>

  <div class="card sec">
    <h2>关于</h2>
    <div class="line"><div class="grow">OpenSync {{ s.app.version }} · 同步引擎 Syncthing {{ s.app.engineVersion }} · {{ s.app.platform }}</div>
      <button class="btn ghost" @click="showAdvanced">高级信息</button></div>
    <div v-if="adv" class="adv">
      <div class="small">设备 ID：<span class="mono selectable">{{ adv.deviceId }}</span> <a @click="copyText(adv.deviceId)">复制</a></div>
      <div class="small">配置目录：<span class="mono selectable">{{ adv.configDir }}</span> · 监听端口 {{ adv.listenPort }}</div>
      <div class="small" v-if="adv.url">引擎原生界面：<a @click="act(() => api('POST', '/open', { url: adv.url }))">{{ adv.url }}</a>（用户名 opensync，密码 <span class="mono selectable">{{ adv.password }}</span>）。仅供排查问题，修改可能会被 OpenSync 覆盖。</div>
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
