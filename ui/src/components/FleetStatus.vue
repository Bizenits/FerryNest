<script setup lang="ts">
// Write lease and held incoming changes of one space (see internal/agent/fleet.go).
import { computed } from 'vue'
import { api, type Space } from '../api'
import { act } from '../store'
import { time, modeLabel } from '../util'
import Icon from './Icon.vue'
import { t } from '../i18n'

const props = defineProps<{ space: Space; compact?: boolean }>()
const f = computed(() => props.space.fleet)
const lease = computed(() => f.value?.lease)
const who = computed(() => lease.value ? (lease.value.holder ? lease.value.holder + ' @ ' + lease.value.deviceName : lease.value.deviceName) : '')

async function breakLease() {
  if (!confirm(t('解除「{who}」对「{name}」的写入租约？\n对方的智能体可能正在修改文件；解除后所有电脑恢复双向同步，同时修改的文件会产生冲突副本。', { who: who.value, name: props.space.name }))) return
  await act(() => api('POST', `/spaces/${props.space.id}/lease/break`), t('租约已解除'))
}
const release = () => act(() => api('DELETE', `/spaces/${props.space.id}/lease`), t('租约已释放'))
const releaseHold = () => act(() => api('DELETE', `/spaces/${props.space.id}/hold`), t('已恢复接收远程改动'))
</script>

<template>
  <template v-if="compact">
    <span v-if="lease" class="badge" :class="f!.leaseMine ? 'blue' : 'warn'" :title="who"><Icon name="key" :size="12" /> {{ f!.leaseMine ? t('本机持有租约') : t('租约：{who}', { who: lease.deviceName }) }}</span>
    <span v-if="f?.holdUntil" class="badge blue"><Icon name="pause" :size="12" /> {{ t('暂缓接收') }}</span>
  </template>
  <template v-else>
    <div v-if="lease" class="msg between" :class="f!.leaseMine ? 'info' : 'warn'">
      <span><Icon name="key" :size="14" />
        <template v-if="f!.leaseMine">{{ t('本机持有写入租约，到 {time} 为止；其它电脑暂时只接收改动。', { time: time(lease.expiresAt) }) }}</template>
        <template v-else>{{ t('「{who}」持有写入租约，到 {time} 为止；本机暂时只接收改动（{mode}）。', { who: who, time: time(lease.expiresAt), mode: modeLabel('receiveonly') }) }}</template>
        <span v-if="lease.reason" class="muted"> · {{ lease.reason }}</span>
      </span>
      <button v-if="f!.leaseMine" class="btn sm" @click="release">{{ t('释放租约') }}</button>
      <button v-else class="btn sm danger" @click="breakLease">{{ t('解除租约') }}</button>
    </div>
    <div v-if="f?.holdUntil" class="msg info between">
      <span><Icon name="pause" :size="14" /> {{ f.heldPaused ? t('智能体暂缓了远程改动，到 {time} 为止；此空间在本机暂停。', { time: time(f.holdUntil) }) : t('智能体暂缓了远程改动，到 {time} 为止；本机的修改仍会发出。', { time: time(f.holdUntil) }) }}</span>
      <button class="btn sm" @click="releaseHold">{{ t('立即恢复') }}</button>
    </div>
  </template>
</template>
