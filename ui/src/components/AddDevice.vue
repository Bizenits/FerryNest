<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { api } from '../api'
import { copyText } from '../store'
import Modal from './Modal.vue'
import Icon from './Icon.vue'
import { t } from '../i18n'

const emit = defineEmits<{ close: [] }>()
const link = ref('')
const err = ref('')
onMounted(async () => {
  try { link.value = (await api<{ url: string }>('POST', '/link')).url } catch (e: any) { err.value = e.message }
})
</script>
<template>
  <Modal :title="t('添加电脑')" @close="emit('close')">
    <p class="muted" style="margin-top:0">{{ t('在新电脑上打开下面这个链接即可，7 天内有效。') }}</p>
    <div v-if="err" style="color:var(--danger)">{{ err }}</div>
    <div v-else class="link">
      <span class="mono selectable grow">{{ link || t('正在生成…') }}</span>
      <button class="btn primary sm" :disabled="!link" @click="copyText(link)"><Icon name="copy" :size="14" /> {{ t('复制') }}</button>
    </div>
    <ol class="steps">
      <li><b>{{ t('在新电脑上打开链接') }}</b>{{ t('：没装 FoldFerry 的话，网页会按系统给出下载按钮。') }}</li>
      <li><b>{{ t('安装并打开 FoldFerry') }}</b>{{ t('：它会自动识别剪贴板里的链接，点一下「连接」。') }}</li>
      <li><b>{{ t('完成') }}</b>{{ t('：你所有的同步空间会自动出现在新电脑上并开始同步。') }}</li>
    </ol>
    <template #footer><button class="btn" @click="emit('close')">{{ t('完成') }}</button></template>
  </Modal>
</template>
<style scoped>
.link { display: flex; align-items: center; gap: 10px; background: var(--primary-weak); border-radius: 12px; padding: 12px 14px; word-break: break-all; }
.steps { padding-left: 20px; margin: 18px 0 4px; display: grid; gap: 8px; color: var(--muted); }
.steps b { color: var(--text); }
</style>
