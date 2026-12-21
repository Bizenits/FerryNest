<script setup lang="ts">
// Scoped link for an agent device (sandbox, container, CI runner).
import { computed, ref } from 'vue'
import { api } from '../api'
import { store, copyText, refresh } from '../store'
import Modal from './Modal.vue'
import Icon from './Icon.vue'
import { t } from '../i18n'

const emit = defineEmits<{ close: [] }>()
const s = computed(() => store.state!)
const chosen = ref<string[]>([])
const mode = ref('receiveonly')
const ttl = ref('24h')
const maxUses = ref(1)
const label = ref('')
const err = ref('')
const busy = ref(false)
const res = ref<{ url: string; command: string; expiresAt: string; spaceNames: string[] } | null>(null)
const ttls = computed(() => [['1h', t('1 小时')], ['8h', t('8 小时')], ['24h', t('1 天')], ['7d', t('7 天')], ['30d', t('30 天')]])

function toggle(id: string) { const i = chosen.value.indexOf(id); i >= 0 ? chosen.value.splice(i, 1) : chosen.value.push(id) }
async function create() {
  err.value = ''
  if (!chosen.value.length) { err.value = t('请至少选择一个空间'); return }
  busy.value = true
  try {
    res.value = await api('POST', '/agent-links', { spaces: chosen.value, mode: mode.value, ttl: ttl.value, maxUses: Number(maxUses.value) || 1, label: label.value })
    refresh()
  } catch (e: any) { err.value = e.message } finally { busy.value = false }
}
</script>
<template>
  <Modal :title="t('智能体设备链接')" :width="560" @close="emit('close')">
    <div v-if="err" class="msg err">{{ err }}</div>
    <template v-if="!res">
      <p class="small muted">{{ t('给沙箱、容器、CI 或服务器上的智能体使用：用这个链接加入的设备只同步选中的空间，到期后自动移除，不能被加入其它空间。') }}</p>
      <label class="lbl">{{ t('允许同步的空间') }}</label>
      <div class="spaces">
        <label v-for="x in s.spaces" :key="x.id" class="row chk"><input type="checkbox" :checked="chosen.includes(x.id)" @change="toggle(x.id)" /> {{ x.name }}</label>
      </div>
      <label class="lbl">{{ t('同步方式') }}</label>
      <select class="input" v-model="mode">
        <option value="receiveonly">{{ t('仅下载（推荐）：智能体的修改不会同步出去') }}</option>
        <option value="sendreceive">{{ t('双向：智能体的修改会同步到你的电脑') }}</option>
      </select>
      <div class="two">
        <div><label class="lbl">{{ t('设备有效期') }}</label>
          <select class="input" v-model="ttl"><option v-for="x in ttls" :key="x[0]" :value="x[0]">{{ x[1] }}</option></select></div>
        <div><label class="lbl">{{ t('可加入的设备数') }}</label><input class="input" type="number" min="1" max="100" v-model="maxUses" /></div>
      </div>
      <label class="lbl">{{ t('备注（可选），例如：ci') }}</label>
      <input class="input" v-model="label" maxlength="40" />
    </template>
    <template v-else>
      <p>{{ t('在智能体所在的机器上运行（无需确认，链接 24 小时内可用）：') }}</p>
      <div class="link"><span class="mono selectable grow small">{{ res.command }}</span><button class="btn sm" @click="copyText(res.command)"><Icon name="copy" :size="14" /> {{ t('复制') }}</button></div>
      <p class="small muted">{{ t('空间：{names}', { names: res.spaceNames.join(', ') }) }}</p>
      <p class="small muted">{{ t('Docker、CI 的用法见文档 docs/12-AGENT-DEVICES.md。') }}</p>
    </template>
    <template #footer>
      <button class="btn" @click="emit('close')">{{ res ? t('完成') : t('取消') }}</button>
      <button v-if="!res" class="btn primary" :disabled="busy" @click="create">{{ t('生成链接') }}</button>
    </template>
  </Modal>
</template>
<style scoped>
.lbl { display: block; font-size: 13px; color: var(--muted); margin: 12px 0 6px; }
.spaces { display: grid; gap: 4px; max-height: 160px; overflow: auto; }
.chk { gap: 8px; cursor: pointer; }
.two { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; }
.link { display: flex; align-items: center; gap: 10px; background: var(--hover); border-radius: 10px; padding: 10px 12px; word-break: break-all; }
.input { width: 100%; }
</style>
