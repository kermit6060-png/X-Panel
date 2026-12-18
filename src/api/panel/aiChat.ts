import { get, post } from '@/utils/request'
import { useAuthStore } from '@/store'

export type AiChangeOp = 'add' | 'delete' | 'move' | 'edit' | 'create_group' | 'batch_fill' | 'fill_icon'

export interface AiChange {
  index: number
  op: AiChangeOp
  text: string
  itemId?: number
  url?: string
  title?: string
  description?: string
  groupId?: number
  groupName?: string
  snapshot?: { title: string, url: string, description: string, gid: number, groupName: string, iconJson: string }
}

export interface AiProposal {
  id: string
  summary: string
  status: string
  changes: AiChange[]
}

export interface AiSite {
  id: number
  title: string
  url: string
  description: string
  groupId: number
  groupName: string
}

export interface AiChatResult {
  sessionId: string
  reply: string
  sites: AiSite[]
  proposal: AiProposal | null
}

export interface AiChatBrief {
  total: number
  duplicates: number
  noDescription: number
  noIcon: number
  role: number
  username: string
  groups: number
  privateGroups: number
  guest: boolean
  /** 未登录/公开模式被拒时后端返回 code:0 + anonymous:true（空数据） */
  anonymous?: boolean
}

export interface AiStreamHandlers {
  onSession?: (sessionId: string) => void
  /** heartbeat=true 是后端每 8 秒的保活心跳，不是新进度，更不是正文 */
  onProgress?: (text: string, heartbeat?: boolean) => void
  onDelta?: (text: string) => void
  onSites?: (sites: AiSite[]) => void
  onProposal?: (p: AiProposal) => void
  // v3.4.1：纠正后旧卡被服务端作废
  onProposalCancelled?: (id: string) => void
}

function apiBase() {
  return (import.meta.env.VITE_GLOB_API_URL || '/api').replace(/\/$/, '')
}

export function aiChatBrief() {
  return get<AiChatBrief>({ url: '/panel/ai/brief' })
}

export function aiChatSession(id: string) {
  return get<{ messages: Array<{ role: 'user' | 'assistant', content: string, meta?: any }> }>({ url: `/panel/ai/session/${id}` })
}

/** 对话历史（v3.4）：本人最近的会话，最新在前；访客为空 */
export interface AiSessionBrief {
  id: string
  title: string
  updatedAt: number
  count: number
}

export function aiChatSessions() {
  return get<{ sessions: AiSessionBrief[] }>({ url: '/panel/ai/sessions' })
}

export function aiDeleteSession(id: string) {
  return post<null>({ url: `/panel/ai/session/${id}/delete`, data: {} })
}

/** 服务端执行的一条结果（claim 带 execute:true，QA r4） */
export interface AiExecItem {
  index: number
  op: AiChangeOp
  ok: boolean
  error?: string
  itemId?: number
  groupId?: number
  fromGroupId?: number
}

export interface AiClaimResult {
  changes: AiChange[]
  rejected: Array<{ index: number, reason: string }>
  /** 服务端已执行的条目；没有这个字段说明后端是旧版，前端照旧自己执行 */
  executed?: AiExecItem[]
  status?: string
}

/** execute=true：添加/删除/移动/修改由服务端在一个事务里执行，前端只做新建分组、批量补描述 */
export function aiClaimProposal(id: string, indexes: number[], execute = true) {
  return post<AiClaimResult>({ url: `/panel/ai/proposal/${id}/claim`, data: { indexes, execute } })
}

/** 撤销服务端执行过的改动（删除的站原样恢复） */
export function aiUndoProposal(id: string) {
  return post<{ results: Array<{ index: number, ok: boolean, error?: string, undone?: boolean, itemId?: number }> }>({ url: `/panel/ai/proposal/${id}/undo`, data: {} })
}

export function aiReportProposal(id: string, data: { cancelled?: boolean, results?: Array<{ index: number, ok: boolean, error?: string, undone?: boolean }> }) {
  return post<null>({ url: `/panel/ai/proposal/${id}/result`, data })
}

/** 真流式：delta 逐段到达；done 给最终结果。 */
export async function aiChatStream(message: string, sessionId: string | null, h: AiStreamHandlers = {}, signal?: AbortSignal): Promise<AiChatResult> {
  const token = useAuthStore().token
  const resp = await fetch(`${apiBase()}/panel/ai/chat`, {
    method: 'POST',
    signal,
    headers: {
      'Content-Type': 'application/json',
      'Accept': 'text/event-stream',
      ...(token ? { Authorization: `Bearer ${token}`, token } : {}),
    },
    body: JSON.stringify({ message, sessionId }),
  })
  if (!resp.ok || !resp.body)
    throw new Error(`HTTP ${resp.status}`)
  if (!(resp.headers.get('content-type') || '').includes('text/event-stream')) {
    const j: any = await resp.json().catch(() => null)
    if (j?.code === 0 && j.data)
      return j.data
    throw new Error(j?.msg || 'AI 调用失败，请检查 AI 设置')
  }
  const reader = resp.body.getReader()
  const decoder = new TextDecoder()
  let buf = ''
  let result: AiChatResult | null = null
  let failure = ''
  // 按 SSE 规范解析一个事件块：忽略 `:` 开头的注释行（如 `: ping`），`event:` / `data:` 冒号后空格可有可无
  const handleChunk = (chunk: string) => {
    let event = 'message'
    const dataLines: string[] = []
    for (const line of chunk.split('\n')) {
      if (!line || line.startsWith(':'))
        continue
      const c = line.indexOf(':')
      const field = c < 0 ? line : line.slice(0, c)
      let val = c < 0 ? '' : line.slice(c + 1)
      if (val.startsWith(' '))
        val = val.slice(1)
      if (field === 'event')
        event = val.trim()
      else if (field === 'data')
        dataLines.push(val)
    }
    const raw = dataLines.join('\n')
    if (!raw)
      return
    let data: any
    try {
      data = JSON.parse(raw)
    }
    catch {
      return
    }
    switch (event) {
      case 'session': h.onSession?.(data.sessionId); break
      case 'progress': h.onProgress?.(data.text || '', Boolean(data.heartbeat)); break
      case 'delta': h.onDelta?.(data.text || ''); break
      case 'sites': h.onSites?.(data.sites || []); break
      case 'proposal': h.onProposal?.(data); break
      case 'proposal_cancelled': h.onProposalCancelled?.(data.id); break
      case 'done': result = data; break
      case 'error': failure = data.message || 'AI 调用失败'; break
    }
  }
  for (;;) {
    const { done, value } = await reader.read()
    if (done)
      break
    buf += decoder.decode(value, { stream: true }).replace(/\r/g, '')
    let idx
    while ((idx = buf.indexOf('\n\n')) >= 0) {
      const chunk = buf.slice(0, idx)
      buf = buf.slice(idx + 2)
      handleChunk(chunk)
    }
  }
  // 流结束时最后一个事件可能没有结尾空行
  buf += decoder.decode().replace(/\r/g, '')
  if (buf.trim())
    handleChunk(buf)
  if (failure)
    throw new Error(failure)
  // result 在回调里赋值，TS 的流分析看不到，这里显式放宽类型
  const final = result as AiChatResult | null
  if (!final)
    throw new Error('AI 无响应')
  return final
}
