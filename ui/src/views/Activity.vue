<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { api } from '../api'
import { time } from '../util'
import Icon from '../components/Icon.vue'
import { t } from '../i18n'

const items = ref<any[]>([])
let timer: number | undefined
async function load() { try { items.value = await api('GET', '/activity') } catch {} }
onMounted(() => { load(); timer = window.setInterval(load, 3000) })
onUnmounted(() => clearInterval(timer))
const label = (a: any) => t(a.dir === 'agent' ? '智能体操作' : a.action === 'delete' ? (a.dir === 'up' ? '本机删除' : '已删除') : a.dir === 'up' ? '本机修改，已发送' : '已从其它电脑接收')
</script>
<template>
  <h1>{{ t('文件动态') }}</h1>
  <p class="muted sub">{{ t('最近在这台电脑上传入和传出的文件') }}</p>
  <div class="card list">
    <div v-for="(a, i) in items" :key="i" class="item">
      <div class="ic" :class="a.dir"><Icon :name="a.dir === 'agent' ? 'settings' : a.dir === 'up' ? 'up' : 'down'" :size="16" /></div>
      <div class="grow">
        <div class="mono ellipsis">{{ a.path }}</div>
        <div class="small muted">{{ a.dir === 'agent' ? (a.agent ? a.agent + ' · ' : '') + (a.space ? a.space + ' · ' : '') + label(a) : (a.space || a.folderId) + ' · ' + label(a) }}<span v-if="a.error" style="color:var(--danger)"> · {{ t('失败：{err}', { err: a.error }) }}</span></div>
      </div>
      <span class="small muted">{{ time(a.time) }}</span>
    </div>
    <div v-if="!items.length" class="empty">{{ t('暂时没有文件变动。') }}<br /><span class="small">{{ t('修改同步空间里的文件后，这里会实时显示。') }}</span></div>
  </div>
</template>
<style scoped>
.sub { margin: 4px 0 20px; }
.ic { width: 30px; height: 30px; border-radius: 8px; display: grid; place-items: center; flex: none; }
.ic.up { background: var(--primary-weak); color: var(--primary); }
.ic.down { background: var(--ok-weak); color: var(--ok); }
.ic.agent { background: var(--warn-weak); color: var(--warn); }
</style>
