import { get, post } from '@/utils/request'
import { useAuthStore } from '@/store'

export interface AiChatAction {
  type: 'add_item' | 'delete_item' | 'move_item' | 'batch_fill'
  url?: string
  title?: string
  description?: string
  groupId?: number
  groupName?: string
  itemId?: number
  itemTitle?: string
}

export interface AiChatHit {
  id: number
  title: string
  url: string
  description: string
  groupId: number
  groupName: string
  score: number
}

export interface AiChatResult {
  reply: string
  hits: AiChatHit[]
  action: AiChatAction | null
}

export interface AiChatBrief {
  total: number
  duplicates: number
  noDescription: number
  noIcon: number
}

export function aiChatBrief() {
  return get<AiChatBrief>({ url: '/panel/ai/brief' })
}

// 流式对话：progress 事件报正在做什么，final 事件给结果；失败回退普通请求
export async function aiChatStream(
  messages: { role: string, content: string }[],
  context: AiChatHit[],
  onProgress: (text: string) => void,
): Promise<AiChatResult> {
  const base = (import.meta.env.VITE_GLOB_API_URL || '/api').replace(/\/$/, '')
  const token = useAuthStore().token
  const resp = await fetch(`${base}/panel/ai/chat`, {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      'Accept': 'text/event-stream',
      ...(token ? { Authorization: `Bearer ${token}`, token } : {}),
    },
    body: JSON.stringify({ messages, context }),
  })
  if (!resp.ok || !resp.body)
    throw new Error(`HTTP ${resp.status}`)
  if (!(resp.headers.get('content-type') || '').includes('text/event-stream')) {
    const j: any = await resp.json().catch(() => null)
    if (j?.code === 0 && j.data)
      return j.data
    throw new Error(j?.msg || 'AI 调用失败，请检查 AI 设置。')
  }
  const reader = resp.body.getReader()
  const decoder = new TextDecoder()
  let buf = ''
  let final: AiChatResult | null = null
  for (;;) {
    const { done, value } = await reader.read()
    if (done)
      break
    buf += decoder.decode(value, { stream: true })
    let idx
    while ((idx = buf.indexOf('\n\n')) >= 0) {
      const chunk = buf.slice(0, idx)
      buf = buf.slice(idx + 2)
      const event = /event: (.+)/.exec(chunk)?.[1]
      const dataLine = /data: (.+)/s.exec(chunk)?.[1]
      if (!dataLine)
        continue
      try {
        const data = JSON.parse(dataLine)
        if (event === 'progress')
          onProgress(data.text || '')
        else if (event === 'final')
          final = data
      }
      catch {}
    }
  }
  if (!final)
    throw new Error('AI 无响应')
  return final
}

export function aiChat(messages: { role: string, content: string }[], context: AiChatHit[] = []) {
  return post<AiChatResult>({
    url: '/panel/ai/chat',
    data: { messages, context },
  })
}
