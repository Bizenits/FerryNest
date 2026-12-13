export class ApiError extends Error {}

import { lang, t } from './i18n'

export async function api<T = any>(method: string, path: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = { 'Accept-Language': lang.value }
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  const r = await fetch('/api' + path, {
    method,
    headers,
    body: body !== undefined ? JSON.stringify(body) : undefined,
  })
  const j = await r.json().catch(() => ({}))
  if (!r.ok) throw new ApiError(j.error || t('请求失败 ({code})', { code: r.status }))
  return j as T
}

export interface Member {
  deviceRowId: string; name: string; isMe: boolean; online: boolean; connected: boolean
  status: 'joined' | 'invited'; mode: string; completion: number; state: string
}
export interface Space {
  id: string; folderId: string; name: string; membership: 'joined' | 'invited' | 'none'; mode: string
  localPath: string; paused: boolean; state: string; progress: number; globalBytes: number; globalFiles: number
  needBytes: number; needFiles: number; localChanged: number; errors: { path: string; error: string }[]
  engineError?: string; ignore: { templates: string[]; custom: string }; versioningDays: number
  members: Member[]; createdAt: string; joining: boolean; legacyPath?: string
}
export interface Device {
  id: string; deviceId: string; name: string; platform: string; isMe: boolean; online: boolean; lastSeen: string
  connected: boolean; connection: string; address: string; version: string; autoJoin: boolean; spaces: number
}
export interface AppState {
  app: { version: string; engineVersion: string; mode: 'gui' | 'headless'; platform: string; os: string; lang: string }
  connected: boolean; revoked: boolean
  account: { hubUrl: string; hubName: string; username: string; isAdmin: boolean }
  me: { rowId: string; deviceId: string; name: string; autoJoin: boolean }
  hubOnline: boolean; hubError?: string
  engine: { running: boolean; error?: string }
  configError?: string
  overall: { state: string; text: string; upRate: number; downRate: number; needBytes: number }
  spaces: Space[]; devices: Device[]; pendingDrop?: string[]; pendingLink?: string
  settings: { syncRoot: string; maxSendKbps: number; maxRecvKbps: number; notifications: boolean; autostart: boolean; closeToTray: boolean; listenPort: number; mcp: 'off' | 'read' | 'manage'; language: string }
  approvals: Approval[]
}
export interface Template { id: string; name: string; description: string; patterns: string[] }
export interface Approval {
  id: string; kind: 'permission' | 'join'; level?: string; reason?: string
  hubUrl?: string; hubName?: string; username?: string; createdAt: string; expiresAt: string
}
