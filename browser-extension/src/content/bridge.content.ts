import { BRIDGE_CHANNEL, BRIDGE_VERSION, type PageToastPayload } from '@/shared/types'
import { sanitizeExtensionSlogan } from '@/shared/slogan'
import { showInPageToast } from './pageToast'

const AUTH_KEY = 'AUTH_TOKEN'
const APP_SETTING_KEY = 'appSetting'
const PANEL_STORAGE_KEY = 'panelStorage'

interface LocalAuthSnapshot {
  token: string
  username: string
  role?: number
}

interface LocalAppSettingSnapshot {
  theme: 'system' | 'light' | 'dark'
  language: 'system' | 'zh-CN' | 'zh-TW' | 'en-US'
  extensionSlogan: string
}

interface LocalRadiusSnapshot {
  globalRadiusEnabled?: boolean
  globalRadiusPx?: number
}

function readLegacyLocalAuth(): LocalAuthSnapshot | null {
  try {
    const raw = window.localStorage.getItem(AUTH_KEY)
    if (!raw)
      return null
    const parsed = JSON.parse(raw) as {
      expire?: number | null
      data?: { token?: string; userInfo?: { name?: string; username?: string; role?: number } }
    }
    if (!parsed || typeof parsed !== 'object')
      return null
    if (typeof parsed.expire === 'number' && parsed.expire < Date.now())
      return null
    const token = typeof parsed.data?.token === 'string' ? parsed.data.token.trim() : ''
    if (!token)
      return null
    const userInfo = parsed.data?.userInfo
    return {
      token,
      username: String(userInfo?.name || userInfo?.username || ''),
      role: typeof userInfo?.role === 'number' && Number.isFinite(userInfo.role) ? userInfo.role : undefined,
    }
  }
  catch {
    return null
  }
}

function readLocalAppSetting(): LocalAppSettingSnapshot {
  try {
    const raw = window.localStorage.getItem(APP_SETTING_KEY)
    if (!raw)
      return { theme: 'system', language: 'system', extensionSlogan: '' }
    const parsed = JSON.parse(raw) as {
      data?: { theme?: string; language?: string; extensionSlogan?: unknown }
      theme?: string
      language?: string
      extensionSlogan?: unknown
    }
    const data = parsed?.data && typeof parsed.data === 'object' ? parsed.data : parsed
    const rawTheme = data?.theme
    const rawLang = data?.language
    return {
      theme: rawTheme === 'light' || rawTheme === 'dark' ? rawTheme : 'system',
      language: rawLang === 'zh-CN' || rawLang === 'zh-TW' || rawLang === 'en-US' ? rawLang : 'system',
      extensionSlogan: sanitizeExtensionSlogan(data?.extensionSlogan),
    }
  }
  catch {
    return { theme: 'system', language: 'system', extensionSlogan: '' }
  }
}

function readLocalPanelRadius(): LocalRadiusSnapshot {
  try {
    const raw = window.localStorage.getItem(PANEL_STORAGE_KEY)
    if (!raw)
      return {}
    const parsed = JSON.parse(raw) as {
      data?: { panelConfig?: { globalRadiusEnabled?: unknown; globalRadiusPx?: unknown } }
      panelConfig?: { globalRadiusEnabled?: unknown; globalRadiusPx?: unknown }
    }
    const cfg = parsed?.data?.panelConfig || parsed?.panelConfig
    if (!cfg || typeof cfg !== 'object')
      return {}
    const out: LocalRadiusSnapshot = {}
    if (typeof cfg.globalRadiusEnabled === 'boolean')
      out.globalRadiusEnabled = cfg.globalRadiusEnabled
    if (typeof cfg.globalRadiusPx === 'number' && Number.isFinite(cfg.globalRadiusPx))
      out.globalRadiusPx = Math.max(0, Math.min(30, Math.round(cfg.globalRadiusPx)))
    return out
  }
  catch {
    return {}
  }
}

function isCandidateAnGePanelPage(): boolean {
  if (document.querySelector('meta[name="ange-panel-app"]'))
    return true
  if (document.getElementById('app') && readLegacyLocalAuth() !== null)
    return true
  return false
}

function postToPage(payload: Record<string, unknown>): void {
  try {
    window.postMessage(
      { channel: BRIDGE_CHANNEL, v: BRIDGE_VERSION, ...payload },
      window.location.origin,
    )
  }
  catch {
    // ignore
  }
}

function isExtensionContextValid(): boolean {
  try {
    return typeof chrome !== 'undefined' && Boolean(chrome.runtime?.id)
  }
  catch {
    return false
  }
}

const CONTENT_BRIDGE_GUARD = '__ANGE_PANEL_CONTENT_BRIDGE_ACTIVE__'
const PAGE_TOAST_GUARD = '__ANGE_PANEL_PAGE_TOAST_LISTENER_ACTIVE__'

function initPageToastListener(): void {
  if (!isExtensionContextValid())
    return
  const win = window as unknown as Record<string, unknown>
  if (win[PAGE_TOAST_GUARD])
    return
  win[PAGE_TOAST_GUARD] = true

  try {
    chrome.runtime.onMessage.addListener((msg, _sender, sendResponse) => {
      if (!isExtensionContextValid()) {
        delete win[PAGE_TOAST_GUARD]
        return false
      }
      if (!msg || typeof msg !== 'object' || msg.type !== 'ANGE_SW_PAGE_TOAST')
        return false

      const payload = msg.payload as PageToastPayload | undefined
      if (!payload || typeof payload.message !== 'string') {
        try {
          sendResponse({ ok: false })
        }
        catch {
          // ignore
        }
        return false
      }

      const shown = showInPageToast(payload, (action) => {
        if (!isExtensionContextValid())
          return
        if (action === 'open_panel') {
          try {
            chrome.runtime.sendMessage({ type: 'OPEN_PANEL_TAB' }, () => {
              void chrome.runtime.lastError
            })
          }
          catch {
            // ignore
          }
        }
      })

      try {
        sendResponse({ ok: shown })
      }
      catch {
        // ignore
      }
      return false
    })
  }
  catch {
    delete win[PAGE_TOAST_GUARD]
  }
}

function initBridge(): void {
  if (!isCandidateAnGePanelPage() || !isExtensionContextValid())
    return
  const win = window as unknown as Record<string, unknown>
  if (win[CONTENT_BRIDGE_GUARD])
    return
  win[CONTENT_BRIDGE_GUARD] = true

  let tornDown = false

  function getExtensionVersion(): string {
    try {
      return chrome.runtime.getManifest?.().version || '1.0.2'
    }
    catch {
      return '1.0.2'
    }
  }

  function teardownBridge(): void {
    if (tornDown)
      return
    tornDown = true
    delete win[CONTENT_BRIDGE_GUARD]
    window.removeEventListener('message', handleWindowMessage)
  }

  function safeSendRuntimeMessage<T = unknown>(
    payload: Record<string, unknown>,
    onResponse?: (resp?: T, runtimeError?: string) => void,
    onInvalidated?: () => void,
  ): void {
    if (tornDown || !isExtensionContextValid()) {
      teardownBridge()
      onInvalidated?.()
      return
    }
    try {
      chrome.runtime.sendMessage(payload, (resp?: T) => {
        let errMsg = ''
        try {
          if (!isExtensionContextValid()) {
            teardownBridge()
            onInvalidated?.()
            return
          }
          errMsg = chrome.runtime.lastError?.message || ''
        }
        catch {
          teardownBridge()
          onInvalidated?.()
          return
        }
        if (errMsg && /Extension context invalidated/i.test(errMsg)) {
          teardownBridge()
          onInvalidated?.()
          return
        }
        onResponse?.(resp, errMsg)
      })
    }
    catch {
      // 扩展在已打开页面期间被刷新或更新时，旧内容脚本上下文失效，静默卸载监听器避免控制台报错
      teardownBridge()
      onInvalidated?.()
    }
  }

  function handleWindowMessage(event: MessageEvent): void {
    if (tornDown)
      return
    if (event.source !== window || event.origin !== window.location.origin)
      return
    const data = event.data as Record<string, unknown> | null
    if (!data || typeof data !== 'object' || data.channel !== BRIDGE_CHANNEL)
      return

    if (data.type === 'ANGE_PANEL_STATUS_PING') {
      const requestId = typeof data.requestId === 'string' ? data.requestId : ''
      safeSendRuntimeMessage<{ ok?: boolean; session?: { origin?: string; username?: string } | null }>(
        { type: 'GET_STATE' },
        (resp, runtimeError) => {
          if (runtimeError)
            return
          const session = resp?.session || null
          const connectedOrigin = session?.origin || ''
          postToPage({
            type: 'ANGE_EXT_STATUS_PONG',
            requestId,
            installed: true,
            version: getExtensionVersion(),
            connected: Boolean(connectedOrigin),
            connectedHere: Boolean(connectedOrigin && connectedOrigin === window.location.origin),
            connectedOrigin,
            connectedUsername: session?.username || '',
          })
        },
      )
      return
    }

    if (data.type === 'ANGE_PANEL_CONNECT_REQUEST') {
      const requestId = typeof data.requestId === 'string' ? data.requestId : ''
      const auth = readLegacyLocalAuth()
      const token = (typeof data.token === 'string' && data.token.trim()) ? data.token.trim() : (auth?.token || '')
      const username = (typeof data.username === 'string' && data.username.trim()) ? data.username.trim() : (auth?.username || '')
      const appSetting = readLocalAppSetting()
      const radiusSetting = readLocalPanelRadius()

      if (!token) {
        postToPage({
          type: 'ANGE_EXT_CONNECT_RESULT',
          requestId,
          ok: false,
          version: getExtensionVersion(),
          reason: 'not_logged_in',
        })
        return
      }

      safeSendRuntimeMessage<{
        connected?: boolean
        isNewConnection?: boolean
        switched?: boolean
        session?: { origin?: string; username?: string }
        reason?: string
      }>(
        {
          type: 'PAIR_CANDIDATE',
          origin: window.location.origin,
          token,
          username,
          role: typeof data.role === 'number' ? data.role : auth?.role,
          language: typeof data.language === 'string' ? data.language : appSetting.language,
          theme: typeof data.theme === 'string' ? data.theme : appSetting.theme,
          globalRadiusEnabled: typeof data.globalRadiusEnabled === 'boolean' ? data.globalRadiusEnabled : radiusSetting.globalRadiusEnabled,
          globalRadiusPx: typeof data.globalRadiusPx === 'number' ? data.globalRadiusPx : radiusSetting.globalRadiusPx,
          extensionSlogan: typeof data.extensionSlogan === 'string'
            ? sanitizeExtensionSlogan(data.extensionSlogan)
            : appSetting.extensionSlogan,
        },
        (resp, runtimeError) => {
          if (runtimeError) {
            postToPage({
              type: 'ANGE_EXT_CONNECT_RESULT',
              requestId,
              ok: false,
              version: getExtensionVersion(),
              reason: runtimeError || 'runtime_error',
            })
            return
          }
          const ok = Boolean(resp?.connected)
          postToPage({
            type: 'ANGE_EXT_CONNECT_RESULT',
            requestId,
            ok,
            version: getExtensionVersion(),
            isNewConnection: Boolean(resp?.isNewConnection),
            switched: Boolean(resp?.switched),
            connectedOrigin: resp?.session?.origin || (ok ? window.location.origin : ''),
            connectedUsername: resp?.session?.username || username,
            reason: resp?.reason || '',
          })
        },
      )
      return
    }

    if (data.type === 'ANGE_PANEL_SESSION' && typeof data.token === 'string' && data.token.trim()) {
      const auth = readLegacyLocalAuth()
      const appSetting = readLocalAppSetting()
      const radiusSetting = readLocalPanelRadius()
      safeSendRuntimeMessage<{ connected?: boolean; isNewConnection?: boolean; switched?: boolean }>(
        {
          type: 'PAIR_CANDIDATE',
          origin: window.location.origin,
          token: data.token.trim(),
          username: typeof data.username === 'string' ? data.username : '',
          role: typeof data.role === 'number' ? data.role : auth?.role,
          language: typeof data.language === 'string' ? data.language : appSetting.language,
          theme: typeof data.theme === 'string' ? data.theme : appSetting.theme,
          globalRadiusEnabled: typeof data.globalRadiusEnabled === 'boolean' ? data.globalRadiusEnabled : radiusSetting.globalRadiusEnabled,
          globalRadiusPx: typeof data.globalRadiusPx === 'number' ? data.globalRadiusPx : radiusSetting.globalRadiusPx,
          extensionSlogan: typeof data.extensionSlogan === 'string'
            ? sanitizeExtensionSlogan(data.extensionSlogan)
            : appSetting.extensionSlogan,
        },
        (resp, runtimeError) => {
          if (runtimeError)
            return
          if (resp?.connected) {
            postToPage({
              type: 'ANGE_EXT_CONNECTED',
              isNewConnection: Boolean(resp.isNewConnection),
              switched: Boolean(resp.switched),
            })
          }
        },
      )
      return
    }

    if (data.type === 'ANGE_PANEL_SETTINGS') {
      safeSendRuntimeMessage({
        type: 'PANEL_SETTINGS_SYNC',
        origin: window.location.origin,
        theme: typeof data.theme === 'string' ? data.theme : undefined,
        language: typeof data.language === 'string' ? data.language : undefined,
        globalRadiusEnabled: typeof data.globalRadiusEnabled === 'boolean' ? data.globalRadiusEnabled : undefined,
        globalRadiusPx: typeof data.globalRadiusPx === 'number' ? data.globalRadiusPx : undefined,
        extensionSlogan: typeof data.extensionSlogan === 'string' ? sanitizeExtensionSlogan(data.extensionSlogan) : undefined,
      })
      return
    }

    if (data.type === 'ANGE_PANEL_LOGOUT') {
      safeSendRuntimeMessage({
        type: 'SESSION_LOGOUT',
        origin: window.location.origin,
      })
    }
  }

  window.addEventListener('message', handleWindowMessage)

  try {
    chrome.runtime.onMessage.addListener((msg, _sender, sendResponse) => {
      if (tornDown || !isExtensionContextValid()) {
        teardownBridge()
        return false
      }
      if (!msg || typeof msg !== 'object')
        return false

      if (msg.type === 'ANGE_SW_PROBE') {
        const auth = readLegacyLocalAuth()
        const app = readLocalAppSetting()
        const radius = readLocalPanelRadius()
        try {
          if (auth) {
            sendResponse({
              found: true,
              origin: window.location.origin,
              token: auth.token,
              username: auth.username,
              role: auth.role,
              theme: app.theme,
              language: app.language,
              globalRadiusEnabled: radius.globalRadiusEnabled,
              globalRadiusPx: radius.globalRadiusPx,
              extensionSlogan: app.extensionSlogan,
            })
          }
          else {
            sendResponse({ found: false })
          }
        }
        catch {
          // ignore
        }
        return false
      }

      if (msg.type === 'ANGE_SW_PAIRED_ACK') {
        postToPage({
          type: 'ANGE_EXT_CONNECTED',
          isNewConnection: Boolean(msg.isNewConnection),
          switched: Boolean(msg.switched),
        })
        return false
      }

      if (msg.type === 'ANGE_SW_DATA_UPDATED') {
        postToPage({
          type: 'ANGE_EXT_DATA_UPDATED',
          action: msg.action,
          count: msg.count,
        })
        return false
      }

      return false
    })
  }
  catch {
    teardownBridge()
    return
  }

  postToPage({ type: 'ANGE_EXT_READY', version: getExtensionVersion() })
  postToPage({ type: 'ANGE_EXT_PROBE' })

  // 兼容尚未升级的老版 AnGe-Panel
  const legacyAuth = readLegacyLocalAuth()
  if (legacyAuth && !document.querySelector('script[src*="extension-bridge.js"]')) {
    const appSetting = readLocalAppSetting()
    const radiusSetting = readLocalPanelRadius()
    safeSendRuntimeMessage({
      type: 'PAIR_CANDIDATE',
      origin: window.location.origin,
      token: legacyAuth.token,
      username: legacyAuth.username,
      role: legacyAuth.role,
      theme: appSetting.theme,
      language: appSetting.language,
      globalRadiusEnabled: radiusSetting.globalRadiusEnabled,
      globalRadiusPx: radiusSetting.globalRadiusPx,
      extensionSlogan: appSetting.extensionSlogan,
    })
  }
}

initPageToastListener()
initBridge()
