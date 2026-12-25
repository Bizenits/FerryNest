<script setup lang="ts">
// A computer wants to join the account (internal/agent/trust.go). Nothing
// is synced with it until the user says that it is theirs.
import { computed, ref } from 'vue'
import { api, type NewDevice } from '../api'
import { act } from '../store'
import { t } from '../i18n'
import { time } from '../util'
import Icon from './Icon.vue'

const props = defineProps<{ devices: NewDevice[]; pick?: string }>()
const emit = defineEmits<{ close: [] }>()
const later = ref<string[]>([])
const busy = ref(false)
const d = computed(() => props.devices.find(x => props.pick ? x.rowId === props.pick : !later.value.includes(x.rowId)))

async function answer(mine: boolean) {
  const x = d.value
  if (!x) return
  if (!mine && !confirm(t('移除「{name}」？\n它会从你的账号中移除，不会收到任何文件。', { name: x.name }))) return
  if (mine && x.unknown && !confirm(t('这台电脑还信任了你不认识的电脑。除非你确定知道原因，否则请不要继续。\n仍然允许吗？'))) return
  busy.value = true
  await act(() => mine ? api('POST', '/new-devices/' + x.id + '/confirm') : api('DELETE', '/devices/' + x.rowId),
    mine ? t('已允许「{name}」，开始同步', { name: x.name }) : t('已移除'))
  busy.value = false
  emit('close')
}
function notNow() {
  if (d.value) later.value.push(d.value.rowId)
  emit('close')
}
</script>

<template>
  <div v-if="d" class="mask">
    <div class="dlg card">
      <div class="ic" :class="{ bad: d.unknown }"><Icon :name="d.unknown ? 'alert' : 'laptop'" :size="26" /></div>
      <h2>{{ d.agent ? t('这台智能体设备是你添加的吗？') : t('这是你的电脑吗？') }}</h2>
      <p>{{ d.agent ? t('「{name}」用智能体设备链接加入了你的账号，等待你确认后才能同步文件。', { name: d.name }) : t('「{name}」加入了你的账号，等待你确认后才能同步文件。', { name: d.name }) }}</p>
      <div class="kv">
        <span class="muted">{{ t('名称') }}</span><b>{{ d.name }}</b>
        <span class="muted">{{ t('系统') }}</span><span>{{ d.platform || t('未知系统') }}</span>
        <span class="muted">{{ t('识别码') }}</span><b class="mono">{{ d.fingerprint }}</b>
        <template v-if="d.agent">
          <span class="muted">{{ t('空间') }}</span><span>{{ (d.spaces || []).join('、') || t('无') }}</span>
          <span class="muted">{{ t('有效期') }}</span><span>{{ d.until ? t('{time} 自动移除', { time: time(d.until) }) : '' }}</span>
        </template>
      </div>
      <p v-if="d.unknown" class="warn small">{{ t('注意：这台电脑加入时，服务器还让它信任了 {n} 台这里不认识的电脑。这可能说明服务器被别人控制了，建议先移除它并检查服务器。', { n: d.unknown }) }}</p>
      <p class="small muted">{{ t('新电脑的「我的设备」页面上会显示同样的识别码，一致才是同一台。确认一次即可，你的其它电脑会自动接受。') }}<template v-if="d.old">{{ t('那台电脑的 FerryNest 版本较旧，不会显示识别码，建议更新。') }}</template></p>
      <div class="btns">
        <a class="small grow" @click="notNow">{{ t('稍后决定') }}</a>
        <button class="btn danger" :disabled="busy" @click="answer(false)">{{ t('不是，移除它') }}</button>
        <button class="btn primary" :disabled="busy" @click="answer(true)">{{ d.unknown ? t('仍然允许') : t('是我的电脑') }}</button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.mask { position: fixed; inset: 0; background: rgba(15, 20, 30, .45); display: grid; place-items: center; z-index: 90; padding: 20px; }
.dlg { width: min(480px, 94vw); padding: 24px; display: grid; gap: 12px; }
.ic { width: 48px; height: 48px; border-radius: 14px; background: var(--primary-weak); color: var(--primary); display: grid; place-items: center; }
.ic.bad { background: var(--warn-weak); color: var(--warn); }
h2 { font-size: 17px; margin: 0; }
p { margin: 0; }
.kv { display: grid; grid-template-columns: auto 1fr; gap: 6px 14px; background: var(--hover); border-radius: 10px; padding: 12px 14px; word-break: break-all; }
.warn { color: var(--warn); }
.btns { display: flex; align-items: center; gap: 10px; margin-top: 4px; }
</style>
