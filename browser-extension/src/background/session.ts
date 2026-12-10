import type { DetectedPanelTab, LangSetting, PanelSession, ResolvedLang, ThemeMode } from '@/shared/types'
import {
  clearSession,
  getLastPanelOrigin,
  getPreferences,
  getSession,
  setSession,
  updatePreferences,
} from '@/shared/storage'
import { resolveLang } from '@/shared/i18n'
import { sanitizeExtensionSlogan } from '@/shared/slogan'
import { isSupportedPageUrl, normalizePanelOriginInput } from '@/shared/url'
import {
  fetchPanelGlobalSlogan,
  fetchUserPanelRadius,
  loginPanelInstance,
  PanelApiError,
  verifyPanelInstance,
  verifyUserSession,
} from './apiClient'

export interface PairResult {
  connected: boolean
  isNewConnection: boolean
  switched: boolean
  session?: PanelSession
  reason?: string
}

function normalizeThemeFromPanel(raw?: string): ThemeMode | undefined {
  if (raw === 'light' || raw === 'dark')
    return raw
  if (raw === 'system' || raw === 'auto')
    return 'system'
  return undefined
}

function normalizeLangFromPanel(raw?: string): LangSetting | undefined {
  if (raw === 'zh-CN' || raw === 'zh-TW' || raw === 'en-US')
    return raw
  if (raw === 'system' || raw === 'auto')
    return 'system'
  return undefined
}

/**
 * 始终与当前连接的 AnGe-Panel 站点完全同步主题、语言、全局圆角与插件 Slogan 设定。
 */
export async function syncPanelSettingsToPreferences(
  panelTheme?: string,
  panelLanguage?: string,
  panelRadius?: { globalRadiusEnabled?: boolean; globalRadiusPx?: number; extensionSlogan?: string },
): Promise<void> {
  const prefs = await getPreferences()
  const patch: Partial<typeof prefs> = {}

  const nextTheme = normalizeThemeFromPanel(panelTheme)
  if (nextTheme && nextTheme !== prefs.theme) {
    patch.theme = nextTheme
  }

  const nextLang = normalizeLangFromPanel(panelLanguage)
  if (nextLang && nextLang !== prefs.lang) {
    patch.lang = nextLang
  }

  if (typeof panelRadius?.globalRadiusEnabled === 'boolean' && panelRadius.globalRadiusEnabled !== prefs.globalRadiusEnabled) {
    patch.globalRadiusEnabled = panelRadius.globalRadiusEnabled
  }

  if (typeof panelRadius?.globalRadiusPx === 'number' && Number.isFinite(panelRadius.globalRadiusPx)) {
    const clamped = Math.max(0, Math.min(30, Math.round(panelRadius.globalRadiusPx)))
    if (clamped !== prefs.globalRadiusPx) {
      patch.globalRadiusPx = clamped
    }
  }

  if (typeof panelRadius?.extensionSlogan === 'string') {
    const cleaned = sanitizeExtensionSlogan(panelRadius.extensionSlogan)
    if (cleaned !== prefs.extensionSlogan) {
      patch.extensionSlogan = cleaned
    }
  }

  if (Object.keys(patch).length > 0) {
    await updatePreferences(patch)
  }
}

/**
 * 主动探查当前浏览器中匹配已连接 origin 的 AnGe-Panel 标签页，拉取最新主题、语言、圆角与插件 Slogan 设定。
 */
export async function syncPanelSettingsFromOpenTab(origin: string, expectedToken?: string): Promise<void> {
  const normalized = (origin || '').trim().replace(/\/+$/, '')
  if (!normalized)
    return
  try {
    const tabs = await chrome.tabs.query({})
    for (const tab of tabs) {
      if (typeof tab.id !== 'number' || !tab.url)
        continue
      try {
        if (new URL(tab.url).origin !== normalized)
          continue
      }
      catch {
        continue
      }
      try {
        const resp = (await chrome.tabs.sendMessage(tab.id, { type: 'ANGE_SW_PROBE' })) as
          | {
            found?: boolean
            token?: string
            theme?: string
            language?: string
            globalRadiusEnabled?: boolean
            globalRadiusPx?: number
            extensionSlogan?: string
          }
          | undefined
        const sameAccount = !expectedToken || !resp?.token || resp.token.trim() === expectedToken
        if (resp && (resp.theme || resp.language || typeof resp.globalRadiusEnabled === 'boolean' || typeof resp.globalRadiusPx === 'number' || typeof resp.extensionSlogan === 'string')) {
          await syncPanelSettingsToPreferences(
            resp.theme,
            resp.language,
            {
              ...(sameAccount
                ? {
                  globalRadiusEnabled: resp.globalRadiusEnabled,
                  globalRadiusPx: resp.globalRadiusPx,
                }
                : {}),
              extensionSlogan: resp.extensionSlogan,
            },
          )
          return
        }
      }
      catch {
        // ignore tab without content script
      }
    }
  }
  catch {
    // ignore
  }
}

export async function syncPanelRadiusFromServer(session: PanelSession): Promise<{
  globalRadiusEnabled: boolean
  globalRadiusPx: number
} | null> {
  const prefs = await getPreferences()
  const lang = resolveLang(prefs.lang)
  const [radius, globalSlogan] = await Promise.all([
    fetchUserPanelRadius(session, lang),
    fetchPanelGlobalSlogan(session.origin),
  ])
  const patch: Partial<typeof prefs> = {}
  if (radius) {
    patch.globalRadiusEnabled = radius.globalRadiusEnabled
    patch.globalRadiusPx = radius.globalRadiusPx
  }
  if (typeof globalSlogan === 'string') {
    patch.extensionSlogan = globalSlogan
  }
  if (Object.keys(patch).length > 0) {
    await updatePreferences(patch)
  }
  return radius
}

export async function syncPanelUserProfileFromServer(session: PanelSession): Promise<PanelSession> {
  try {
    const user = await verifyUserSession(session.origin, session.token)
    const nextUsername = user.username || session.username
    const nextRole = typeof user.role === 'number' ? user.role : session.role
    if (nextUsername !== session.username || nextRole !== session.role) {
      const updated: PanelSession = {
        ...session,
        userId: user.userId || session.userId,
        username: nextUsername,
        role: nextRole,
      }
      await setSession(updated)
      return updated
    }
    return session
  }
  catch (err) {
    if (err instanceof PanelApiError && err.kind === 'auth')
      throw err
    return session
  }
}

export async function handlePairCandidate(candidate: {
  origin: string
  token: string
  username?: string
  role?: number
  theme?: string
  language?: string
  globalRadiusEnabled?: boolean
  globalRadiusPx?: number
  extensionSlogan?: string
}): Promise<PairResult> {
  const origin = (candidate.origin || '').trim().replace(/\/+$/, '')
  const token = (candidate.token || '').trim()

  if (!isSupportedPageUrl(origin) || !token)
    return { connected: false, isNewConnection: false, switched: false, reason: 'invalid_payload' }

  const existing = await getSession()
  if (existing && existing.origin === origin && existing.token === token) {
    let activeSession = existing
    if (typeof existing.role !== 'number') {
      if (typeof candidate.role === 'number' && Number.isFinite(candidate.role)) {
        activeSession = { ...existing, role: candidate.role }
        await setSession(activeSession)
      }
      else {
        activeSession = await syncPanelUserProfileFromServer(existing).catch(() => existing)
      }
    }
    await syncPanelSettingsToPreferences(candidate.theme, candidate.language, {
      globalRadiusEnabled: candidate.globalRadiusEnabled,
      globalRadiusPx: candidate.globalRadiusPx,
      extensionSlogan: candidate.extensionSlogan,
    })
    return { connected: true, isNewConnection: false, switched: false, session: activeSession }
  }

  try {
    const [panelInfo, user] = await Promise.all([
      verifyPanelInstance(origin),
      verifyUserSession(origin, token),
    ])

    const nextSession: PanelSession = {
      origin,
      token,
      userId: user.userId,
      username: user.username || candidate.username || `User #${user.userId}`,
      role: typeof user.role === 'number' ? user.role : candidate.role,
      connectedAt: Date.now(),
    }

    const isNewConnection = !existing
    const switched = Boolean(existing && (existing.origin !== origin || existing.userId !== user.userId))
    await setSession(nextSession)
    await syncPanelSettingsToPreferences(candidate.theme, candidate.language, {
      globalRadiusEnabled: candidate.globalRadiusEnabled,
      globalRadiusPx: candidate.globalRadiusPx,
      extensionSlogan: panelInfo.extensionSlogan,
    })
    void syncPanelRadiusFromServer(nextSession).catch(() => {})

    return {
      connected: true,
      isNewConnection,
      switched,
      session: nextSession,
    }
  }
  catch (err) {
    const reason = err instanceof PanelApiError ? err.kind : 'verify_failed'
    return { connected: false, isNewConnection: false, switched: false, reason }
  }
}

export async function handleSessionLogout(origin: string): Promise<void> {
  const cleanOrigin = (origin || '').trim().replace(/\/+$/, '')
  const existing = await getSession()
  if (existing && existing.origin === cleanOrigin) {
    await clearSession()
    await updatePreferences({ extensionSlogan: '' })
  }
}

interface TabProbeResponse {
  found?: boolean
  origin?: string
  token?: string
  username?: string
  role?: number
  theme?: string
  language?: string
  globalRadiusEnabled?: boolean
  globalRadiusPx?: number
  extensionSlogan?: string
}

function isLikelyPanelTabForInject(tab: chrome.tabs.Tab, knownOrigins: ReadonlySet<string>): boolean {
  if (!tab.url || !isSupportedPageUrl(tab.url))
    return false
  if (tab.active)
    return true
  const title = (tab.title || '').toLowerCase()
  if (title.includes('ange-panel') || title.includes('sun-panel'))
    return true
  try {
    const parsed = new URL(tab.url)
    if (knownOrigins.has(parsed.origin))
      return true
    const host = parsed.hostname.toLowerCase()
    if (host === 'localhost' || /^(?:\d{1,3}\.){3}\d{1,3}$/.test(host) || Boolean(parsed.port))
      return true
  }
  catch {
    return false
  }
  return false
}

async function tryInjectBridgeScript(tabId: number): Promise<boolean> {
  if (!chrome.scripting?.executeScript)
    return false
  try {
    await chrome.scripting.executeScript({
      target: { tabId },
      files: ['bridge.content.js'],
    })
    return true
  }
  catch {
    return false
  }
}

async function probeTabWithAutoInject(tabId: number, allowInject: boolean): Promise<TabProbeResponse | undefined> {
  try {
    return (await chrome.tabs.sendMessage(tabId, { type: 'ANGE_SW_PROBE' })) as TabProbeResponse | undefined
  }
  catch {
    if (!allowInject)
      return undefined
    const injected = await tryInjectBridgeScript(tabId)
    if (!injected)
      return undefined
    await new Promise(resolve => setTimeout(resolve, 40))
    try {
      return (await chrome.tabs.sendMessage(tabId, { type: 'ANGE_SW_PROBE' })) as TabProbeResponse | undefined
    }
    catch {
      return undefined
    }
  }
}

/**
 * 扩展安装/更新/重载后，自动为已打开的面板标签页热补注入桥接脚本，避免旧标签页断联必须手动刷新网页。
 */
export async function reinjectOpenPanelTabs(): Promise<void> {
  if (!chrome.scripting?.executeScript)
    return
  let tabs: chrome.tabs.Tab[] = []
  try {
    tabs = await chrome.tabs.query({})
  }
  catch {
    return
  }
  const [session, lastOrigin] = await Promise.all([getSession(), getLastPanelOrigin()])
  const knownOrigins = new Set<string>()
  if (session?.origin)
    knownOrigins.add(session.origin.replace(/\/+$/, ''))
  if (lastOrigin)
    knownOrigins.add(lastOrigin.replace(/\/+$/, ''))

  const targets = tabs.filter(t => typeof t.id === 'number' && isLikelyPanelTabForInject(t, knownOrigins)).slice(0, 12)
  await Promise.all(
    targets.map(async (tab) => {
      if (typeof tab.id !== 'number')
        return
      try {
        await chrome.tabs.sendMessage(tab.id, { type: 'ANGE_SW_PROBE' })
      }
      catch {
        await tryInjectBridgeScript(tab.id)
      }
    }),
  )
}

export async function probeOpenTabsForPanel(): Promise<PanelSession | null> {
  const existing = await getSession()
  if (existing)
    return existing

  let tabs: chrome.tabs.Tab[] = []
  try {
    tabs = await chrome.tabs.query({})
  }
  catch {
    return null
  }

  const lastOrigin = await getLastPanelOrigin()
  const knownOrigins = new Set<string>()
  if (lastOrigin)
    knownOrigins.add(lastOrigin.replace(/\/+$/, ''))

  const candidates = tabs
    .filter(t => typeof t.id === 'number' && isSupportedPageUrl(t.url))
    .sort((a, b) => {
      const score = (tab: chrome.tabs.Tab) => {
        let s = 0
        if (tab.active)
          s += 20
        if (lastOrigin && tab.url?.startsWith(lastOrigin))
          s += 10
        if ((tab.title || '').toLowerCase().includes('ange-panel'))
          s += 5
        return s
      }
      return score(b) - score(a)
    })

  let injectBudget = 12
  for (const tab of candidates) {
    if (typeof tab.id !== 'number')
      continue
    const shouldInject = injectBudget > 0 && isLikelyPanelTabForInject(tab, knownOrigins)
    if (shouldInject)
      injectBudget -= 1
    try {
      const resp = await probeTabWithAutoInject(tab.id, shouldInject)
      if (resp?.found && resp.origin && resp.token) {
        const paired = await handlePairCandidate({
          origin: resp.origin,
          token: resp.token,
          username: resp.username,
          role: resp.role,
          theme: resp.theme,
          language: resp.language,
          globalRadiusEnabled: resp.globalRadiusEnabled,
          globalRadiusPx: resp.globalRadiusPx,
          extensionSlogan: resp.extensionSlogan,
        })
        if (paired.connected && paired.session) {
          try {
            await chrome.tabs.sendMessage(tab.id, {
              type: 'ANGE_SW_PAIRED_ACK',
              isNewConnection: paired.isNewConnection,
              switched: paired.switched,
            })
          }
          catch {
            // ignore
          }
          return paired.session
        }
      }
    }
    catch {
      // ignore non-panel tabs
    }
  }

  return await getSession()
}

/**
 * 扫描当前浏览器所有已打开并登录的 AnGe-Panel 标签页，用于设置页一键切换或重新连接站点。
 */
export async function listOpenPanelTabs(): Promise<DetectedPanelTab[]> {
  let tabs: chrome.tabs.Tab[] = []
  try {
    tabs = await chrome.tabs.query({})
  }
  catch {
    return []
  }

  const found: DetectedPanelTab[] = []
  const seen = new Set<string>()

  for (const tab of tabs) {
    if (typeof tab.id !== 'number' || !isSupportedPageUrl(tab.url))
      continue
    try {
      const resp = (await chrome.tabs.sendMessage(tab.id, { type: 'ANGE_SW_PROBE' })) as
        | {
          found?: boolean
          origin?: string
          token?: string
          username?: string
          role?: number
          theme?: string
          language?: string
          globalRadiusEnabled?: boolean
          globalRadiusPx?: number
          extensionSlogan?: string
        }
        | undefined
      if (resp?.found && resp.origin && resp.token) {
        const cleanOrigin = resp.origin.trim().replace(/\/+$/, '')
        const key = `${cleanOrigin}|${resp.token.trim()}`
        if (seen.has(key))
          continue
        seen.add(key)
        found.push({
          tabId: tab.id,
          origin: cleanOrigin,
          token: resp.token.trim(),
          username: (resp.username || '').trim(),
          role: typeof resp.role === 'number' && Number.isFinite(resp.role) ? resp.role : undefined,
          theme: resp.theme,
          language: resp.language,
          globalRadiusEnabled: resp.globalRadiusEnabled,
          globalRadiusPx: resp.globalRadiusPx,
          extensionSlogan: resp.extensionSlogan,
        })
      }
    }
    catch {
      // ignore non-panel tabs
    }
  }

  return found
}

/**
 * 在设置页通过面板地址 + 账号密码手动重新配置并连接 AnGe-Panel 站点。
 */
export async function connectManualPanel(params: {
  origin: string
  username: string
  password: string
  verificationId?: string
  vcode?: string
  lang: ResolvedLang
}): Promise<PanelSession> {
  const cleanOrigin = normalizePanelOriginInput(params.origin)
  if (!cleanOrigin) {
    throw new PanelApiError('business', 'Invalid panel URL')
  }

  const panelInfo = await verifyPanelInstance(cleanOrigin)
  const login = await loginPanelInstance(
    cleanOrigin,
    {
      username: params.username,
      password: params.password,
      verificationId: params.verificationId,
      vcode: params.vcode,
    },
    params.lang,
  )

  const nextSession: PanelSession = {
    origin: cleanOrigin,
    token: login.token,
    userId: login.userId,
    username: login.username,
    role: login.role,
    connectedAt: Date.now(),
  }

  await setSession(nextSession)
  await updatePreferences({ extensionSlogan: panelInfo.extensionSlogan })
  await syncPanelRadiusFromServer(nextSession).catch(() => {})
  return nextSession
}

export async function notifyPanelTabsDataUpdated(
  origin: string,
  detail: { action: 'quick_add' | 'sync_bookmarks'; count: number },
): Promise<void> {
  try {
    const tabs = await chrome.tabs.query({})
    const normalized = origin.replace(/\/+$/, '')
    for (const tab of tabs) {
      if (typeof tab.id !== 'number' || !tab.url)
        continue
      try {
        if (new URL(tab.url).origin === normalized) {
          await chrome.tabs.sendMessage(tab.id, {
            type: 'ANGE_SW_DATA_UPDATED',
            ...detail,
          })
        }
      }
      catch {
        // ignore
      }
    }
  }
  catch {
    // ignore
  }
}
