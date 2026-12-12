import { ref } from 'vue'
import en from './locales/en.json'
import zhTW from './locales/zh-TW.json'

// Source strings are Simplified Chinese; dictionaries map them to other
// languages. Placeholders use {name}.
const dicts: Record<string, Record<string, string>> = { en, 'zh-TW': zhTW }

export const languages = [
  { code: '', name: '跟随系统 / System' },
  { code: 'zh-CN', name: '简体中文' },
  { code: 'zh-TW', name: '繁體中文' },
  { code: 'en', name: 'English' },
]

export function normalize(tag?: string | null): string {
  const t = (tag || '').toLowerCase().replace(/_/g, '-')
  if (!t) return ''
  if (t.startsWith('zh')) return /hant|-tw|-hk|-mo/.test(t) ? 'zh-TW' : 'zh-CN'
  return 'en'
}

export const lang = ref<string>(normalize(navigator.language) || 'en')

export function setLang(l: string) {
  const n = normalize(l) || normalize(navigator.language) || 'en'
  if (n !== lang.value) {
    lang.value = n
    document.documentElement.lang = n
  }
}

export function t(s: string, vars?: Record<string, unknown>): string {
  let out = lang.value === 'zh-CN' ? s : dicts[lang.value]?.[s] ?? s
  if (vars) out = out.replace(/\{(\w+)\}/g, (m, k) => (k in vars ? String(vars[k]) : m))
  return out
}

/** BCP 47 tag for number/date formatting */
export function locale(): string {
  return lang.value === 'en' ? 'en-US' : lang.value
}
