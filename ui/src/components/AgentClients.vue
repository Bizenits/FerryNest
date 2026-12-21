<script setup lang="ts">
// Settings → AI agents: every agent (MCP client) with its own access level
// and spaces. Agents added here get a token; agents that only report their
// name appear by themselves the first time they connect.
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { api } from '../api'
import { store, act, copyText } from '../store'
import { t } from '../i18n'
import { ago } from '../util'
import Modal from './Modal.vue'

interface SpaceRef { folderId: string; name: string }
interface Client {
  id: string; name: string; client?: string; level: '' | 'off' | 'read' | 'manage'; effectiveLevel: string
  spaces: SpaceRef[]; byToken: boolean; createdAt: string; lastSeen: string
}
interface Created { client: Client; token: string; setup: Record<string, string> }

const list = ref<{ defaultLevel: string; clients: Client[] }>({ defaultLevel: 'off', clients: [] })
async function load() { try { list.value = await api('GET', '/agents') } catch {} }
let timer: number | undefined
onMounted(() => { load(); timer = window.setInterval(load, 10000) })
onUnmounted(() => clearInterval(timer))

const spaces = computed(() => (store.state?.spaces || []).map(s => ({ id: s.id, folderId: s.folderId, name: s.name })))
const levelName = (l: string) => ({ off: t('关闭'), read: t('只读'), manage: t('可管理') } as Record<string, string>)[l] || l
const scopeText = (c: Client) => c.spaces.length ? c.spaces.map(s => s.name).join('、') : t('所有空间')

async function setLevel(c: Client, level: string) {
  await act(() => api('PATCH', '/agents/' + c.id, { level }), t('已保存'))
  load()
}
async function revoke(c: Client) {
  const q = c.byToken
    ? t('撤销「{name}」？它的令牌会立即失效。', { name: c.name })
    : t('关闭「{name}」的访问？它再次请求时会弹窗问你。', { name: c.name })
  if (!confirm(q)) return
  await act(() => api('DELETE', '/agents/' + c.id), c.byToken ? t('已撤销') : t('已关闭'))
  load()
}

// edit scope
const editing = ref<Client | null>(null)
const editAll = ref(true)
const editSel = ref<string[]>([])
function edit(c: Client) {
  editing.value = c
  editAll.value = c.spaces.length === 0
  editSel.value = c.spaces.map(s => s.folderId)
}
async function saveScope() {
  const c = editing.value!
  const ids = editAll.value ? [] : spaces.value.filter(s => editSel.value.includes(s.folderId)).map(s => s.id)
  if (!editAll.value && !ids.length) return
  await act(() => api('PATCH', '/agents/' + c.id, { spaces: ids }), t('已保存'))
  editing.value = null
  load()
}

// add agent
const adding = ref(false)
const addName = ref('')
const addLevel = ref<'read' | 'manage'>('read')
const addAll = ref(true)
const addSel = ref<string[]>([])
const created = ref<Created | null>(null)
const tool = ref('claudeCode')
const tools = computed(() => [
  { k: 'claudeCode', n: 'Claude Code', d: t('在终端执行：') },
  { k: 'claudeDesktop', n: 'Claude Desktop', d: t('加入 claude_desktop_config.json（设置 → 开发者 → 编辑配置），然后重启 Claude Desktop：') },
  { k: 'cursor', n: 'Cursor', d: t('加入 ~/.cursor/mcp.json（或项目中的 .cursor/mcp.json）：') },
  { k: 'codex', n: 'Codex', d: t('加入 ~/.codex/config.toml：') },
])
function startAdd() {
  adding.value = true; created.value = null; addName.value = ''; addLevel.value = 'read'; addAll.value = true; addSel.value = []; tool.value = 'claudeCode'
}
async function create() {
  const ids = addAll.value ? [] : addSel.value
  if (!addName.value.trim() || (!addAll.value && !ids.length)) return
  const r = await act(() => api<Created>('POST', '/agents', { name: addName.value.trim(), level: addLevel.value, spaces: ids }))
  if (r) { created.value = r; load() }
}
</script>

<template>
  <div class="agents">
    <div class="between head">
      <div><b>{{ t('智能体') }}</b>
        <div class="small muted">{{ t('每个智能体可以有自己的权限和可见空间。没有单独设置的智能体使用上面的默认权限。') }}</div></div>
      <button class="btn" @click="startAdd">{{ t('添加智能体') }}</button>
    </div>
    <div v-if="!list.clients.length" class="small faint empty">{{ t('还没有智能体连接过这台电脑') }}</div>
    <div v-for="c in list.clients" :key="c.id" class="row">
      <div class="grow">
        <b>{{ c.name }}</b> <span v-if="c.byToken" class="badge blue">{{ t('令牌') }}</span>
        <div class="small muted">{{ t('范围：{scope}', { scope: scopeText(c) }) }} · {{ t('上次使用：{when}', { when: ago(c.lastSeen) }) }}<span v-if="c.client"> · <span class="mono">{{ c.client }}</span></span></div>
      </div>
      <select class="input sel" :value="c.level" @change="setLevel(c, ($event.target as HTMLSelectElement).value)">
        <option value="">{{ t('默认（{level}）', { level: levelName(list.defaultLevel) }) }}</option>
        <option value="off">{{ t('关闭') }}</option>
        <option value="read">{{ t('只读') }}</option>
        <option value="manage">{{ t('可管理') }}</option>
      </select>
      <button class="btn sm" @click="edit(c)">{{ t('范围') }}</button>
      <button class="btn sm danger" @click="revoke(c)">{{ c.byToken ? t('撤销') : t('关闭') }}</button>
    </div>

    <Modal v-if="editing" :title="t('「{name}」可以访问的空间', { name: editing.name })" @close="editing = null">
      <label class="chk"><input type="radio" :value="true" v-model="editAll" /> {{ t('所有空间（包括以后新建的）') }}</label>
      <label class="chk"><input type="radio" :value="false" v-model="editAll" /> {{ t('只限选中的空间') }}</label>
      <div v-if="!editAll" class="spaces">
        <label v-for="s in spaces" :key="s.id" class="chk"><input type="checkbox" :value="s.folderId" v-model="editSel" /> {{ s.name }}</label>
      </div>
      <template #footer>
        <button class="btn" @click="editing = null">{{ t('取消') }}</button>
        <button class="btn primary" :disabled="!editAll && !editSel.length" @click="saveScope">{{ t('保存') }}</button>
      </template>
    </Modal>

    <Modal v-if="adding" :title="t('添加智能体')" :width="600" @close="adding = false">
      <template v-if="!created">
        <div class="form">
          <label class="small muted">{{ t('名称') }}</label>
          <input class="input" v-model="addName" :placeholder="t('例如：笔记本上的 Claude Code')" autofocus />
          <label class="small muted">{{ t('权限') }}</label>
          <div class="seg">
            <label class="chk"><input type="radio" value="read" v-model="addLevel" /> {{ t('只读') }}</label>
            <label class="chk"><input type="radio" value="manage" v-model="addLevel" /> {{ t('可管理') }}</label>
          </div>
          <label class="small muted">{{ t('可以访问的空间') }}</label>
          <div>
            <label class="chk"><input type="radio" :value="true" v-model="addAll" /> {{ t('所有空间（包括以后新建的）') }}</label>
            <label class="chk"><input type="radio" :value="false" v-model="addAll" /> {{ t('只限选中的空间') }}</label>
            <div v-if="!addAll" class="spaces">
              <label v-for="s in spaces" :key="s.id" class="chk"><input type="checkbox" :value="s.id" v-model="addSel" /> {{ s.name }}</label>
            </div>
          </div>
        </div>
      </template>
      <template v-else>
        <p class="small">{{ t('已添加「{name}」。令牌只显示这一次，请现在复制到你的智能体工具中；以后可以在这里撤销。', { name: created.client.name }) }}</p>
        <div class="code"><span class="mono selectable grow">{{ created.token }}</span><button class="btn sm" @click="copyText(created.token)">{{ t('复制') }}</button></div>
        <div class="tabs">
          <button v-for="x in tools" :key="x.k" class="btn sm" :class="{ primary: tool === x.k }" @click="tool = x.k">{{ x.n }}</button>
        </div>
        <div class="small muted">{{ tools.find(x => x.k === tool)?.d }}</div>
        <div class="code"><pre class="mono selectable grow">{{ created.setup[tool] }}</pre><button class="btn sm" @click="copyText(created.setup[tool])">{{ t('复制') }}</button></div>
        <div class="small faint">{{ t('也可以把令牌设为环境变量 FERRYNEST_AGENT_TOKEN，或在命令后加 --token。') }}</div>
      </template>
      <template #footer>
        <template v-if="!created">
          <button class="btn" @click="adding = false">{{ t('取消') }}</button>
          <button class="btn primary" :disabled="!addName.trim() || (!addAll && !addSel.length)" @click="create">{{ t('添加') }}</button>
        </template>
        <button v-else class="btn primary" @click="adding = false">{{ t('完成') }}</button>
      </template>
    </Modal>
  </div>
</template>

<style scoped>
.agents { display: grid; gap: 4px; padding: 8px 0 12px; border-top: 1px solid var(--line); }
.head { gap: 10px; padding: 6px 0; }
.empty { padding: 4px 0 8px; }
.row { display: flex; align-items: center; gap: 8px; padding: 10px 0; border-top: 1px solid var(--line); }
.sel { width: 150px; }
.chk { display: flex; gap: 8px; align-items: center; font-size: 13px; cursor: pointer; padding: 3px 0; }
.spaces { display: grid; gap: 2px; padding: 4px 0 4px 22px; max-height: 220px; overflow: auto; }
.form { display: grid; grid-template-columns: 130px 1fr; gap: 10px 12px; align-items: start; }
.seg { display: flex; gap: 16px; }
.tabs { display: flex; gap: 6px; margin: 12px 0 6px; flex-wrap: wrap; }
.code { display: flex; gap: 8px; align-items: flex-start; background: var(--hover); border-radius: 8px; padding: 8px 10px; margin: 6px 0; }
.code pre { margin: 0; white-space: pre-wrap; word-break: break-all; }
</style>
