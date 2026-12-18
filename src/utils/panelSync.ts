// 面板数据变更通知（v3.4）：本页用 window 事件，其它标签页用 BroadcastChannel。
// AI 确认卡、回收站恢复/彻底删除、待整理应用后都走这里，首页网格在所有标签页里立即刷新。
const CHANNEL = 'xpanel-items'
let bc: BroadcastChannel | null | undefined

function channel(): BroadcastChannel | null {
  if (bc !== undefined)
    return bc
  bc = null
  try {
    if (typeof BroadcastChannel !== 'undefined')
      bc = new BroadcastChannel(CHANNEL)
  }
  catch {}
  return bc
}

export function emitItemsChanged(detail: Record<string, any> = {}, broadcast = true) {
  window.dispatchEvent(new CustomEvent('xpanel:items-changed', { detail }))
  if (!broadcast)
    return
  try {
    channel()?.postMessage({ type: 'items', detail: { ...detail, remote: true } })
  }
  catch {}
}

/** 首页挂载时调用：别的标签页的变更转成本页的 xpanel:items-changed；返回取消监听的函数 */
export function listenRemoteItemsChanged(): () => void {
  const c = channel()
  if (!c)
    return () => {}
  const h = (e: MessageEvent) => {
    if (e.data?.type === 'items')
      window.dispatchEvent(new CustomEvent('xpanel:items-changed', { detail: e.data.detail || {} }))
  }
  c.addEventListener('message', h)
  return () => c.removeEventListener('message', h)
}
