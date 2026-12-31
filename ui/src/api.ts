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
  status: 'joined' | 'invited'; mode: string; completion: number; needBytes: number; state: string
}
export interface Space {
  id: string; folderId: string; name: string; membership: 'joined' | 'invited' | 'none'; mode: string
  localPath: string; paused: boolean; state: string; progress: number; globalBytes: number; globalFiles: number
  needBytes: number; needFiles: number; localChanged: number; errors: { path: string; error: string }[]
  engineError?: string; ignore: { templates: string[]; custom: string }; versioningDays: number
  members: Member[]; createdAt: string; joining: boolean; legacyPath?: string
  rate: number; eta: number; diskFree: number; diskTotal: number; conflicts: number; moving: boolean; moveError?: string
  suggestIgnore?: string[]; suggestFiles?: number
  guard?: GuardView
  fleet?: SpaceFleet
}
/** agent guard of a space on this computer (internal/agent/guard.go) */
export interface GuardView {
  enabled: boolean; active: boolean; failed?: string; ready: boolean; held: boolean; holdSince?: string; holdCount?: number
  holdTotal?: number; holdSample?: string[]; storageBytes: number; quota: number; maxFileSize: number; files: number
  unprotected: number; unprotectedSample?: string[]; generations: number; checkpoints: number; lastPoll: string
  lastChange: string; error?: string; brake: { files: number; percent: number; min: number }
}
export interface Checkpoint {
  id: string; time: string; label?: string; origin: string; files: number; bytes: number
  added: number; modified: number; deleted: number; unprotected: number; checkpoint: boolean
}
export interface PathInfo { kind: string; label: string; addr: string; ok: boolean; rttMs: number; error?: string; best: boolean; active: boolean }
export interface Device {
  id: string; deviceId: string; name: string; platform: string; isMe: boolean; online: boolean; lastSeen: string
  connected: boolean; connection: string; address: string; version: string; autoJoin: boolean; spaces: number
  spaceIds: string[]; invited: string[]; upRate: number; downRate: number; paths: PathInfo[]; pathLabel?: string; latencyMs: number
  agent?: AgentScope
  unconfirmed?: boolean; fingerprint: string
}
/** a computer waiting for the user's confirmation (internal/agent/trust.go) */
export interface NewDevice {
  id: string; rowId: string; name: string; platform: string; fingerprint: string; agent: boolean
  spaces?: string[]; until?: string; unknown?: number; old?: boolean
}
export interface HealthItem { id: string; level: 'ok' | 'info' | 'warn' | 'error'; title: string; detail?: string; route?: string }
export interface NetInterface { name: string; kind: string; label: string; addrs: string[] }
export interface AppState {
  app: { version: string; engineVersion: string; mode: 'gui' | 'headless'; platform: string; os: string; lang: string; latest?: string; latestUrl?: string; mac?: { applicable: boolean; quarantined: boolean; signatureOk: boolean; detail?: string } }
  connected: boolean; revoked: boolean
  account: { hubUrl: string; hubName: string; username: string; isAdmin: boolean }
  me: { rowId: string; deviceId: string; name: string; autoJoin: boolean; agent?: AgentScope; unconfirmed?: boolean; fingerprint: string }
  newDevices: NewDevice[]
  hubOnline: boolean; hubError?: string
  engine: { running: boolean; error?: string }
  configError?: string
  overall: { state: string; text: string; upRate: number; downRate: number; needBytes: number; eta: number; issues: number; history: { t: number; up: number; down: number }[] }
  spaces: Space[]; devices: Device[]; pendingDrop?: string[]; pendingLink?: string
  settings: { syncRoot: string; maxSendKbps: number; maxRecvKbps: number; notifications: boolean; autostart: boolean; closeToTray: boolean; listenPort: number; mcp: 'off' | 'read' | 'manage'; language: string; trustNew: boolean; updateCheck: boolean; insecure: boolean }
  approvals: Approval[]
  health: HealthItem[]
  network: { interfaces: NetInterface[]; hubLatencyMs: number; listenPort: number }
  lan: { host: boolean; hubId?: string; port?: number; addresses?: string[]; error?: string }
  hosted: { dataDir?: string; running: boolean; port?: number; error?: string }
  setupPending: boolean
}
export interface Template { id: string; name: string; description: string; patterns: string[] }
export interface Approval {
  id: string; kind: 'permission' | 'join' | 'brake'; level?: string; reason?: string
  hubUrl?: string; hubName?: string; username?: string; createdAt: string; expiresAt: string
  // per-agent grants: who asks, which space, which scopes to offer
  agentId?: string; agentName?: string; spaceId?: string; spaceName?: string
  scopes?: ('space' | 'new' | 'all')[]; scope?: 'space' | 'new' | 'all'; narrows?: boolean
  // kind 'brake': deletions held by the agent guard
  folderId?: string; space?: string; count?: number; total?: number; sample?: string[]
}

// fleet: agent devices, write leases, held incoming changes
export interface AgentScope { label?: string; spaces: string[]; mode: string; expiresAt: string }
export interface Lease { deviceId: string; deviceName: string; holder: string; reason?: string; acquiredAt: string; expiresAt: string }
export interface SpaceFleet { lease?: Lease; leaseMine: boolean; holdUntil?: string; effectiveMode?: string; heldPaused?: boolean }
