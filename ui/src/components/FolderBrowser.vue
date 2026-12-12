<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { api } from '../api'
import Icon from './Icon.vue'
import { t } from '../i18n'

interface Listing { path: string; parent: string; entries: { name: string; path: string }[]; places: { name: string; path: string }[] }
const props = defineProps<{ start?: string }>()
const emit = defineEmits<{ pick: [path: string] }>()
const l = ref<Listing | null>(null)
const err = ref('')
const manual = ref('')
async function load(p: string) {
  try { l.value = await api<Listing>('GET', '/fs?path=' + encodeURIComponent(p)); err.value = ''; manual.value = l.value.path } catch (e: any) { err.value = e.message }
}
onMounted(() => load(props.start || ''))
</script>
<template>
  <div class="fb">
    <div class="places">
      <button v-for="p in l?.places" :key="p.path" class="chip" :class="{ on: l?.path === p.path }" @click="load(p.path)">{{ p.name }}</button>
    </div>
    <form class="row" @submit.prevent="load(manual)"><input class="input mono" v-model="manual" spellcheck="false" /><button class="btn">{{ t('前往') }}</button></form>
    <div class="box card">
      <div v-if="l?.parent" class="d" @click="load(l!.parent)"><Icon name="back" :size="16" /> {{ t('上一级') }}</div>
      <div v-for="e in l?.entries" :key="e.path" class="d" @dblclick="load(e.path)" @click="load(e.path)"><Icon name="folder" :size="16" /> {{ e.name }}</div>
      <div v-if="l && !l.entries.length" class="small muted pad">{{ t('（没有子文件夹）') }}</div>
    </div>
    <div v-if="err" class="small" style="color:var(--danger)">{{ err }}</div>
    <div class="between"><span class="small muted ellipsis">{{ t('当前：{path}', { path: l?.path }) }}</span><button class="btn primary" :disabled="!l" @click="emit('pick', l!.path)">{{ t('选择这个文件夹') }}</button></div>
  </div>
</template>
<style scoped>
.fb { display: grid; gap: 10px; }
.places { display: flex; flex-wrap: wrap; gap: 6px; }
.box { max-height: 260px; overflow: auto; box-shadow: none; padding: 4px; }
.d { display: flex; align-items: center; gap: 8px; padding: 7px 10px; border-radius: 8px; cursor: pointer; }
.d:hover { background: var(--hover); }
.pad { padding: 10px; }
</style>
