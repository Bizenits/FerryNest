import { t, locale } from './i18n'

export function bytes(n: number): string {
  if (!n || n < 0) return '0 B'
  const u = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  while (n >= 1024 && i < u.length - 1) { n /= 1024; i++ }
  return (i === 0 ? n.toFixed(0) : n.toFixed(n < 10 ? 1 : 0)) + ' ' + u[i]
}
export function rate(n: number): string { return n > 0 ? bytes(n) + '/s' : '0 B/s' }
export function num(n: number): string { return (n || 0).toLocaleString(locale()) }
export function ago(ts: string | number | Date): string {
  const d = new Date(ts).getTime()
  if (!d || d < 1e12) return t('从未')
  const s = (Date.now() - d) / 1000
  if (s < 60) return t('刚刚')
  if (s < 3600) return t('{n} 分钟前', { n: Math.floor(s / 60) })
  if (s < 86400) return t('{n} 小时前', { n: Math.floor(s / 3600) })
  if (s < 86400 * 30) return t('{n} 天前', { n: Math.floor(s / 86400) })
  return new Date(ts).toLocaleDateString(locale())
}
export function time(ts: string): string {
  const d = new Date(ts)
  const hm = d.toLocaleTimeString(locale(), { hour: '2-digit', minute: '2-digit' })
  if (d.toDateString() === new Date().toDateString()) return t('今天 {time}', { time: hm })
  return d.toLocaleDateString(locale(), { month: 'numeric', day: 'numeric' }) + ' ' + hm
}
export function stateLabel(s: string): string {
  const m: Record<string, string> = {
    synced: '已同步', syncing: '正在同步', scanning: '正在检查文件', paused: '已暂停', error: '出现问题',
    waiting: '等待其它设备上线', starting: '正在准备', notHere: '未在本机同步',
  }
  return m[s] ? t(m[s]) : s
}
export function modeLabel(m: string): string {
  return t(({ sendreceive: '双向同步', sendonly: '仅上传', receiveonly: '仅下载' } as Record<string, string>)[m] || m)
}
export function modeDesc(m: string): string {
  return t(({
    sendreceive: '本机与其它设备的修改互相同步（推荐）',
    sendonly: '本机作为源头，只把修改发出去；其它设备的修改不会影响本机',
    receiveonly: '本机只接收，作为镜像或备份；本机的修改不会传出去',
  } as Record<string, string>)[m] || m)
}
export function connLabel(c: string): string {
  return t(({ lan: '局域网直连', wan: '公网直连', relay: '中继转发' } as Record<string, string>)[c] || '直连')
}
export function basename(p: string): string { return p.split(/[\\/]/).filter(Boolean).pop() || p }
export function shortPath(p: string): string {
  return p.replace(/^\/(Users|home)\/[^/]+/, '~').replace(/^[A-Z]:\\Users\\[^\\]+/i, '~')
}
export function duration(sec: number): string {
  if (sec < 0) return ''
  if (sec < 60) return t('不到 1 分钟')
  if (sec < 3600) return t('约 {n} 分钟', { n: Math.ceil(sec / 60) })
  const h = Math.floor(sec / 3600), m = Math.round((sec % 3600) / 60)
  return m ? t('约 {h} 小时 {m} 分钟', { h, m }) : t('约 {h} 小时', { h })
}
export function kindLabel(kind: string): string {
  return t(({ lan: '局域网', vpn: '虚拟组网', wan: '公网', proxy: '代理', virtual: '虚拟网卡' } as Record<string, string>)[kind] || kind)
}
export function ms(v: number): string { return v < 10 ? v.toFixed(1) + ' ms' : Math.round(v) + ' ms' }
