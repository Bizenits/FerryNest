import { reactive } from 'vue'
import { api, type AppState, type Template } from './api'
import { setLang, t } from './i18n'

export const store = reactive({
  state: null as AppState | null,
  templates: [] as Template[],
  route: { name: 'spaces', id: '' } as { name: string; id: string },
  toast: '' as string,
  toastKind: 'info' as 'info' | 'error',
  dropPaths: [] as string[],
  loadError: '',
  confirming: false, // "Add computer" already asks about the new computer
})

let toastTimer: number | undefined
export function toast(msg: string, kind: 'info' | 'error' = 'info') {
  store.toast = msg
  store.toastKind = kind
  clearTimeout(toastTimer)
  toastTimer = window.setTimeout(() => (store.toast = ''), kind === 'error' ? 4000 : 2200)
}

export async function refresh() {
  try {
    const s = await api<AppState>('GET', '/state')
    setLang(s.settings.language || s.app.lang)
    store.state = s
    store.loadError = ''
    if (s.pendingDrop && s.pendingDrop.length) {
      const d = await api<{ paths: string[] }>('GET', '/drop')
      if (d.paths?.length) store.dropPaths = d.paths
    }
  } catch (e: any) {
    store.loadError = e.message
  }
}

export function startPolling() {
  refresh()
  loadTemplates()
  // Every 1.2 s while the window is visible; when it is hidden (closed to
  // the tray, minimized) every 10 s, so a long sync costs nothing on screen.
  let busy = false, last = 0
  setInterval(async () => {
    const every = document.hidden ? 10000 : 1200
    if (busy || Date.now() - last < every - 100) return
    busy = true
    last = Date.now()
    await refresh()
    busy = false
  }, 1200)
  document.addEventListener('visibilitychange', () => { if (!document.hidden) { last = 0; refresh() } })
}

export function go(name: string, id = '') {
  store.route = { name, id }
  location.hash = id ? `#/${name}/${id}` : `#/${name}`
}

export function readHash() {
  const [, name, id] = location.hash.split('/')
  if (name) store.route = { name, id: id || '' }
}

/** run an action and show errors as toast */
export async function act<T>(fn: () => Promise<T>, ok?: string): Promise<T | undefined> {
  try {
    const r = await fn()
    if (ok) toast(ok)
    await refresh()
    return r
  } catch (e: any) {
    toast(e.message || String(e), 'error')
    return undefined
  }
}

export async function copyText(text: string) {
  try { await navigator.clipboard.writeText(text) } catch {
    const ta = document.createElement('textarea'); ta.value = text; document.body.appendChild(ta); ta.select()
    document.execCommand('copy'); ta.remove()
  }
  toast(t('已复制到剪贴板'))
}

export function loadTemplates() {
  api<Template[]>('GET', '/templates').then(x => (store.templates = x)).catch(() => {})
}

/** names of ignore templates, for "left out: …" */
export const tplNames = (ids: string[]) => ids.map(id => (id === 'git' ? t('Git 仓库') : store.templates.find(x => x.id === id)?.name || id)).join(t('、'))
