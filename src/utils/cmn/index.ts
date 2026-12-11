import { h } from 'vue'
import type { NotificationReactive } from 'naive-ui'
import { NButton, createDiscreteApi, darkTheme, lightTheme } from 'naive-ui'
import { useAuthStore, useNoticeStore, usePanelState, useUserStore } from '@/store'
import { getAccountPool, getStorage as getAuthStorage } from '@/store/modules/auth/helper'
import { getAuthInfo } from '@/api/system/user'
import { logout } from '@/api'
import { VisitMode } from '@/enums/auth'
import { router } from '@/router'
import { getListByDisplayType as getListByDisplayTypeApi } from '@/api/notice'
import { clearHomeAccountLocalCache, savePendingSessionToast } from '@/utils/authCache'

const ALLOWED_FOOTER_TAGS = new Set([
  'a', 'span', 'p', 'div', 'br', 'strong', 'b', 'em', 'i', 'small', 'code', 'hr',
])

function createThemedNotification() {
  if (typeof window !== 'undefined' && window.$notification)
    return window.$notification
  const isDark = typeof document !== 'undefined' && document.documentElement.classList.contains('dark')
  return createDiscreteApi(['notification'], {
    notificationProviderProps: {
      placement: 'top',
    },
    configProviderProps: {
      theme: isDark ? darkTheme : lightTheme,
    },
  }).notification
}

function pad2(n: number): string {
  return String(n).padStart(2, '0')
}

export function formatDatePattern(date: Date, pattern = 'YYYY-MM-DD HH:mm:ss'): string {
  if (Number.isNaN(date.getTime()))
    return ''
  return pattern
    .replace(/YYYY/g, String(date.getFullYear()))
    .replace(/MM/g, pad2(date.getMonth() + 1))
    .replace(/DD/g, pad2(date.getDate()))
    .replace(/HH/g, pad2(date.getHours()))
    .replace(/mm/g, pad2(date.getMinutes()))
    .replace(/ss/g, pad2(date.getSeconds()))
}

/**
 * 生成指定时间格式
 * @param format 时间格式 默认：'YYYY-MM-DD HH:mm:ss'
 */
export function buildTimeString(format?: string): string {
  return formatDatePattern(new Date(), format || 'YYYY-MM-DD HH:mm:ss')
}

export function timeFormat(timeString?: string): string {
  if (!timeString)
    return ''
  return formatDatePattern(new Date(timeString), 'YYYY-MM-DD HH:mm:ss')
}

/**
 * 归一化用户输入网址：若未显式输入 http://、https:// 或站内单斜杠 / 路径，且不包含其他协议前缀，则默认补上 https://
 */
export function normalizeNavigationUrl(raw?: string): string {
  if (!raw || typeof raw !== 'string')
    return ''
  const trimmed = raw.trim()
  if (!trimmed)
    return ''
  if (trimmed.startsWith('/') && !trimmed.startsWith('//'))
    return trimmed
  if (trimmed.startsWith('//'))
    return `https:${trimmed}`
  if (/^https?:\/\//i.test(trimmed))
    return trimmed
  // 含空白或已显式带其他协议（如 ftp://、javascript:、data:、mailto:）时不强行补全，交由安全校验拦截
  if (/\s/.test(trimmed))
    return trimmed
  if (/^[a-z][a-z0-9+.-]*:\/\//i.test(trimmed))
    return trimmed
  // 排除 host:port 形态（冒号后紧跟端口数字），拦截其余 scheme: 形态
  if (/^[a-z][a-z0-9+.-]*:(?!\d+(?:[/?#]|$))/i.test(trimmed))
    return trimmed
  return `https://${trimmed}`
}

/**
 * 校验导航跳转 / iframe 链接协议：仅允许 http:、https: 或站内相对路径（以单斜杠 / 开头），拒绝 javascript:/data:/vbscript:
 */
export function isSafeNavigationUrl(raw?: string): boolean {
  if (!raw || typeof raw !== 'string')
    return false
  // 剥离所有 ASCII 控制字符与空白（防止 java\tscript: / \x01javascript: 实体编码绕过）
  let cleaned = ''
  for (let i = 0; i < raw.length; i++) {
    const code = raw.charCodeAt(i)
    if (code > 0x20 && code !== 0x7F)
      cleaned += raw[i]
  }
  if (!cleaned)
    return false
  if (cleaned.startsWith('/') && !cleaned.startsWith('//') && !cleaned.startsWith('/\\'))
    return true
  try {
    const parsed = new URL(cleaned)
    return (parsed.protocol === 'http:' || parsed.protocol === 'https:') && Boolean(parsed.host)
  }
  catch {
    return false
  }
}

/**
 * 将背景图地址安全格式化为 CSS `background-image` 值，拒绝引号/括号/反斜杠等 CSS 注入字符并采用双引号包裹
 */
export function toSafeCssUrl(raw?: string | null): string {
  if (!raw || typeof raw !== 'string')
    return 'none'
  const trimmed = raw.trim()
  if (!trimmed || trimmed.length > 2048)
    return 'none'
  for (let i = 0; i < trimmed.length; i++) {
    const code = trimmed.charCodeAt(i)
    if (code <= 0x20 || code === 0x7F)
      return 'none'
  }
  if (/["'()\\;]/.test(trimmed))
    return 'none'
  if (trimmed.startsWith('/')) {
    if (trimmed.startsWith('//') || trimmed.startsWith('/\\'))
      return 'none'
    return `url("${trimmed}")`
  }
  try {
    const parsed = new URL(trimmed)
    if ((parsed.protocol === 'http:' || parsed.protocol === 'https:') && parsed.host)
      return `url("${trimmed}")`
  }
  catch {
    return 'none'
  }
  return 'none'
}

function isSafeFooterHref(raw?: string | null): string | null {
  if (!raw)
    return null
  let cleaned = ''
  for (let i = 0; i < raw.length; i++) {
    const code = raw.charCodeAt(i)
    if (code > 0x20 && code !== 0x7F)
      cleaned += raw[i]
  }
  if (!cleaned)
    return null
  if (cleaned.startsWith('#') || (cleaned.startsWith('/') && !cleaned.startsWith('//')))
    return cleaned
  try {
    const parsed = new URL(cleaned)
    if (parsed.protocol === 'http:' || parsed.protocol === 'https:' || parsed.protocol === 'mailto:')
      return parsed.href
  }
  catch {
    return null
  }
  return null
}

function cloneSafeNode(node: Node, outDoc: Document): Node | null {
  if (node.nodeType === Node.TEXT_NODE)
    return outDoc.createTextNode(node.textContent || '')

  if (node.nodeType !== Node.ELEMENT_NODE)
    return null

  const el = node as Element
  const tag = el.tagName.toLowerCase()

  // 彻底丢弃脚本、样式、svg、math、表单、内嵌框架、noscript 等所有高危容器及其内容
  if (
    tag === 'script' || tag === 'style' || tag === 'svg' || tag === 'math'
    || tag === 'iframe' || tag === 'object' || tag === 'embed' || tag === 'noscript'
    || tag === 'template' || tag === 'form' || tag === 'input' || tag === 'textarea'
    || tag === 'button' || tag === 'meta' || tag === 'link' || tag === 'base'
  )
    return null

  if (!ALLOWED_FOOTER_TAGS.has(tag)) {
    const frag = outDoc.createDocumentFragment()
    el.childNodes.forEach((child) => {
      const safeChild = cloneSafeNode(child, outDoc)
      if (safeChild)
        frag.appendChild(safeChild)
    })
    return frag
  }

  const safeEl = outDoc.createElement(tag)
  const titleAttr = el.getAttribute('title')
  if (titleAttr)
    safeEl.setAttribute('title', titleAttr.slice(0, 120))

  if (tag === 'a') {
    const safeHref = isSafeFooterHref(el.getAttribute('href'))
    if (safeHref)
      safeEl.setAttribute('href', safeHref)
    if (el.getAttribute('target') === '_blank') {
      safeEl.setAttribute('target', '_blank')
      safeEl.setAttribute('rel', 'noopener noreferrer')
    }
  }

  el.childNodes.forEach((child) => {
    const safeChild = cloneSafeNode(child, outDoc)
    if (safeChild)
      safeEl.appendChild(safeChild)
  })
  return safeEl
}

/**
 * 严格白名单重建用户自定义页脚 HTML（免疫控制字符伪协议、SVG/MathML、内联 style 与 mXSS）
 */
export function sanitizeFooterHtml(raw?: string): string {
  if (!raw || typeof raw !== 'string')
    return ''
  if (typeof window === 'undefined' || typeof DOMParser === 'undefined')
    return ''

  const parsed = new DOMParser().parseFromString(raw, 'text/html')
  const outDoc = document.implementation.createHTMLDocument('')
  const container = outDoc.createElement('div')
  parsed.body.childNodes.forEach((child) => {
    const safeChild = cloneSafeNode(child, outDoc)
    if (safeChild)
      container.appendChild(safeChild)
  })
  return container.innerHTML
}

export function noticeCreate(info: Notice.NoticeInfo) {
  const noticeStore = useNoticeStore()
  const userStore = useUserStore()
  const notification = createThemedNotification()

  const option: any = {
    title: info.title,
    content: info.content,
    meta: info.createTime ? timeFormat(info.createTime) : '',
  }

  const btns: any = []
  let n: NotificationReactive

  if (info.url && isSafeNavigationUrl(info.url)) {
    btns.push(
      h(
        NButton,
        {
          text: true,
          type: 'info',
          onClick: () => {
            window.open(info.url, '_blank', 'noopener,noreferrer')
            n.destroy()
          },
        },
        {
          default: () => '打开链接',
        },
      ),
    )
  }
  if (info.oneRead === 1) {
    btns.push(
      h(
        NButton,
        {
          text: true,
          type: 'primary',
          style: { marginLeft: '20px' },
          onClick: () => {
            if (info.id) {
              if (info.isLogin === 1 && userStore.userInfo.username)
                noticeStore.setReadByUsername(userStore.userInfo.username, info.id)
              else
                noticeStore.setReadByGlobal(info.id)
            }
            n.destroy()
          },
        },
        {
          default: () => '不再提醒',
        },
      ),
    )
  }
  option.action = () => btns
  n = notification.create(option)
}

export const FIXED_APP_TITLE = 'X-Panel'

export function setTitle(title?: string) {
  const next = (title || '').trim()
  document.title = next || FIXED_APP_TITLE
}

export function getTitle(title?: string) {
  const next = (title || '').trim()
  document.title = next || FIXED_APP_TITLE
}

/** 切换账号或退出当前账号时清空账号专属本地展示缓存，避免跨账号串号 */
export function clearCrossAccountLocalCache() {
  const panelState = usePanelState()
  panelState.removeState()
  clearHomeAccountLocalCache()
}

export function getAccountDisplayName(userInfo?: User.Info | null): string {
  const name = (userInfo?.name || '').trim()
  if (name)
    return name
  const username = (userInfo?.username || '').trim()
  if (username)
    return username
  return '-'
}

export function getAccountAvatarInitial(userInfo?: User.Info | null): string {
  const label = getAccountDisplayName(userInfo)
  if (!label || label === '-')
    return 'U'
  const first = Array.from(label)[0] || 'U'
  return first.toUpperCase()
}

export function switchToSavedAccount(accountKey: string): boolean {
  const authStore = useAuthStore()
  const userStore = useUserStore()
  if (authStore.currentAccount?.key === accountKey)
    return false
  const switched = authStore.switchAccount(accountKey)
  if (!switched)
    return false
  userStore.resetUserInfo()
  clearCrossAccountLocalCache()
  window.location.reload()
  return true
}

export async function logoutAccountSession(accountKey: string): Promise<{
  removed: boolean
  wasActive: boolean
  reloaded: boolean
  nextAction: 'stay' | 'switched' | 'public' | 'login'
  removedName: string
  nextAccountName: string
}> {
  const authStore = useAuthStore()
  const userStore = useUserStore()

  const cleanKey = (accountKey || '').trim()
  const currentAccount = authStore.currentAccount
  const isCurrentKey = Boolean(cleanKey && currentAccount?.key === cleanKey)
  const target = cleanKey
    ? (authStore.accounts.find(acc => acc.key === cleanKey) || (isCurrentKey ? currentAccount : null))
    : currentAccount
  const targetToken = target?.token || (!cleanKey ? authStore.token : null)
  const removedName = target
    ? getAccountDisplayName(target.userInfo)
    : (!cleanKey && authStore.token ? getAccountDisplayName(authStore.userInfo) : '')

  if (targetToken) {
    try {
      await logout(targetToken)
    }
    catch {
      // 即使接口失败也清理本地对应账号会话
    }
  }

  // 优先按本次注销的具体 token 精准移除，避免跨标签重登同账号后按 key 误删新会话
  const outcome = targetToken
    ? authStore.removeAccountByToken(targetToken)
    : (cleanKey
      ? authStore.removeAccountByKey(cleanKey)
      : {
        removed: null,
        wasActive: false,
        nextAction: 'stay' as const,
        nextAccount: null,
      })
  const nextAccountName = outcome.nextAccount ? getAccountDisplayName(outcome.nextAccount.userInfo) : ''
  const didRemove = Boolean(outcome.removed || outcome.wasActive)
  const finalRemovedName = outcome.removed
    ? getAccountDisplayName(outcome.removed.userInfo)
    : removedName

  if (!outcome.wasActive) {
    return {
      removed: didRemove,
      wasActive: false,
      reloaded: false,
      nextAction: 'stay',
      removedName: finalRemovedName,
      nextAccountName: '',
    }
  }

  userStore.resetUserInfo()
  clearCrossAccountLocalCache()

  if (outcome.nextAction === 'switched' || outcome.nextAction === 'public') {
    if (outcome.nextAction === 'switched' && nextAccountName)
      savePendingSessionToast({ key: 'panelHome.switchedAccountToast', params: { name: nextAccountName } })
    else
      savePendingSessionToast({ key: 'settingUserInfo.logoutSuccess' })
    if (router.currentRoute.value.path !== '/')
      await router.push({ path: '/' })
    window.location.reload()
    return {
      removed: didRemove,
      wasActive: true,
      reloaded: true,
      nextAction: outcome.nextAction,
      removedName: finalRemovedName,
      nextAccountName,
    }
  }
  else {
    await router.push({ path: '/login' })
  }

  return {
    removed: didRemove,
    wasActive: true,
    reloaded: false,
    nextAction: outcome.nextAction,
    removedName: finalRemovedName,
    nextAccountName,
  }
}

export async function logoutAllAccountSessions(): Promise<{
  reloaded: boolean
  nextAction: 'public' | 'login'
}> {
  const authStore = useAuthStore()
  const userStore = useUserStore()

  const tokenSet = new Set<string>()
  const activeToken = (authStore.token || '').trim()
  if (activeToken)
    tokenSet.add(activeToken)
  const storedToken = (getAuthStorage()?.token || '').trim()
  if (storedToken)
    tokenSet.add(storedToken)
  for (const acc of [...authStore.accounts, ...getAccountPool()]) {
    const tok = (acc?.token || '').trim()
    if (tok)
      tokenSet.add(tok)
  }

  if (tokenSet.size > 0) {
    await Promise.allSettled(
      Array.from(tokenSet).map(tok => logout(tok).catch(() => undefined)),
    )
  }

  const { nextAction } = authStore.clearAllAccounts()
  userStore.resetUserInfo()
  clearCrossAccountLocalCache()

  if (nextAction === 'public') {
    savePendingSessionToast({ key: 'panelHome.loggedOutAllAccountsToast' })
    if (router.currentRoute.value.path !== '/')
      await router.push({ path: '/' })
    window.location.reload()
    return {
      reloaded: true,
      nextAction: 'public',
    }
  }

  await router.push({ path: '/login' })
  return {
    reloaded: false,
    nextAction: 'login',
  }
}

let accountPoolSyncInFlight: Promise<void> | null = null
let lastAccountPoolSyncAt = 0
const ACCOUNT_POOL_SYNC_COOLDOWN_MS = 5000

/**
 * 后台向服务端校验本地账号池中所有非当前账号的会话有效性：
 * - 已删除、停用、改密或被公开模式降级的失效账号自动从本地账号池移除；
 * - 仍有效的账号静默同步最新昵称/角色/头像；
 * - 网络异常时保持原状，避免断网误踢。
 */
export async function syncSavedAccountPoolSessions(force = false): Promise<void> {
  const authStore = useAuthStore()
  const activeToken = (authStore.token || '').trim()
  if (!activeToken)
    return

  const candidates = authStore.accounts.filter((acc) => {
    const tok = (acc?.token || '').trim()
    return Boolean(tok && tok !== activeToken)
  })
  if (candidates.length === 0)
    return

  if (accountPoolSyncInFlight)
    return accountPoolSyncInFlight

  const now = Date.now()
  if (!force && now - lastAccountPoolSyncAt < ACCOUNT_POOL_SYNC_COOLDOWN_MS)
    return

  lastAccountPoolSyncAt = now
  accountPoolSyncInFlight = (async () => {
    interface ProbeResp {
      user?: User.Info
      visitMode?: VisitMode
    }
    await Promise.allSettled(
      candidates.map(async (acc) => {
        const probeToken = (acc.token || '').trim()
        if (!probeToken || probeToken === (authStore.token || '').trim())
          return
        try {
          const res = await getAuthInfo<ProbeResp>(probeToken)
          // 飞行期间若该账号已被切为当前激活账号，交由主流程处理，避免误动当前会话
          if (probeToken === (authStore.token || '').trim())
            return
          const isValidLogin = res.code === 0
            && res.data?.visitMode === VisitMode.VISIT_MODE_LOGIN
            && Boolean(res.data?.user && (res.data.user.id || res.data.user.username))
          if (isValidLogin && res.data?.user) {
            authStore.updatePoolAccountUserInfo(probeToken, res.data.user)
            return
          }
          if (
            res.code === 1000
            || res.code === 1001
            || res.code === 1004
            || (res.code === 0 && res.data?.visitMode !== VisitMode.VISIT_MODE_LOGIN)
          ) {
            authStore.removeAccountByToken(probeToken)
          }
        }
        catch {
          // 网络错误时不误删正常会话
        }
      }),
    )
  })().finally(() => {
    accountPoolSyncInFlight = null
  })

  return accountPoolSyncInFlight
}

export async function updateLocalUserInfo() {
  const userStore = useUserStore()
  const authStore = useAuthStore()

  interface Req {
    user: User.Info
    visitMode: VisitMode
    multiAccountSwitch?: boolean
    publicVisitEnabled?: boolean
  }

  const prevToken = authStore.token
  const { code, data } = await getAuthInfo<Req>()
  if (code === 0 && data?.user) {
    if (typeof data.multiAccountSwitch === 'boolean')
      authStore.setMultiAccountSwitch(data.multiAccountSwitch)
    if (typeof data.publicVisitEnabled === 'boolean')
      authStore.setPublicVisitEnabled(data.publicVisitEnabled)

    // 请求飞行期间若已发生切号、重登或退出，立即丢弃过时响应避免串号或冲回公开态
    if (authStore.token !== prevToken)
      return

    // 当前持有的 token 已在服务端失效并被 PublicModeInterceptor 降级为公开模式：
    // 自动移除该失效账号并清理跨账号缓存，按规则接力下一个已登录账号或干净重载公开空间
    if (prevToken && data.visitMode === VisitMode.VISIT_MODE_PUBLIC) {
      const outcome = authStore.removeAccountByToken(prevToken)
      userStore.resetUserInfo()
      clearCrossAccountLocalCache()
      if (outcome.nextAction === 'switched' || outcome.nextAction === 'public') {
        window.location.reload()
        return
      }
      if (outcome.nextAction === 'login')
        await router.push({ path: '/login' })
      return
    }

    if (data.visitMode === VisitMode.VISIT_MODE_LOGIN) {
      const synced = authStore.syncCurrentUserInfo(data.user)
      if (synced)
        userStore.updateUserInfo({ headImage: data.user.headImage, name: data.user.name })
      void syncSavedAccountPoolSessions()
    }
    else {
      userStore.updateUserInfo({ headImage: data.user.headImage, name: data.user.name })
      authStore.setVisitMode(data.visitMode)
      authStore.setUserInfo(data.user)
    }
  }
}

export async function getNotice(displayType: number | number[]) {
  const noticeStore = useNoticeStore()
  const userStore = useUserStore()
  const param = typeof displayType === 'number' ? [displayType] : displayType
  const { data } = await getListByDisplayTypeApi<Common.ListResponse<Notice.NoticeInfo[]>>(param)

  for (let i = 0; i < data.list.length; i++) {
    const element = data.list[i]
    if (element.id && !noticeStore.getReadByNoticeId(element.id, userStore.userInfo.username))
      noticeCreate(element)
  }
}

export function getFaviconUrl(url: string): string {
  const { protocol, host } = new URL(url)
  return `${protocol}//${host}/favicon.ico`
}

/**
 * 判断键盘事件是否处于 IME（中/日/韩等输入法）组合态，兼容 Safari compositionend 乱序问题（keyCode === 229）
 */
export function isImeComposing(e?: KeyboardEvent | Event | null): boolean {
  if (!e)
    return false
  const ke = e as KeyboardEvent
  return Boolean(ke.isComposing || ke.keyCode === 229)
}

export async function copyToClipboard(text: string): Promise<boolean> {
  if (navigator.clipboard) {
    try {
      await navigator.clipboard.writeText(text)
      return true
    }
    catch {
      // fallback below
    }
  }
  const textArea = document.createElement('textarea')
  textArea.value = text
  textArea.style.position = 'fixed'
  textArea.style.top = '-9999px'
  document.body.appendChild(textArea)
  textArea.select()

  try {
    return document.execCommand('copy')
  }
  catch {
    return false
  }
  finally {
    document.body.removeChild(textArea)
  }
}

export function bytesToSize(bytes: number) {
  const sizes = ['B', 'KB', 'MB', 'GB', 'TB', 'PB', 'EB']
  if (bytes === 0)
    return '0B'
  const i = parseInt(String(Math.floor(Math.log(bytes) / Math.log(1024))))
  return `${(bytes / 1024 ** i).toFixed(1)} ${sizes[i]}`
}

const MULTI_PART_TLDS = new Set([
  'com.cn',
  'net.cn',
  'org.cn',
  'gov.cn',
  'edu.cn',
  'ac.cn',
  'com.hk',
  'com.tw',
  'com.sg',
  'com.au',
  'com.br',
  'com.mx',
  'co.uk',
  'org.uk',
  'ac.uk',
  'co.jp',
  'ne.jp',
  'or.jp',
  'co.kr',
])

export function capitalizeFirst(text: string): string {
  if (!text)
    return ''
  return text.charAt(0).toUpperCase() + text.slice(1)
}

/**
 * 从 URL 中解析主域名与子域名前缀（均为小写）：
 * - antigravity.google.com -> { prefix: 'antigravity', domain: 'google' }
 * - https://ai.opendoor.cn -> { prefix: 'ai', domain: 'opendoor' }
 * - www.baidu.com -> { prefix: '', domain: 'baidu' }
 * - www.antigravity.google.com -> { prefix: 'antigravity', domain: 'google' }
 */
export function extractDomainParts(rawUrl?: string): { prefix: string; domain: string } {
  const trimmed = (rawUrl || '').trim()
  if (!trimmed)
    return { prefix: '', domain: '' }

  const normalized = normalizeNavigationUrl(trimmed)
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

  const prefix = prefixParts[0] || ''
  return { prefix, domain }
}

/**
 * 提取链接主域名（含顶级后缀）并首字母大写，用于回填链接简短名称：
 * - https://fast.com/zh/cn -> "Fast.com"
 * - https://speed.cloudflare.com/ -> "Cloudflare.com"
 * - https://www.speedcheck.org/ -> "Speedcheck.org"
 * - https://news.bbc.co.uk/ -> "Bbc.co.uk"
 */
export function extractPrimaryDomainLabel(rawUrl?: string): string {
  const trimmed = (rawUrl || '').trim()
  if (!trimmed)
    return ''

  const normalized = normalizeNavigationUrl(trimmed)
  if (!normalized || normalized.startsWith('/'))
    return ''

  let host = ''
  try {
    const parsed = new URL(normalized)
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:')
      return ''
    host = parsed.hostname.toLowerCase()
  }
  catch {
    return ''
  }

  host = host.replace(/^\[|\]$/g, '').replace(/\.+$/, '')
  if (!host)
    return ''
  if (/^(\d{1,3}\.){3}\d{1,3}$/.test(host) || host.includes(':'))
    return host

  const parts = host.split('.').filter(Boolean)
  if (parts.length === 0)
    return ''
  if (parts.length === 1)
    return capitalizeFirst(parts[0])

  let tldLen = 1
  if (parts.length >= 3) {
    const lastTwo = `${parts[parts.length - 2]}.${parts[parts.length - 1]}`
    if (MULTI_PART_TLDS.has(lastTwo))
      tldLen = 2
  }

  const domainIdx = Math.max(0, parts.length - tldLen - 1)
  return capitalizeFirst(parts.slice(domainIdx).join('.'))
}

const DEFAULT_VIEWPORT_CONTENT = 'width=device-width, initial-scale=1.0, viewport-fit=cover'

// 移动端登录或路由切换后复原浏览器最佳 1.0 视口缩放，防止输入框残留放大状态
export function resetMobileViewportScale(force = false) {
  if (typeof window === 'undefined' || typeof document === 'undefined')
    return

  const active = document.activeElement as HTMLElement | null
  if (active && typeof active.blur === 'function' && (active.tagName === 'INPUT' || active.tagName === 'TEXTAREA' || active.tagName === 'SELECT'))
    active.blur()

  const scale = window.visualViewport?.scale ?? 1
  if (!force && scale <= 1.01)
    return

  const meta = document.querySelector<HTMLMetaElement>('meta[name="viewport"]')
  if (meta) {
    const prev = meta.getAttribute('content') || DEFAULT_VIEWPORT_CONTENT
    meta.setAttribute('content', 'width=device-width, initial-scale=1.0, maximum-scale=1.0, minimum-scale=1.0, viewport-fit=cover')
    window.requestAnimationFrame(() => {
      window.scrollTo(0, 0)
      window.setTimeout(() => {
        meta.setAttribute('content', prev.includes('maximum-scale') ? DEFAULT_VIEWPORT_CONTENT : prev)
      }, 120)
    })
  }
  else {
    window.scrollTo(0, 0)
  }
}
