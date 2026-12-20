import { get, post } from '@/utils/request'
import { useAuthStore } from '@/store'

export type AiChangeOp = 'add' | 'delete' | 'move' | 'edit' | 'create_group' | 'batch_fill' | 'fill_icon' | 'ignore_link'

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
  /** 补图标：服务端写进库并回读核对过的新图标（前端据此就地更新首页，不用刷新） */
  iconJson?: string
  /** 新建分组的标题 */
  title?: string
}

export interface AiClaimResult {
  changes: AiChange[]
  rejected: Array<{ index: number, reason: string }>
  /** 服务端已执行的条目；没有这个字段说明后端是旧版，前端照旧自己执行 */
  executed?: AiExecItem[]
  status?: string
}

/** execute=true：除批量补描述外的全部操作（添加/删除/移动/修改/补图标/新建分组/忽略检测）都由服务端在一个事务里执行并回读核对 */
export function aiClaimProposal(id: string, indexes: number[], execute = true) {
  return post<AiClaimResult>({ url: `/panel/ai/proposal/${id}/claim`, data: { indexes, execute } })
}

/** 撤销服务端执行过的改动（删除的站原样恢复） */
export function aiUndoProposal(id: string) {
  return post<{ results: Array<{ index: number, ok: boolean, error?: string, undone?: boolean, undoError?: string, itemId?: number }> }>({ url: `/panel/ai/proposal/${id}/undo`, data: {} })
}

export function aiReportProposal(id: string, data: { cancelled?: boolean, results?: Array<{ index: number, ok: boolean, error?: string, undone?: boolean }> }) {
  return post<null>({ url: `/panel/ai/proposal/${id}/result`, data })
}

/** v3.5 #8：流式空闲超时——这么久一个字节都没收到（服务端每 8 秒有心跳）就判定连接卡死 */
export const STREAM_IDLE_MS = 30000

/** 流式请求失败的原因：idle = 空闲超时；network = 连不上 / 中途断开；http = 非 200 */
export class AiStreamError extends Error {
  kind: 'idle' | 'network' | 'http'
  /** 失败前是否已经收到过正文（delta） */
  gotText: boolean
  constructor(kind: 'idle' | 'network' | 'http', msg: string, gotText: boolean) {
    super(msg)
    this.name = 'AiStreamError'
    this.kind = kind
    this.gotText = gotText
  }
}

/** v3.5 #3：只读的问题（不含写操作动词）连接失败时可以自动重试一次；写操作绝不自动重发 */
const WRITE_WORDS = /(删|移到|移动|挪|放到|放进|加到|加入|添加|新增|收藏|改名|改成|改为|重命名|修改|编辑|整理|归类|新建|创建|补描述|清理|去重|查重|合并|置顶|确认|https?:\/\/|不想要|处理)/
export function isReadOnlyIntent(text: string): boolean {
  const t = String(text || '').trim()
  return t.length > 0 && !WRITE_WORDS.test(t)
}

/** 真流式：delta 逐段到达；done 给最终结果。 */
export async function aiChatStream(message: string, sessionId: string | null, h: AiStreamHandlers = {}, signal?: AbortSignal, idleMs = STREAM_IDLE_MS): Promise<AiChatResult> {
  const token = useAuthStore().token
  // 自己的 AbortController：外部停止 + 空闲超时都通过它取消
  const ctrl = new AbortController()
  let idleFired = false
  let gotText = false
  const onOuterAbort = () => ctrl.abort()
  if (signal) {
    if (signal.aborted)
      ctrl.abort()
    else
      signal.addEventListener('abort', onOuterAbort, { once: true })
  }
  let idleTimer: ReturnType<typeof setTimeout> | undefined
  const kick = () => {
    clearTimeout(idleTimer)
    idleTimer = setTimeout(() => {
      idleFired = true
      ctrl.abort()
    }, idleMs)
  }
  const cleanup = () => {
    clearTimeout(idleTimer)
    signal?.removeEventListener('abort', onOuterAbort)
  }
  const fail = (e: any): never => {
    cleanup()
    if (idleFired)
      throw new AiStreamError('idle', `${Math.round(idleMs / 1000)} 秒没有收到任何数据`, gotText)
    if (signal?.aborted || e?.name === 'AbortError') {
      const err = new Error('已停止')
      err.name = 'AbortError'
      throw err
    }
    if (e instanceof AiStreamError)
      throw e
    throw new AiStreamError('network', e?.message || 'network error', gotText)
  }
  kick()
  let resp: Response
  try {
    resp = await fetch(`${apiBase()}/panel/ai/chat`, {
    method: 'POST',
    signal: ctrl.signal,
    headers: {
      'Content-Type': 'application/json',
      'Accept': 'text/event-stream',
      ...(token ? { Authorization: `Bearer ${token}`, token } : {}),
    },
    body: JSON.stringify({ message, sessionId }),
    })
  }
  catch (e) {
    return fail(e)
  }
  if (!resp.ok || !resp.body) {
    cleanup()
    throw new AiStreamError('http', `HTTP ${resp.status}`, false)
  }
  if (!(resp.headers.get('content-type') || '').includes('text/event-stream')) {
    cleanup()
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
      case 'delta': if (data.text) gotText = true; h.onDelta?.(data.text || ''); break
      case 'sites': h.onSites?.(data.sites || []); break
      case 'proposal': h.onProposal?.(data); break
      case 'proposal_cancelled': h.onProposalCancelled?.(data.id); break
      case 'done': result = data; break
      case 'error': failure = data.message || 'AI 调用失败'; break
    }
  }
  for (;;) {
    let chunk: ReadableStreamReadResult<Uint8Array>
    try {
      chunk = await reader.read()
    }
    catch (e) {
      return fail(e)
    }
    const { done, value } = chunk
    if (done)
      break
    kick() // 收到任何字节（含心跳、注释行）都重置空闲计时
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
  cleanup()
  if (failure)
    throw new Error(failure)
  // result 在回调里赋值，TS 的流分析看不到，这里显式放宽类型
  const final = result as AiChatResult | null
  if (!final)
    throw new AiStreamError('network', '连接中断（没有收到结束信号）', gotText)
  return final
}
