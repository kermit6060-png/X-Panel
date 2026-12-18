import { get, post } from '@/utils/request'
import { useAuthStore } from '@/store'
import type { IndexItem } from './localSearch'

export interface SmartIndex { etag: string, groups: Array<{ id: number, title: string }>, items: IndexItem[], aliases: Record<string, string[]> }
export interface SiteRef { id: number, title: string, url: string, description: string, groupId: number, groupName: string }
export interface InspectResult {
  url: string
  duplicate: SiteRef | null
  title: string
  description: string
  reachable: boolean
  suggestions: Array<{ groupId: number, title: string, score: number, why: string }>
}
export interface InboxEntry { kind: 'dead' | 'desc' | 'dup' | 'stale', itemId: number, title: string, url: string, groupName: string, detail?: any, keepId?: number }
export interface Inbox { entries: InboxEntry[], progress: { linksChecked: number, linksTotal: number, lastRunAt: number | null } }
export interface TrashEntry { itemId: number, title: string, url: string, reason: string, deletedAt: number }

const CACHE_KEY = 'xpanel-smart-index'

function apiBase() {
  return (import.meta.env.VITE_GLOB_API_URL || '/api').replace(/\/$/, '')
}

/** 索引：先给缓存（瞬开），再用 ETag 静默校验；变了才重下。 */
export async function loadIndex(onFresh?: (idx: SmartIndex) => void): Promise<SmartIndex | null> {
  let cached: SmartIndex | null = null
  try {
    cached = JSON.parse(localStorage.getItem(CACHE_KEY) || 'null')
  }
  catch {}
  const refresh = (async () => {
    try {
      const token = useAuthStore().token
      const resp = await fetch(`${apiBase()}/panel/smart/index`, {
        headers: { ...(token ? { Authorization: `Bearer ${token}`, token } : {}), ...(cached?.etag ? { 'If-None-Match': cached.etag } : {}) },
      })
      if (resp.status === 304)
        return cached
      const j: any = await resp.json()
      if (j?.code !== 0)
        return cached
      localStorage.setItem(CACHE_KEY, JSON.stringify(j.data))
      onFresh?.(j.data)
      return j.data as SmartIndex
    }
    catch {
      return cached
    }
  })()
  return cached ?? refresh
}

export function invalidateIndex() {
  localStorage.removeItem(CACHE_KEY)
}

export function smartSemantic(q: string) {
  return get<Array<{ id: number, score: number, match: string }>>({ url: '/panel/smart/semantic', data: { q } })
}
export function smartInspect(url: string) {
  return post<InspectResult>({ url: '/panel/smart/inspect', data: { url } })
}
export function smartSuggest() {
  const d = new Date()
  return get<Array<SiteRef & { score: number }>>({ url: '/panel/smart/suggest', data: { hour: d.getHours(), weekend: d.getDay() === 0 || d.getDay() === 6 ? 1 : 0 } })
}
export function smartInbox() {
  return get<Inbox>({ url: '/panel/smart/inbox' })
}
export function smartApply(actions: Array<{ kind: InboxEntry['kind'], itemId: number, description?: string }>) {
  return post<Array<{ kind: string, itemId: number, ok: boolean, error?: string }>>({ url: '/panel/smart/inbox/apply', data: { actions } })
}
export function smartDismiss(items: Array<{ kind: string, itemId: number }>) {
  return post<{ dismissed: number }>({ url: '/panel/smart/inbox/dismiss', data: { items } })
}
export function smartRunHousekeeper() {
  return post<{ checked: number, dead: number, described: number, roundDone: boolean }>({ url: '/panel/smart/housekeeper/run' })
}
export function smartTrash() {
  return get<TrashEntry[]>({ url: '/panel/smart/trash' })
}
export function smartRestore(ids: number[]) {
  return post<{ restored: number }>({ url: '/panel/smart/trash/restore', data: { ids } })
}
/** 回收站彻底删除（v3.4）：仅管理员；confirm 必须为 true（界面二次确认后才发） */
export function smartPurge(ids: number[]) {
  return post<{ purged: number }>({ url: '/panel/smart/trash/purge', data: { ids, confirm: true } })
}

/** 点击统计：在面板图标的点击处理里调用一次即可。用 sendBeacon，不阻塞跳转。 */
export function trackClick(itemId: number) {
  if (!itemId || !useAuthStore().token)
    return
  const d = new Date()
  const body = JSON.stringify({ itemId, hour: d.getHours(), weekend: d.getDay() === 0 || d.getDay() === 6 })
  const token = useAuthStore().token
  // sendBeacon 带不了自定义头，这里用 keepalive fetch
  fetch(`${apiBase()}/panel/smart/click`, {
    method: 'POST',
    keepalive: true,
    headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${token}`, token: token ?? '' },
    body,
  }).catch(() => {})
}
