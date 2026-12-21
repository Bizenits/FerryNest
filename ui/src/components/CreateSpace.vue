<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { api } from '../api'
import { store, act, go } from '../store'
import { basename, modeLabel, modeDesc } from '../util'
import { t } from '../i18n'
import Modal from './Modal.vue'
import FolderBrowser from './FolderBrowser.vue'
import Icon from './Icon.vue'

const props = defineProps<{ initialPath: string }>()
const emit = defineEmits<{ close: [] }>()
const s = computed(() => store.state!)
const path = ref(props.initialPath)
const name = ref('')
const templates = ref<string[]>([])
const devices = ref<string[]>([])
const mode = ref('sendreceive')
const err = ref('')
const warning = ref('')
const busy = ref(false)
const advanced = ref(false)
const browsing = ref(!props.initialPath)
const others = computed(() => s.value.devices.filter(d => !d.isMe))

onMounted(() => { devices.value = others.value.map(d => d.id); if (path.value) inspect() })
watch(path, () => { if (path.value) inspect() })

async function inspect() {
  err.value = ''; warning.value = ''
  const r = await api<{ path: string; name: string; templates: string[]; warning?: string; error?: string }>('POST', '/inspect', { path: path.value })
  if (r.error) { err.value = r.error; return }
  name.value = r.name || basename(path.value)
  templates.value = r.templates
  warning.value = r.warning || ''
  browsing.value = false
}
async function pickNative() {
  try { const r = await api<{ path: string }>('POST', '/pick-folder'); if (r.path) path.value = r.path } catch { browsing.value = true }
}
function toggle(list: string[], v: string) { const i = list.indexOf(v); i >= 0 ? list.splice(i, 1) : list.push(v) }
async function create() {
  busy.value = true
  const sp = await act(() => api<{ id: string }>('POST', '/spaces', {
    path: path.value, name: name.value, templates: templates.value, devices: devices.value.length === others.value.length ? ['*'] : devices.value, mode: mode.value,
  }), t('「{name}」已开始同步', { name: name.value }))
  busy.value = false
  if (sp) { emit('close'); go('space', sp.id) }
}
const visibleTemplates = computed(() => store.templates.filter(t => templates.value.includes(t.id) || advanced.value || ['git', 'secrets', 'ml-weights'].includes(t.id)))
</script>

<template>
  <Modal :title="t('添加同步文件夹')" :width="560" @close="emit('close')">
    <FolderBrowser v-if="browsing" :start="path" @pick="p => (path = p)" />
    <template v-else>
      <div class="folder card">
        <div class="ficon"><Icon name="folder" :size="22" /></div>
        <div class="grow"><div class="ellipsis"><b>{{ basename(path) }}</b></div><div class="small muted ellipsis mono">{{ path }}</div></div>
        <button class="btn sm" @click="s.app.mode === 'gui' ? pickNative() : (browsing = true)">{{ t('更换') }}</button>
      </div>
      <div v-if="err" class="msg err">{{ err }}</div>
      <template v-else>
        <div v-if="warning" class="msg warn">{{ warning }}</div>
        <div class="field"><label>{{ t('空间名称（其它电脑上看到的名字）') }}</label><input class="input" v-model="name" /></div>
        <div class="field">
          <label>{{ t('同步到这些电脑') }}</label>
          <div v-if="others.length" class="chips">
            <span v-for="d in others" :key="d.id" class="chip" :class="{ on: devices.includes(d.id) }" @click="toggle(devices, d.id)">
              <Icon v-if="devices.includes(d.id)" name="check" :size="14" /> {{ d.name }}
            </span>
          </div>
          <div v-else class="small muted">{{ t('目前只有这台电脑。之后添加的电脑会自动同步这个空间。') }}</div>
        </div>
        <div class="field">
          <label>{{ t('不同步的内容') }} <span class="faint">{{ t('（系统垃圾文件始终排除）') }}</span></label>
          <div class="chips">
            <span v-for="t in visibleTemplates" :key="t.id" class="chip" :class="{ on: templates.includes(t.id) }" :title="t.description" @click="toggle(templates, t.id)">
              <Icon v-if="templates.includes(t.id)" name="check" :size="14" /> {{ t.name }}
            </span>
          </div>
          <div class="small muted tip" v-if="templates.length">{{ t('已根据文件夹内容自动选择，依赖和编译产物会在每台电脑上各自生成。') }}</div>
        </div>
        <a class="small" @click="advanced = !advanced">{{ advanced ? t('收起高级选项') : t('高级选项') }}</a>
        <div v-if="advanced" class="field adv">
          <label>{{ t('本机同步方式') }}</label>
          <div class="modes">
            <label v-for="m in ['sendreceive', 'sendonly', 'receiveonly']" :key="m" class="mode card" :class="{ on: mode === m }" @click="mode = m">
              <b>{{ modeLabel(m) }}</b><span class="small muted">{{ modeDesc(m) }}</span>
            </label>
          </div>
        </div>
      </template>
    </template>
    <template #footer v-if="!browsing">
      <button class="btn" @click="emit('close')">{{ t('取消') }}</button>
      <button class="btn primary" :disabled="busy || !!err || !path" @click="create">{{ busy ? t('正在创建…') : t('开始同步') }}</button>
    </template>
  </Modal>
</template>

<style scoped>
.folder { display: flex; align-items: center; gap: 12px; padding: 12px; box-shadow: none; margin-bottom: 16px; }
.ficon { width: 40px; height: 40px; border-radius: 10px; background: var(--primary-weak); color: var(--primary); display: grid; place-items: center; flex: none; }
.chips { display: flex; flex-wrap: wrap; gap: 8px; }
.tip { margin-top: 8px; }
.msg { padding: 10px 12px; border-radius: 10px; margin-bottom: 14px; }
.msg.err { background: var(--danger-weak); color: var(--danger); }
.msg.warn { background: var(--warn-weak); color: var(--warn); }
.adv { margin-top: 12px; }
.modes { display: grid; gap: 8px; }
.mode { display: grid; padding: 10px 12px; cursor: pointer; box-shadow: none; }
.mode.on { border-color: var(--primary); background: var(--primary-weak); }
</style>
