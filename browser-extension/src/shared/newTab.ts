const BLANK_NEW_TAB_URLS = new Set([
  'chrome://newtab',
  'chrome://newtab/',
  'chrome://new-tab-page',
  'chrome://new-tab-page/',
  'edge://newtab',
  'edge://newtab/',
  'brave://newtab',
  'brave://newtab/',
  'vivaldi://newtab',
  'vivaldi://newtab/',
  'opera://startpage',
  'opera://startpage/',
  'about:newtab',
])

/**
 * 严格判定是否为浏览器新建空白标签页地址，避免误伤中键/书签/window.open 打开的页面。
 */
export function isBlankNewTabUrl(raw?: string): boolean {
  const clean = (raw || '').trim().toLowerCase()
  if (!clean)
    return false
  return BLANK_NEW_TAB_URLS.has(clean)
}

/**
 * 规范化「新建页签打开」目标 URL：
 * - 允许 http:// 或 https://（省略协议时对 localhost / IPv4 补 http://，其余域名补 https://）
 * - 保留用户输入的路径、参数与 Hash；仅根路径时去除尾部斜杠以与面板 origin 对齐
 * - 非法协议（javascript:/file:/chrome:// 等）或无效主机名一律返回空字符串
 */
export function normalizeNewTabTargetUrl(raw?: string): string {
  const trimmed = (raw || '').trim()
  if (!trimmed || /\s/.test(trimmed))
    return ''
  if (/^[a-z][a-z0-9+.-]*:\/\//i.test(trimmed) && !/^https?:\/\//i.test(trimmed))
    return ''
  if (/^(?:javascript|data|vbscript|about|mailto|tel|blob):/i.test(trimmed))
    return ''

  let withScheme = trimmed
  if (!/^https?:\/\//i.test(trimmed)) {
    const isLocalOrIp = /^(?:localhost(?::\d+)?(?:\/|$)|(?:\d{1,3}\.){3}\d{1,3}(?::\d+)?(?:\/|$))/i.test(trimmed)
    withScheme = `${isLocalOrIp ? 'http' : 'https'}://${trimmed}`
  }

  try {
    const parsed = new URL(withScheme)
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:')
      return ''
    const host = parsed.hostname.toLowerCase()
    if (!host)
      return ''
    const isValidHost = host === 'localhost' || host.includes('.') || host.includes(':')
    if (!isValidHost)
      return ''
    if (parsed.pathname === '/' && !parsed.search && !parsed.hash)
      return parsed.origin
    return parsed.toString()
  }
  catch {
    return ''
  }
}

/**
 * 计算新建标签页实际应跳转的目标地址：
 * 未开启开关返回空；开启时优先使用自定义地址，未自定义时自动跟随当前已连接面板（或上次连接面板）。
 */
export function resolveEffectiveNewTabUrl(params: {
  enabled: boolean
  customUrl: string
  sessionOrigin: string
  lastPanelOrigin: string
}): string {
  if (!params.enabled)
    return ''
  const custom = normalizeNewTabTargetUrl(params.customUrl)
  if (custom)
    return custom
  const activePanel = normalizeNewTabTargetUrl(params.sessionOrigin)
  if (activePanel)
    return activePanel
  return normalizeNewTabTargetUrl(params.lastPanelOrigin)
}

/**
 * 判定某个新创建的标签页是否应被新标签页跳转逻辑接管。
 */
export function shouldRedirectCreatedTab(tab: {
  id?: number
  pendingUrl?: string
  url?: string
}): boolean {
  if (typeof tab.id !== 'number')
    return false
  const candidate = (tab.pendingUrl || tab.url || '').trim()
  return isBlankNewTabUrl(candidate)
}
