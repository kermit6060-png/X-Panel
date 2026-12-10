import type { SyncDedupMode } from './types'

const MULTI_PART_TLDS = new Set([
  'com.cn',
  'net.cn',
  'org.cn',
  'gov.cn',
  'edu.cn',
  'ac.cn',
  'co.uk',
  'org.uk',
  'ac.uk',
  'gov.uk',
  'co.jp',
  'ne.jp',
  'or.jp',
  'com.hk',
  'com.tw',
  'com.au',
  'com.sg',
  'com.br',
  'co.kr',
])

export function capitalizeFirst(text: string): string {
  if (!text)
    return ''
  return text.charAt(0).toUpperCase() + text.slice(1)
}

export function normalizeNavigationUrl(raw?: string): string {
  const trimmed = (raw || '').trim()
  if (!trimmed)
    return ''
  const cleaned = trimmed.replace(/[\u0000-\u0020\u007F]+/g, '')
  if (!cleaned)
    return ''
  if (/^https?:\/\//i.test(cleaned))
    return cleaned
  if (cleaned.startsWith('//'))
    return `https:${cleaned}`
  return cleaned
}

export function isSupportedPageUrl(raw?: string): boolean {
  const normalized = normalizeNavigationUrl(raw)
  if (!normalized)
    return false
  try {
    const parsed = new URL(normalized)
    return (parsed.protocol === 'http:' || parsed.protocol === 'https:') && Boolean(parsed.host)
  }
  catch {
    return false
  }
}

/**
 * 精简为站点根地址（保留协议与非默认端口，去除路径、查询串与锚点）：
 * - https://github.com/vercel/next.js/issues/1420 -> https://github.com
 * - http://192.168.1.10:3005/panel/settings -> http://192.168.1.10:3005
 */
export function formatUrlToRoot(raw?: string): string {
  const normalized = normalizeNavigationUrl(raw)
  if (!normalized || !/^https?:\/\//i.test(normalized))
    return ''
  try {
    const parsed = new URL(normalized)
    if ((parsed.protocol !== 'http:' && parsed.protocol !== 'https:') || !parsed.host)
      return ''
    return parsed.origin
  }
  catch {
    return ''
  }
}

/**
 * 与主站 src/utils/cmn/index.ts extractDomainParts 100% 同构：
 * - docs.github.com -> { prefix: 'docs', domain: 'github' }
 * - www.baidu.com -> { prefix: '', domain: 'baidu' }
 */
export function extractDomainParts(rawUrl?: string): { prefix: string; domain: string } {
  const normalized = normalizeNavigationUrl(rawUrl)
  if (!normalized || normalized.startsWith('/'))
    return { prefix: '', domain: '' }

  let host = ''
  try {
    host = new URL(normalized).hostname.toLowerCase()
  }
  catch {
    return { prefix: '', domain: '' }
  }

  host = host.replace(/^\[|\]$/g, '').replace(/\.+$/, '')
  if (!host || /^(\d{1,3}\.){3}\d{1,3}$/.test(host) || host.includes(':'))
    return { prefix: '', domain: '' }

  const parts = host.split('.').filter(Boolean)
  if (parts.length === 0)
    return { prefix: '', domain: '' }
  if (parts.length === 1)
    return { prefix: '', domain: parts[0] }

  let tldLen = 1
  if (parts.length >= 3) {
    const lastTwo = `${parts[parts.length - 2]}.${parts[parts.length - 1]}`
    if (MULTI_PART_TLDS.has(lastTwo))
      tldLen = 2
  }

  const domainIdx = parts.length - tldLen - 1
  if (domainIdx < 0)
    return { prefix: '', domain: parts[0] }

  const domain = parts[domainIdx]
  const prefixParts = parts.slice(0, domainIdx)
  while (prefixParts.length > 0 && prefixParts[0] === 'www')
    prefixParts.shift()

  return { prefix: prefixParts[0] || '', domain }
}

/**
 * 提取域名前缀用于标题快捷填充：
 * 优先返回子域名前缀首字母大写；无子域名前缀时回退主域名首字母大写（IP 地址回退 host）。
 */
export function extractTitlePrefix(rawUrl?: string): string {
  const { prefix, domain } = extractDomainParts(rawUrl)
  if (prefix)
    return capitalizeFirst(prefix)
  if (domain)
    return capitalizeFirst(domain)
  try {
    const parsed = new URL(normalizeNavigationUrl(rawUrl))
    return parsed.hostname
  }
  catch {
    return ''
  }
}

/**
 * 提取链接主域名（含顶级后缀）并首字母大写（与主站 extractPrimaryDomainLabel 同构）：
 * - https://docs.github.com/zh -> "Github.com"
 * - https://news.bbc.co.uk/ -> "Bbc.co.uk"
 * - http://192.168.1.10:3005 -> "192.168.1.10:3005"
 */
export function extractPrimaryDomainLabel(rawUrl?: string): string {
  const normalized = normalizeNavigationUrl(rawUrl)
  if (!normalized || normalized.startsWith('/'))
    return ''

  let parsed: URL
  try {
    parsed = new URL(normalized)
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:')
      return ''
  }
  catch {
    return ''
  }

  const host = parsed.hostname.toLowerCase().replace(/^\[|\]$/g, '').replace(/\.+$/, '')
  if (!host)
    return ''
  if (/^(\d{1,3}\.){3}\d{1,3}$/.test(host) || host.includes(':'))
    return parsed.port ? `${host}:${parsed.port}` : host

  const parts = host.split('.').filter(Boolean)
  if (parts.length <= 1)
    return capitalizeFirst(host)

  let tldLen = 1
  if (parts.length >= 3) {
    const lastTwo = `${parts[parts.length - 2]}.${parts[parts.length - 1]}`
    if (MULTI_PART_TLDS.has(lastTwo))
      tldLen = 2
  }
  const domainIdx = Math.max(0, parts.length - tldLen - 1)
  return capitalizeFirst(parts.slice(domainIdx).join('.'))
}

/**
 * 与后端 backup.go extractItemDomainKey 100% 同构的完整域名去重键：
 * - https://www.google.com/foo -> "www.google.com"
 * - http://192.168.3.21:3005/a -> "192.168.3.21:3005"
 * - https://mail.google.com:443/mail -> "mail.google.com"
 */
export function extractItemDomainKey(rawUrl?: string): string {
  let s = (rawUrl || '').trim()
  if (!s)
    return ''
  if (s.startsWith('//')) {
    s = `https:${s}`
  }
  else if (!s.includes('://')) {
    if (s.startsWith('/'))
      return ''
    s = `https://${s}`
  }
  let parsed: URL
  try {
    parsed = new URL(s)
  }
  catch {
    return ''
  }
  const host = parsed.hostname.toLowerCase().replace(/\.+$/, '')
  if (!host)
    return ''
  const port = parsed.port.trim()
  const scheme = parsed.protocol.toLowerCase()
  if (!port || (scheme === 'http:' && port === '80') || (scheme === 'https:' && port === '443'))
    return host
  return host.includes(':') ? `[${host}]:${port}` : `${host}:${port}`
}

/**
 * 规范化 URL 用于单条及按链接精确去重比对（与后端 backup.go extractItemExactURLKey 100% 同构）：
 * - 统一协议与域名小写、去除主机末尾点号与默认端口（http:80 / https:443）
 * - 去除路径末尾多余斜杠，保留完整路径、查询串与锚点
 */
export function normalizeUrlForExactMatch(rawUrl?: string): string {
  const normalized = normalizeNavigationUrl(rawUrl)
  if (!normalized)
    return ''
  try {
    const parsed = new URL(normalized)
    const scheme = parsed.protocol.toLowerCase()
    const host = parsed.hostname.toLowerCase().replace(/\.+$/, '')
    if (!host)
      return normalized.toLowerCase()
    const port = parsed.port.trim()
    const isDefaultPort = !port || (scheme === 'http:' && port === '80') || (scheme === 'https:' && port === '443')
    const hostToken = host.includes(':') && !host.startsWith('[') ? `[${host}]` : host
    const authority = isDefaultPort ? hostToken : `${hostToken}:${port}`
    const path = parsed.pathname.replace(/\/+$/, '')
    return `${scheme}//${authority}${path}${parsed.search}${parsed.hash}`
  }
  catch {
    return normalized.toLowerCase()
  }
}

/**
 * 按去重模式计算同步去重键：
 * - 'domain'：按完整域名（含子域名与非默认端口）
 * - 'url'：按规范化完整链接（保留路径、查询串与锚点）
 */
export function extractSyncDedupKey(rawUrl: string | undefined, mode: SyncDedupMode): string {
  return mode === 'url' ? normalizeUrlForExactMatch(rawUrl) : extractItemDomainKey(rawUrl)
}

/**
 * 列表行内精简地址展示（去掉协议头与尾部斜杠，保留路径与参数方便区分同域名不同项目）
 */
export function formatCompactUrlDisplay(rawUrl?: string): string {
  const normalized = normalizeNavigationUrl(rawUrl)
  if (!normalized)
    return ''
  try {
    const parsed = new URL(normalized)
    const host = parsed.hostname.toLowerCase().replace(/\.+$/, '')
    if (!host)
      return normalized
    const port = parsed.port.trim()
    const scheme = parsed.protocol.toLowerCase()
    const isDefaultPort = !port || (scheme === 'http:' && port === '80') || (scheme === 'https:' && port === '443')
    const authority = isDefaultPort ? host : `${host}:${port}`
    const path = parsed.pathname.replace(/\/+$/, '')
    return `${authority}${path}${parsed.search}${parsed.hash}`
  }
  catch {
    return normalized.replace(/^https?:\/\//i, '').replace(/\/+$/, '')
  }
}

/**
 * 规范化手动输入的面板站点地址为标准 origin：
 * - 省略协议时，对 localhost 与 IPv4 局域网地址默认补 http://（避免 192.168.3.12:3005 被误拼为 https://）
 * - 公网域名省略协议时默认补 https://
 * - 严格拒绝非 http/https 协议及非法主机名
 */
export function normalizePanelOriginInput(rawUrl?: string): string {
  const trimmed = (rawUrl || '').trim()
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
    if (!(host === 'localhost' || host.includes('.') || host.includes(':')))
      return ''
    return parsed.origin
  }
  catch {
    return ''
  }
}

export type BrowserBrand = 'edge' | 'chrome' | 'generic'

/**
 * 识别当前 Chromium 宿主浏览器品牌（用于在书签同步页展示 Chrome / Edge 专属提示文案）
 */
export function detectBrowserBrand(
  userAgent = typeof navigator !== 'undefined' ? navigator.userAgent : '',
  brands?: ReadonlyArray<{ brand: string }>,
): BrowserBrand {
  const brandList = brands
    ?? (typeof navigator !== 'undefined'
      ? (navigator as Navigator & { userAgentData?: { brands?: ReadonlyArray<{ brand: string }> } }).userAgentData?.brands
      : undefined)
  if (Array.isArray(brandList)) {
    if (brandList.some(b => /edge/i.test(b.brand)))
      return 'edge'
    if (brandList.some(b => /google chrome/i.test(b.brand)))
      return 'chrome'
  }
  if (/\bEdg(?:e|A|iOS)?\//i.test(userAgent))
    return 'edge'
  if (/\b(?:OPR|Opera|Vivaldi|YaBrowser|SamsungBrowser|Brave)\//i.test(userAgent))
    return 'generic'
  if (/\bChrome\//i.test(userAgent))
    return 'chrome'
  return 'generic'
}
