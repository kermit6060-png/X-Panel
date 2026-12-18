export const HOME_ACCOUNT_CACHE_KEYS = [
  'sp_home_active_group_type',
  'sp_home_skeleton_layout_v1',
  'sp_home_collapsed_groups_v1',
  'sp_home_active_link_slot_v1',
] as const

/** AI 助手对话缓存（会话 id、消息、确认卡、归属标记）：任何登录态变化都要清掉，避免下一个人看到上一个人的对话 */
export const AI_CHAT_CACHE_KEYS = [
  'xpanel-ai-session',
  'xpanel-ai-chat-v2',
  'xpanel-ai-owner',
] as const

/** 清空 AI 助手对话的本地缓存（localStorage + sessionStorage） */
export function clearAiChatLocalCache() {
  if (typeof window === 'undefined')
    return
  for (const key of AI_CHAT_CACHE_KEYS) {
    try {
      window.localStorage.removeItem(key)
      window.sessionStorage.removeItem(key)
    }
    catch {
      // ignore storage errors
    }
  }
}

const PENDING_SESSION_TOAST_KEY = 'sp_pending_session_toast_v1'

export interface PendingSessionToast {
  key: string
  params?: Record<string, string>
}

/** 清空首页账号专属的本地展示缓存键（纯浏览器存储操作，无 store/api 循环依赖） */
export function clearHomeAccountLocalCache() {
  if (typeof window === 'undefined')
    return
  for (const key of HOME_ACCOUNT_CACHE_KEYS) {
    try {
      window.localStorage.removeItem(key)
    }
    catch {
      // ignore storage errors
    }
  }
  clearAiChatLocalCache()
}

/** 在 window.location.reload() 前保存一次性轻提示，供首页重载挂载后展示 */
export function savePendingSessionToast(toast: PendingSessionToast) {
  if (typeof window === 'undefined' || !toast?.key)
    return
  try {
    window.sessionStorage.setItem(PENDING_SESSION_TOAST_KEY, JSON.stringify(toast))
  }
  catch {
    // ignore storage errors
  }
}

/** 读取并立即清除待展示的一次性轻提示 */
export function consumePendingSessionToast(): PendingSessionToast | null {
  if (typeof window === 'undefined')
    return null
  try {
    const raw = window.sessionStorage.getItem(PENDING_SESSION_TOAST_KEY)
    if (!raw)
      return null
    window.sessionStorage.removeItem(PENDING_SESSION_TOAST_KEY)
    const parsed = JSON.parse(raw) as Partial<PendingSessionToast> | null
    if (!parsed || typeof parsed.key !== 'string' || !parsed.key.trim())
      return null
    const params: Record<string, string> = {}
    if (parsed.params && typeof parsed.params === 'object') {
      for (const [k, v] of Object.entries(parsed.params)) {
        if (typeof v === 'string')
          params[k] = v
      }
    }
    return { key: parsed.key.trim(), params }
  }
  catch {
    try {
      window.sessionStorage.removeItem(PENDING_SESSION_TOAST_KEY)
    }
    catch {
      // ignore
    }
    return null
  }
}
