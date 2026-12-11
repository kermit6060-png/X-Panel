import type {
  GroupType,
  PageToastAction,
  PageToastPayload,
  PageToastVariant,
  PanelGroupWithItems,
  RuntimeRequest,
  SyncDedupMode,
  SyncImportResult,
} from '@/shared/types'
import { resolveLang, translate } from '@/shared/i18n'
import {
  buildContextMenuPlan,
  CTX_NOT_CONNECTED_ID,
  extractToastDisplayHost,
  findDuplicateItemInTypeGroups,
  parseGroupMenuItemId,
  resolveContextSaveTarget,
} from '@/shared/contextMenu'
import {
  clearAutoReloadedVersion,
  clearSession,
  clearUpdateCache,
  getAutoReloadedVersion,
  getGroupsCache,
  getLastPanelOrigin,
  getPreferences,
  getSession,
  setAutoReloadedVersion,
  setGroupsCache,
  updatePreferences,
} from '@/shared/storage'
import {
  isSupportedPageUrl,
} from '@/shared/url'
import { isTrustedExtensionDownloadUrl, normalizeVersion } from '@/shared/update'
import { isAllowedBrowserSettingsUrl } from '@/shared/browserInfo'
import { resolveEffectiveNewTabUrl, shouldRedirectCreatedTab } from '@/shared/newTab'
import {
  POPUP_LIFECYCLE_PORT,
  shouldAutoReloadOnPopupClose,
  type PopupLifecycleMessage,
} from '@/shared/reloadGuard'
import {
  fetchGroupsWithItems,
  fetchSiteFaviconServer,
  importAppendGroups,
  PanelApiError,
  saveItemIcon,
} from './apiClient'
import { resolveBatchIconsForSync, resolveSingleItemIcon } from './iconPipeline'
import {
  connectManualPanel,
  handlePairCandidate,
  handleSessionLogout,
  listOpenPanelTabs,
  notifyPanelTabsDataUpdated,
  probeOpenTabsForPanel,
  reinjectOpenPanelTabs,
  syncPanelRadiusFromServer,
  syncPanelSettingsFromOpenTab,
  syncPanelSettingsToPreferences,
  syncPanelUserProfileFromServer,
} from './session'
import {
  checkExtensionUpdate,
  getInstalledExtensionVersion,
  getValidCachedUpdateInfo,
} from './updateChecker'

const CONTEXT_MENU_BG_REFRESH_TTL_MS = 30_000

let lastMenuSignature = ''
let lastBgMenuFetchAt = 0
let lastActiveTabOrigin = ''
let menuRebuildQueue: Promise<void> = Promise.resolve()

function createContextMenuItem(props: chrome.contextMenus.CreateProperties): Promise<void> {
  return new Promise((resolve) => {
    try {
      chrome.contextMenus.create(props, () => {
        void chrome.runtime.lastError
        resolve()
      })
    }
    catch {
      resolve()
    }
  })
}

async function applyContextMenuPlan(
  plan: ReturnType<typeof buildContextMenuPlan>,
  forceRebuild = false,
): Promise<void> {
  if (!forceRebuild && plan.signature === lastMenuSignature)
    return
  try {
    await chrome.contextMenus.removeAll()
    for (const entry of plan.entries) {
      await createContextMenuItem({
        id: entry.id,
        ...(entry.parentId ? { parentId: entry.parentId } : {}),
        title: entry.title,
        enabled: entry.enabled !== false,
        contexts: entry.contexts,
      })
    }
    lastMenuSignature = plan.signature
  }
  catch {
    // ignore contextMenus rebuild error
  }
}

async function doRebuildContextMenus(options: {
  forceFetch?: boolean
  forceRebuild?: boolean
} = {}): Promise<void> {
  const [prefs, session] = await Promise.all([
    getPreferences(),
    getSession(),
  ])
  const lang = resolveLang(prefs.lang)

  if (!session) {
    const plan = buildContextMenuPlan({
      connected: false,
      lang,
      websiteGroups: [],
      webpageGroups: [],
    })
    await applyContextMenuPlan(plan, options.forceRebuild)
    return
  }

  const cache = await getGroupsCache(session.origin)
  let websiteGroups = cache?.website
  let webpageGroups = cache?.webpage

  const needFetch = Boolean(options.forceFetch) || !websiteGroups || !webpageGroups
  if (needFetch) {
    lastBgMenuFetchAt = Date.now()
    const [webRes, pageRes] = await Promise.allSettled([
      fetchGroupsWithItems(session, 'website', lang),
      fetchGroupsWithItems(session, 'webpage', lang),
    ])

    const webAuthFailed = webRes.status === 'rejected'
      && webRes.reason instanceof PanelApiError
      && webRes.reason.kind === 'auth'
    const pageAuthFailed = pageRes.status === 'rejected'
      && pageRes.reason instanceof PanelApiError
      && pageRes.reason.kind === 'auth'

    if (webAuthFailed || pageAuthFailed) {
      await clearSession()
      const disconnectedPlan = buildContextMenuPlan({
        connected: false,
        lang,
        websiteGroups: [],
        webpageGroups: [],
      })
      await applyContextMenuPlan(disconnectedPlan, true)
      return
    }

    let updated = false
    if (webRes.status === 'fulfilled') {
      websiteGroups = webRes.value
      updated = true
    }
    if (pageRes.status === 'fulfilled') {
      webpageGroups = pageRes.value
      updated = true
    }

    if (updated) {
      const latestCache = (await getGroupsCache(session.origin)) || {
        origin: session.origin,
        updatedAt: Date.now(),
      }
      await setGroupsCache({
        ...latestCache,
        origin: session.origin,
        ...(websiteGroups ? { website: websiteGroups } : {}),
        ...(webpageGroups ? { webpage: webpageGroups } : {}),
        updatedAt: Date.now(),
      })
    }
  }

  const plan = buildContextMenuPlan({
    connected: true,
    lang,
    websiteGroups: websiteGroups || [],
    webpageGroups: webpageGroups || [],
  })
  await applyContextMenuPlan(plan, options.forceRebuild)
}

function rebuildContextMenus(options: {
  forceFetch?: boolean
  forceRebuild?: boolean
} = {}): Promise<void> {
  const next = menuRebuildQueue
    .catch(() => {})
    .then(() => doRebuildContextMenus(options))
  menuRebuildQueue = next.catch(() => {})
  return next
}

async function maybeRefreshContextMenusInBackground(forceFromPanelSwitch = false): Promise<void> {
  const now = Date.now()
  if (!forceFromPanelSwitch && now - lastBgMenuFetchAt < CONTEXT_MENU_BG_REFRESH_TTL_MS)
    return
  const session = await getSession()
  if (!session)
    return
  if (!forceFromPanelSwitch) {
    const cache = await getGroupsCache(session.origin)
    if (cache?.website && cache?.webpage && now - cache.updatedAt < CONTEXT_MENU_BG_REFRESH_TTL_MS) {
      lastBgMenuFetchAt = cache.updatedAt
      if (!lastMenuSignature) {
        await rebuildContextMenus({ forceFetch: false })
      }
      return
    }
  }
  lastBgMenuFetchAt = now
  await rebuildContextMenus({ forceFetch: true })
}

async function flashBadge(text: string, color: string, tabId?: number): Promise<void> {
  try {
    await chrome.action.setBadgeBackgroundColor({ color, tabId })
    await chrome.action.setBadgeText({ text, tabId })
    setTimeout(() => {
      chrome.action.setBadgeText({ text: '', tabId }).catch(() => {})
    }, 2200)
  }
  catch {
    // ignore
  }
}

async function sendPageToastToTab(
  tabId: number | undefined,
  tabUrl: string | undefined,
  payload: PageToastPayload,
): Promise<boolean> {
  if (typeof tabId !== 'number')
    return false
  if (tabUrl && !isSupportedPageUrl(tabUrl))
    return false

  try {
    const resp = (await chrome.tabs.sendMessage(tabId, {
      type: 'ANGE_SW_PAGE_TOAST',
      payload,
    })) as { ok?: boolean } | undefined
    if (resp?.ok)
      return true
  }
  catch {
    // 旧标签页在安装/重载扩展前已打开，按需热补注入内容脚本后重试一次
    if (!chrome.scripting?.executeScript)
      return false
    try {
      await chrome.scripting.executeScript({
        target: { tabId },
        files: ['bridge.content.js'],
      })
      await new Promise(resolve => setTimeout(resolve, 45))
      const retryResp = (await chrome.tabs.sendMessage(tabId, {
        type: 'ANGE_SW_PAGE_TOAST',
        payload,
      })) as { ok?: boolean } | undefined
      return Boolean(retryResp?.ok)
    }
    catch {
      return false
    }
  }
  return false
}

async function notifyTabToast(params: {
  tabId?: number
  tabUrl?: string
  id: string
  variant: PageToastVariant
  message: string
  detail?: string
  actionLabel?: string
  action?: PageToastAction
  durationMs?: number
  fallbackBadge?: boolean
}): Promise<boolean> {
  const prefs = await getPreferences()
  const lang = resolveLang(prefs.lang)
  const shown = await sendPageToastToTab(params.tabId, params.tabUrl, {
    id: params.id,
    variant: params.variant,
    message: params.message,
    detail: params.detail,
    theme: prefs.theme,
    globalRadiusEnabled: prefs.globalRadiusEnabled,
    globalRadiusPx: prefs.globalRadiusPx,
    durationMs: params.durationMs,
    actionLabel: params.actionLabel,
    action: params.action,
    dismissLabel: translate(lang, 'toastDismissAria'),
  })

  if (!shown && params.fallbackBadge !== false && params.variant !== 'loading') {
    const badgeText = params.variant === 'success' ? '✓' : '!'
    const badgeColor = params.variant === 'success'
      ? '#15803D'
      : params.variant === 'warning'
        ? '#B45309'
        : '#B91C1C'
    await flashBadge(badgeText, badgeColor, params.tabId)
  }
  return shown
}

async function openPanelTabFallback(): Promise<void> {
  const target = (await getSession())?.origin || (await getLastPanelOrigin())
  if (target && isSupportedPageUrl(target)) {
    await chrome.tabs.create({ url: target }).catch(() => {})
  }
}

async function getGroupsWithCache(
  groupType: GroupType,
  forceRefresh = false,
): Promise<PanelGroupWithItems[]> {
  const session = await getSession()
  if (!session)
    throw new PanelApiError('auth', 'Not connected')

  const prefs = await getPreferences()
  const lang = resolveLang(prefs.lang)

  if (!forceRefresh) {
    const cache = await getGroupsCache(session.origin)
    const cached = cache?.[groupType]
    if (cached && cache && Date.now() - cache.updatedAt < 15_000)
      return cached
  }

  try {
    const list = await fetchGroupsWithItems(session, groupType, lang)
    const prev = (await getGroupsCache(session.origin)) || { origin: session.origin, updatedAt: Date.now() }
    await setGroupsCache({
      ...prev,
      origin: session.origin,
      [groupType]: list,
      updatedAt: Date.now(),
    })
    return list
  }
  catch (err) {
    if (err instanceof PanelApiError && err.kind === 'auth')
      await clearSession()
    throw err
  }
}

async function handleContextMenuNotConnectedClick(tab?: chrome.tabs.Tab): Promise<void> {
  const prefs = await getPreferences()
  const lang = resolveLang(prefs.lang)
  const toastId = `ctx-connect-${Date.now()}`

  const probed = await probeOpenTabsForPanel()
  if (probed) {
    await rebuildContextMenus({ forceFetch: true })
    await notifyTabToast({
      tabId: tab?.id,
      tabUrl: tab?.url,
      id: toastId,
      variant: 'success',
      message: translate(lang, 'toastConnectedRefresh'),
    })
    return
  }

  const shown = await notifyTabToast({
    tabId: tab?.id,
    tabUrl: tab?.url,
    id: toastId,
    variant: 'error',
    message: translate(lang, 'toastNotConnected'),
    actionLabel: translate(lang, 'toastOpenPanelBtn'),
    action: 'open_panel',
  })
  if (!shown) {
    await openPanelTabFallback()
  }
}

async function handleContextMenuQuickSave(
  targetType: GroupType,
  targetGroupId: number,
  info: chrome.contextMenus.OnClickData,
  tab?: chrome.tabs.Tab,
): Promise<void> {
  const prefs = await getPreferences()
  const lang = resolveLang(prefs.lang)
  const toastId = `ctx-save-${Date.now()}-${targetGroupId}`
  const typeLabel = translate(lang, targetType === 'website' ? 'websiteNav' : 'webpageFav')

  const session = (await getSession()) || (await probeOpenTabsForPanel())
  if (!session) {
    void rebuildContextMenus()
    await notifyTabToast({
      tabId: tab?.id,
      tabUrl: tab?.url,
      id: toastId,
      variant: 'error',
      message: translate(lang, 'toastNotConnected'),
      actionLabel: translate(lang, 'toastOpenPanelBtn'),
      action: 'open_panel',
    })
    return
  }

  const target = resolveContextSaveTarget(targetType, {
    linkUrl: info.linkUrl,
    pageUrl: info.pageUrl,
    tabUrl: tab?.url,
    selectionText: info.selectionText,
    tabTitle: tab?.title,
  })
  if (!target) {
    await notifyTabToast({
      tabId: tab?.id,
      tabUrl: tab?.url,
      id: toastId,
      variant: 'warning',
      message: translate(lang, 'toastUnsupportedPage'),
    })
    return
  }

  let finished = false
  let loadingTimer: ReturnType<typeof setTimeout> | null = null
  const clearLoadingTimer = () => {
    finished = true
    if (loadingTimer !== null) {
      clearTimeout(loadingTimer)
      loadingTimer = null
    }
  }

  try {
    let groups = await getGroupsWithCache(targetType, false)
    if (!groups.some(g => g.id === targetGroupId)) {
      groups = await getGroupsWithCache(targetType, true)
    }

    const chosenGroup = groups.find(g => g.id === targetGroupId)
    if (!chosenGroup) {
      void rebuildContextMenus({ forceFetch: true })
      await notifyTabToast({
        tabId: tab?.id,
        tabUrl: tab?.url,
        id: toastId,
        variant: 'warning',
        message: translate(lang, 'toastGroupMissing'),
      })
      return
    }

    const duplicate = findDuplicateItemInTypeGroups(targetType, target.finalUrl, groups)
    if (duplicate) {
      await notifyTabToast({
        tabId: tab?.id,
        tabUrl: tab?.url,
        id: toastId,
        variant: 'warning',
        message: translate(lang, 'toastDuplicateInTypeGroup', {
          type: typeLabel,
          group: duplicate.group.title,
        }),
        detail: target.displayHost,
      })
      return
    }

    loadingTimer = setTimeout(() => {
      loadingTimer = null
      if (finished)
        return
      void notifyTabToast({
        tabId: tab?.id,
        tabUrl: tab?.url,
        id: toastId,
        variant: 'loading',
        message: translate(lang, 'toastSaving', { group: chosenGroup.title }),
        fallbackBadge: false,
      })
    }, 150)

    const icon = await resolveSingleItemIcon(session, {
      title: target.title,
      url: target.finalUrl,
      favIconUrl: info.linkUrl ? undefined : tab?.favIconUrl,
      lang,
    })

    await saveItemIcon(
      session,
      {
        id: 0,
        title: target.title,
        url: target.finalUrl,
        itemIconGroupId: chosenGroup.id,
        icon,
        openMethod: 2,
      },
      lang,
    )

    clearLoadingTimer()

    await updatePreferences({
      lastTargetType: targetType,
      ...(targetType === 'website'
        ? { lastWebsiteGroupId: chosenGroup.id }
        : { lastWebpageGroupId: chosenGroup.id }),
    })

    void getGroupsWithCache(targetType, true).catch(() => {})
    void notifyPanelTabsDataUpdated(session.origin, { action: 'quick_add', count: 1 })
    await notifyTabToast({
      tabId: tab?.id,
      tabUrl: tab?.url,
      id: toastId,
      variant: 'success',
      message: translate(lang, 'toastSavedInTypeGroup', {
        type: typeLabel,
        group: chosenGroup.title,
      }),
      detail: target.displayHost,
    })
  }
  catch (err) {
    clearLoadingTimer()
    if (err instanceof PanelApiError && err.kind === 'auth') {
      await clearSession()
      void rebuildContextMenus()
      await notifyTabToast({
        tabId: tab?.id,
        tabUrl: tab?.url,
        id: toastId,
        variant: 'error',
        message: translate(lang, 'errSessionExpired'),
        actionLabel: translate(lang, 'toastOpenPanelBtn'),
        action: 'open_panel',
      })
      return
    }

    if (err instanceof PanelApiError && err.kind === 'business') {
      if (/group no access/i.test(err.message)) {
        void rebuildContextMenus({ forceFetch: true })
        await notifyTabToast({
          tabId: tab?.id,
          tabUrl: tab?.url,
          id: toastId,
          variant: 'warning',
          message: translate(lang, 'toastGroupMissing'),
        })
        return
      }
      if (/已存在|重复|duplicate/i.test(err.message)) {
        const refreshed = await getGroupsWithCache(targetType, true).catch(() => [])
        const dup = findDuplicateItemInTypeGroups(targetType, target.finalUrl, refreshed)
        await notifyTabToast({
          tabId: tab?.id,
          tabUrl: tab?.url,
          id: toastId,
          variant: 'warning',
          message: dup
            ? translate(lang, 'toastDuplicateInTypeGroup', { type: typeLabel, group: dup.group.title })
            : err.message,
          detail: target.displayHost,
        })
        return
      }
      await notifyTabToast({
        tabId: tab?.id,
        tabUrl: tab?.url,
        id: toastId,
        variant: 'error',
        message: err.message || translate(lang, 'errUnknown'),
      })
      return
    }

    const message = err instanceof PanelApiError && err.kind === 'network'
      ? translate(lang, 'errNetwork')
      : (err instanceof Error && err.message ? err.message : translate(lang, 'errUnknown'))
    await notifyTabToast({
      tabId: tab?.id,
      tabUrl: tab?.url,
      id: toastId,
      variant: 'error',
      message,
    })
  }
}

chrome.runtime.onInstalled.addListener(() => {
  void clearAutoReloadedVersion().catch(() => {})
  void rebuildContextMenus({ forceFetch: true, forceRebuild: true })
  void reinjectOpenPanelTabs().finally(() => {
    void probeOpenTabsForPanel().then(() => rebuildContextMenus({ forceFetch: true }))
  })
})

chrome.runtime.onStartup.addListener(() => {
  void rebuildContextMenus({ forceFetch: true, forceRebuild: true })
  void probeOpenTabsForPanel().then(() => rebuildContextMenus({ forceFetch: true }))
})

chrome.tabs.onActivated.addListener((activeInfo) => {
  void (async () => {
    const prevOrigin = lastActiveTabOrigin
    let nextOrigin = ''
    try {
      const tab = await chrome.tabs.get(activeInfo.tabId)
      if (tab?.url && isSupportedPageUrl(tab.url)) {
        nextOrigin = new URL(tab.url).origin
      }
    }
    catch {
      // ignore
    }
    lastActiveTabOrigin = nextOrigin
    const session = await getSession()
    const leftPanelTab = Boolean(session && prevOrigin && prevOrigin === session.origin && nextOrigin !== session.origin)
    await maybeRefreshContextMenusInBackground(leftPanelTab)
  })()
})

chrome.windows.onFocusChanged.addListener((windowId) => {
  if (windowId !== chrome.windows.WINDOW_ID_NONE) {
    void maybeRefreshContextMenusInBackground()
  }
})

// 方案 A：动态监听新建空白页签，开启「新建页签打开」时原地跳转至当前面板或用户指定页面
chrome.tabs.onCreated.addListener((tab) => {
  if (!shouldRedirectCreatedTab(tab) || typeof tab.id !== 'number')
    return
  const tabId = tab.id
  void (async () => {
    try {
      const [prefs, session, lastPanelOrigin] = await Promise.all([
        getPreferences(),
        getSession(),
        getLastPanelOrigin(),
      ])
      const targetUrl = resolveEffectiveNewTabUrl({
        enabled: prefs.newTabEnabled,
        customUrl: prefs.newTabUrl,
        sessionOrigin: session?.origin || '',
        lastPanelOrigin,
      })
      if (!targetUrl)
        return
      await chrome.tabs.update(tabId, { url: targetUrl })
    }
    catch {
      // 忽略标签页已关闭等瞬态异常
    }
  })()
})

chrome.runtime.onConnect.addListener((port) => {
  if (port.name !== POPUP_LIFECYCLE_PORT)
    return

  let armedTargetVersion = ''

  port.onMessage.addListener((rawMsg: unknown) => {
    const msg = rawMsg as PopupLifecycleMessage | null
    if (!msg || typeof msg !== 'object')
      return
    if (msg.type === 'ARM_RELOAD_ON_CLOSE') {
      armedTargetVersion = normalizeVersion(msg.targetVersion || '')
    }
    else if (msg.type === 'CANCEL_ARMED_RELOAD') {
      armedTargetVersion = ''
    }
  })

  port.onDisconnect.addListener(() => {
    const targetVersion = armedTargetVersion
    armedTargetVersion = ''
    if (!targetVersion)
      return

    void (async () => {
      try {
        const runtimeVersion = getInstalledExtensionVersion()
        const lastAutoReloadedVersion = await getAutoReloadedVersion()
        if (!shouldAutoReloadOnPopupClose({
          pendingVersion: targetVersion,
          runtimeVersion,
          lastAutoReloadedVersion,
        })) {
          return
        }
        // 先写入已自动重载标记与清理旧更新缓存，再延迟静默重载，确保同一版本最多自动触发一次
        await setAutoReloadedVersion(targetVersion)
        await clearUpdateCache().catch(() => {})
        setTimeout(() => {
          try {
            chrome.runtime.reload()
          }
          catch {
            // ignore reload throttle error
          }
        }, 120)
      }
      catch {
        // ignore silent auto-reload failure
      }
    })()
  })
})

chrome.storage.onChanged.addListener((changes, areaName) => {
  if (areaName !== 'local')
    return
  if (changes.ange_panel_session) {
    const hasSession = Boolean(changes.ange_panel_session.newValue)
    void rebuildContextMenus({ forceFetch: hasSession })
    return
  }
  if (changes.ange_panel_groups_cache || changes.ange_panel_preferences) {
    void rebuildContextMenus({ forceFetch: false })
  }
})

chrome.contextMenus.onClicked.addListener((info, tab) => {
  if (info.menuItemId === CTX_NOT_CONNECTED_ID) {
    void handleContextMenuNotConnectedClick(tab)
    return
  }
  const parsed = parseGroupMenuItemId(info.menuItemId)
  if (parsed) {
    void handleContextMenuQuickSave(parsed.groupType, parsed.groupId, info, tab)
  }
})

async function dispatchMessage(msg: RuntimeRequest): Promise<unknown> {
  switch (msg.type) {
    case 'PAIR_CANDIDATE': {
      return await handlePairCandidate({
        origin: msg.origin,
        token: msg.token,
        username: msg.username,
        role: msg.role,
        theme: msg.theme,
        language: msg.language,
        globalRadiusEnabled: msg.globalRadiusEnabled,
        globalRadiusPx: msg.globalRadiusPx,
        extensionSlogan: msg.extensionSlogan,
      })
    }

    case 'PANEL_SETTINGS_SYNC': {
      const session = await getSession()
      const cleanOrigin = (msg.origin || '').trim().replace(/\/+$/, '')
      if (session && session.origin === cleanOrigin) {
        await syncPanelSettingsToPreferences(msg.theme, msg.language, {
          globalRadiusEnabled: msg.globalRadiusEnabled,
          globalRadiusPx: msg.globalRadiusPx,
          extensionSlogan: msg.extensionSlogan,
        })
      }
      return { ok: true }
    }

    case 'SESSION_LOGOUT': {
      await handleSessionLogout(msg.origin)
      return { ok: true }
    }

    case 'DISCONNECT_SESSION': {
      await clearSession()
      await updatePreferences({ extensionSlogan: '' })
      return { ok: true }
    }

    case 'GET_STATE': {
      const [session, lastPanelOrigin, preferences, updateInfo] = await Promise.all([
        getSession(),
        getLastPanelOrigin(),
        getPreferences(),
        getValidCachedUpdateInfo(),
      ])
      return { ok: true, session, lastPanelOrigin, preferences, updateInfo }
    }

    case 'PROBE_OPEN_TABS': {
      const session = await probeOpenTabsForPanel()
      const [lastPanelOrigin, preferences] = await Promise.all([
        getLastPanelOrigin(),
        getPreferences(),
      ])
      return { ok: true, session, lastPanelOrigin, preferences }
    }

    case 'LIST_OPEN_PANEL_TABS': {
      const candidates = await listOpenPanelTabs()
      return { ok: true, candidates }
    }

    case 'SWITCH_TO_DETECTED_PANEL': {
      const paired = await handlePairCandidate({
        origin: msg.origin,
        token: msg.token,
        username: msg.username,
        role: msg.role,
        theme: msg.theme,
        language: msg.language,
        globalRadiusEnabled: msg.globalRadiusEnabled,
        globalRadiusPx: msg.globalRadiusPx,
        extensionSlogan: msg.extensionSlogan,
      })
      if (!paired.connected || !paired.session) {
        throw new PanelApiError('auth', paired.reason || 'Failed to verify panel session')
      }
      await syncPanelRadiusFromServer(paired.session).catch(() => {})
      const [lastPanelOrigin, preferences] = await Promise.all([
        getLastPanelOrigin(),
        getPreferences(),
      ])
      return { ok: true, session: paired.session, lastPanelOrigin, preferences }
    }

    case 'CONNECT_MANUAL_PANEL': {
      const prefs = await getPreferences()
      const lang = resolveLang(prefs.lang)
      const session = await connectManualPanel({
        origin: msg.origin,
        username: msg.username,
        password: msg.password,
        verificationId: msg.verificationId,
        vcode: msg.vcode,
        lang,
      })
      const [lastPanelOrigin, preferences] = await Promise.all([
        getLastPanelOrigin(),
        getPreferences(),
      ])
      return { ok: true, session, lastPanelOrigin, preferences }
    }

    case 'OPEN_PANEL_TAB': {
      const target = msg.origin || (await getSession())?.origin || (await getLastPanelOrigin())
      if (target && isSupportedPageUrl(target)) {
        await chrome.tabs.create({ url: target })
        return { ok: true }
      }
      return { ok: false }
    }

    case 'CHECK_EXTENSION_UPDATE': {
      try {
        const updateInfo = await checkExtensionUpdate(Boolean(msg.force))
        return { ok: true, updateInfo }
      }
      catch (err) {
        throw new PanelApiError('network', err instanceof Error ? err.message : 'Update check failed')
      }
    }

    case 'OPEN_EXTENSION_DOWNLOAD': {
      const target = (msg.url || '').trim()
      if (target && isTrustedExtensionDownloadUrl(target)) {
        await chrome.tabs.create({ url: target })
        return { ok: true }
      }
      return { ok: false }
    }

    case 'OPEN_BROWSER_SETTINGS': {
      const target = (msg.url || '').trim()
      const fallback = (msg.fallbackUrl || '').trim()
      if (target && isAllowedBrowserSettingsUrl(target)) {
        try {
          await chrome.tabs.create({ url: target })
          return { ok: true }
        }
        catch {
          if (fallback && fallback !== target && isAllowedBrowserSettingsUrl(fallback)) {
            try {
              await chrome.tabs.create({ url: fallback })
              return { ok: true }
            }
            catch {
              return { ok: false }
            }
          }
        }
      }
      else if (fallback && isAllowedBrowserSettingsUrl(fallback)) {
        try {
          await chrome.tabs.create({ url: fallback })
          return { ok: true }
        }
        catch {
          return { ok: false }
        }
      }
      return { ok: false }
    }

    case 'FETCH_GROUPS': {
      const groups = await getGroupsWithCache(msg.groupType, Boolean(msg.forceRefresh))
      return { ok: true, groups }
    }

    case 'FETCH_PANEL_APPEARANCE': {
      const session = await getSession()
      if (!session)
        return { ok: false }
      try {
        await syncPanelSettingsFromOpenTab(session.origin, session.token)
        const [radius, refreshedSession] = await Promise.all([
          syncPanelRadiusFromServer(session),
          syncPanelUserProfileFromServer(session),
        ])
        const preferences = await getPreferences()
        return { ok: true, radius, preferences, session: refreshedSession }
      }
      catch (err) {
        if (err instanceof PanelApiError && err.kind === 'auth')
          await clearSession()
        throw err
      }
    }

    case 'FETCH_SITE_TITLE': {
      const session = await getSession()
      if (!session)
        throw new PanelApiError('auth', 'Not connected')
      const prefs = await getPreferences()
      const lang = resolveLang(prefs.lang)
      try {
        const info = await fetchSiteFaviconServer(session, msg.url, lang)
        return { ok: true, pageTitle: info?.pageTitle || '' }
      }
      catch (err) {
        if (err instanceof PanelApiError && err.kind === 'auth')
          await clearSession()
        throw err
      }
    }

    case 'QUICK_ADD_ITEM': {
      const session = await getSession()
      if (!session)
        throw new PanelApiError('auth', 'Not connected')
      const prefs = await getPreferences()
      const lang = resolveLang(prefs.lang)
      const { payload } = msg

      try {
        const icon = await resolveSingleItemIcon(session, {
          title: payload.title,
          url: payload.url,
          favIconUrl: payload.favIconUrl,
          lang,
        })

        const saved = await saveItemIcon(
          session,
          {
            id: 0,
            title: payload.title,
            url: payload.url,
            itemIconGroupId: payload.groupId,
            icon,
            openMethod: 2,
          },
          lang,
        )

        await updatePreferences({
          lastTargetType: payload.targetType,
          ...(payload.targetType === 'website'
            ? { lastWebsiteGroupId: payload.groupId }
            : { lastWebpageGroupId: payload.groupId }),
        })

        const cache = await getGroupsCache(session.origin)
        const groupTitle = cache?.[payload.targetType]?.find(g => g.id === payload.groupId)?.title || ''
        const typeLabel = translate(lang, payload.targetType === 'website' ? 'websiteNav' : 'webpageFav')
        let toastShown = false
        if (typeof payload.tabId === 'number') {
          const tab = await chrome.tabs.get(payload.tabId).catch(() => undefined)
          toastShown = await notifyTabToast({
            tabId: payload.tabId,
            tabUrl: tab?.url,
            id: `popup-save-${Date.now()}-${payload.groupId}`,
            variant: 'success',
            message: groupTitle
              ? translate(lang, 'toastSavedInTypeGroup', { type: typeLabel, group: groupTitle })
              : translate(lang, 'savedSuccess', { group: typeLabel }),
            detail: extractToastDisplayHost(payload.url),
            fallbackBadge: false,
          })
        }

        void getGroupsWithCache(payload.targetType, true).catch(() => {})
        void notifyPanelTabsDataUpdated(session.origin, { action: 'quick_add', count: 1 })

        return { ok: true, item: saved, toastShown }
      }
      catch (err) {
        if (err instanceof PanelApiError && err.kind === 'auth')
          await clearSession()
        throw err
      }
    }

    case 'SYNC_BOOKMARK_FOLDERS': {
      const session = await getSession()
      if (!session)
        throw new PanelApiError('auth', 'Not connected')
      const prefs = await getPreferences()
      const lang = resolveLang(prefs.lang)

      try {
        const targetType: GroupType = msg.payload.targetType === 'webpage' ? 'webpage' : 'website'
        const dedupMode: SyncDedupMode = msg.payload.dedupMode === 'url' ? 'url' : 'domain'
        const allItems = msg.payload.folders.flatMap(f => f.items)
        const { iconsByUrl, uploadedCount, textFallbackCount } = await resolveBatchIconsForSync(
          session,
          allItems,
          lang,
        )

        const importGroups = msg.payload.folders
          .filter(f => f.items.length > 0)
          .map(f => ({
            title: f.title,
            icon: 'lucide:folder',
            groupType: targetType,
            isPrivate: false,
            items: f.items.map(it => ({
              title: it.title,
              url: it.url,
              openMethod: 2,
              icon: iconsByUrl.get(it.url)!,
            })),
          }))

        const stats = await importAppendGroups(session, importGroups, lang, dedupMode)
        await updatePreferences({ lastBookmarkSource: msg.payload.sourceKey })
        void getGroupsWithCache(targetType, true).catch(() => {})
        if (stats.items > 0) {
          void notifyPanelTabsDataUpdated(session.origin, {
            action: 'sync_bookmarks',
            count: stats.items,
          })
        }

        const result: SyncImportResult = {
          groups: stats.groups,
          items: stats.items,
          skippedItems: stats.skippedItems,
          uploadedIcons: uploadedCount,
          textFallbackIcons: textFallbackCount,
        }
        return { ok: true, result }
      }
      catch (err) {
        if (err instanceof PanelApiError && err.kind === 'auth')
          await clearSession()
        throw err
      }
    }
  }
}

chrome.runtime.onMessage.addListener((msg: RuntimeRequest, _sender, sendResponse) => {
  if (!msg || typeof msg !== 'object' || typeof msg.type !== 'string')
    return false

  dispatchMessage(msg)
    .then(data => sendResponse(data))
    .catch((err) => {
      if (err instanceof PanelApiError) {
        sendResponse({
          ok: false,
          errorKind: err.kind,
          errorCode: err.code,
          errorData: err.data,
          error: err.message,
        })
      }
      else {
        sendResponse({
          ok: false,
          errorKind: 'business',
          error: err instanceof Error ? err.message : 'Unknown error',
        })
      }
    })

  return true
})
