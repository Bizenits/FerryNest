export function bytes(n: number): string {
  if (!n || n < 0) return '0 B'
  const u = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  while (n >= 1024 && i < u.length - 1) { n /= 1024; i++ }
  return (i === 0 ? n.toFixed(0) : n.toFixed(n < 10 ? 1 : 0)) + ' ' + u[i]
}
export function rate(n: number): string { return n > 0 ? bytes(n) + '/s' : '0 B/s' }
export function num(n: number): string { return (n || 0).toLocaleString('zh-CN') }
export function ago(t: string | number | Date): string {
  const d = new Date(t).getTime()
  if (!d || d < 1e12) return '从未'
  const s = (Date.now() - d) / 1000
  if (s < 60) return '刚刚'
  if (s < 3600) return Math.floor(s / 60) + ' 分钟前'
  if (s < 86400) return Math.floor(s / 3600) + ' 小时前'
  if (s < 86400 * 30) return Math.floor(s / 86400) + ' 天前'
  return new Date(t).toLocaleDateString('zh-CN')
}
export function time(t: string): string {
  const d = new Date(t)
  const today = new Date()
  const hm = d.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' })
  if (d.toDateString() === today.toDateString()) return '今天 ' + hm
  return d.toLocaleDateString('zh-CN', { month: 'numeric', day: 'numeric' }) + ' ' + hm
}
export const stateLabel: Record<string, string> = {
  synced: '已同步', syncing: '正在同步', scanning: '正在检查文件', paused: '已暂停', error: '出现问题',
  waiting: '等待其它设备上线', starting: '正在准备', notHere: '未在本机同步',
}
export const modeLabel: Record<string, string> = {
  sendreceive: '双向同步', sendonly: '仅上传', receiveonly: '仅下载',
}
export const modeDesc: Record<string, string> = {
  sendreceive: '本机与其它设备的修改互相同步（推荐）',
  sendonly: '本机作为源头，只把修改发出去；其它设备的修改不会影响本机',
  receiveonly: '本机只接收，作为镜像或备份；本机的修改不会传出去',
}
export const connLabel: Record<string, string> = { lan: '局域网直连', wan: '公网直连', relay: '中继转发' }
export function basename(p: string): string { return p.split(/[\\/]/).filter(Boolean).pop() || p }
export function shortPath(p: string): string {
  return p.replace(/^\/(Users|home)\/[^/]+/, '~').replace(/^[A-Z]:\\Users\\[^\\]+/i, '~')
}
