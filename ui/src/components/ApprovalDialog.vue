<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { api, type Approval } from '../api'
import { act } from '../store'
import { t } from '../i18n'
import Icon from './Icon.vue'

const props = defineProps<{ approval: Approval }>()
const grantManage = ref(true)
const busy = ref(false)
const now = ref(Date.now())
let timer: number | undefined
onMounted(() => (timer = window.setInterval(() => (now.value = Date.now()), 1000)))
onUnmounted(() => clearInterval(timer))
const left = computed(() => Math.max(0, Math.round((new Date(props.approval.expiresAt).getTime() - now.value) / 1000)))

async function answer(approve: boolean) {
  busy.value = true
  await act(() => api('POST', '/approvals/' + props.approval.id, { approve, grantManage: grantManage.value }),
    approve ? t('已允许') : t('已拒绝'))
  busy.value = false
}
</script>

<template>
  <div class="mask">
    <div class="dlg card">
      <div class="ic"><Icon :name="approval.kind === 'join' ? 'link' : 'settings'" :size="26" /></div>
      <template v-if="approval.kind === 'join'">
        <h2>{{ t('智能体请求把这台电脑加入同步') }}</h2>
        <div class="kv">
          <span class="muted">{{ t('服务器') }}</span><b>{{ approval.hubName }}</b>
          <span class="muted">{{ t('地址') }}</span><span class="mono">{{ approval.hubUrl }}</span>
          <span class="muted">{{ t('账号') }}</span><b>{{ approval.username }}</b>
        </div>
        <p class="small muted">{{ t('允许后，这台电脑会加入该账号，并自动同步账号中的空间。请确认这是你自己的服务器和账号。') }}</p>
        <label class="chk"><input type="checkbox" v-model="grantManage" /> {{ t('同时允许智能体管理这台电脑的同步（可在设置中修改）') }}</label>
      </template>
      <template v-else>
        <h2>{{ approval.level === 'manage' ? t('智能体请求管理同步') : t('智能体请求查看同步状态') }}</h2>
        <p class="reason">{{ approval.reason }}</p>
        <p class="small muted">{{ approval.level === 'manage'
          ? t('允许后，智能体可以新建空间、暂停、恢复历史版本、处理冲突，但不能删除文件、移除设备或修改账号。每次操作都会记录在文件动态中。')
          : t('允许后，智能体可以查看同步状态、空间和历史版本，不能做任何修改。') }}</p>
      </template>
      <div class="btns">
        <span class="small faint grow">{{ t('{n} 秒后自动拒绝', { n: left }) }}</span>
        <button class="btn" :disabled="busy" @click="answer(false)">{{ t('拒绝') }}</button>
        <button class="btn primary" :disabled="busy" @click="answer(true)" autofocus>{{ t('允许') }}</button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.mask { position: fixed; inset: 0; background: rgba(15, 20, 30, .45); display: grid; place-items: center; z-index: 90; padding: 20px; }
.dlg { width: min(460px, 94vw); padding: 24px; display: grid; gap: 12px; }
.ic { width: 48px; height: 48px; border-radius: 14px; background: var(--primary-weak); color: var(--primary); display: grid; place-items: center; }
h2 { font-size: 17px; margin: 0; }
.kv { display: grid; grid-template-columns: auto 1fr; gap: 6px 14px; background: var(--hover); border-radius: 10px; padding: 12px 14px; word-break: break-all; }
.reason { background: var(--hover); border-radius: 10px; padding: 10px 14px; margin: 0; }
.chk { display: flex; gap: 8px; align-items: flex-start; font-size: 13px; cursor: pointer; }
.btns { display: flex; align-items: center; gap: 10px; margin-top: 4px; }
p { margin: 0; }
</style>
