<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type {
  ActiveTabSnapshot,
  BookmarkSourceKey,
  ExtensionPreferences,
  ExtensionUpdateInfo,
  GroupType,
  PanelGroupWithItems,
  PanelSession,
  SyncDedupMode,
  SyncImportResult,
} from '@/shared/types'
import { resolveLang, translate } from '@/shared/i18n'
import { applyGlobalRadiusCssVars } from '@/shared/radius'
import {
  detectPendingDiskVersion,
  POPUP_LIFECYCLE_PORT,
  readBuildVersion,
  type PopupLifecycleMessage,
} from '@/shared/reloadGuard'
import { clearUpdateCache, DEFAULT_PREFERENCES, updatePreferences } from '@/shared/storage'
import { formatVersionLabel, isDedicatedExtensionTag, normalizeVersion } from '@/shared/update'
import { isSupportedPageUrl } from '@/shared/url'
import HeaderBar from './components/HeaderBar.vue'
import PendingReloadBanner from './components/PendingReloadBanner.vue'
import QuickAddView from './components/QuickAddView.vue'
import SyncBookmarksView from './components/SyncBookmarksView.vue'
import AwaitConnectView from './components/AwaitConnectView.vue'
import SettingsView from './components/SettingsView.vue'

type ViewMode = 'quick-add' | 'sync' | 'settings'

const session = ref<PanelSession | null>(null)
const lastPanelOrigin = ref('')
const prefs = ref<ExtensionPreferences>({ ...DEFAULT_PREFERENCES })
const viewMode = ref<ViewMode>('quick-add')

const probing = ref(false)
const activeTab = ref<ActiveTabSnapshot>({
  tabId: null,
  title: '',
  url: '',
  favIconUrl: '',
  supported: false,
})

const websiteGroups = ref<PanelGroupWithItems[]>([])
const webpageGroups = ref<PanelGroupWithItems[]>([])
const loadingGroups = ref(false)
const groupsReady = ref(false)

const submitting = ref(false)
const submitSuccessText = ref('')
const submitErrorText = ref('')

const syncing = ref(false)
const syncResult = ref<SyncImportResult | null>(null)
const syncError = ref('')

const extensionVersion = ref(readInstalledVersion())
const pendingDiskVersion = ref(detectPendingDiskVersion(extensionVersion.value, readBuildVersion()))
const pendingDiskVersionLabel = computed(() => formatVersionLabel(pendingDiskVersion.value))
const updateInfo = ref<ExtensionUpdateInfo | null>(null)
const effectiveUpdateInfo = computed(() => (pendingDiskVersion.value ? null : updateInfo.value))
const checkingUpdate = ref(false)
const updateCheckFeedback = ref<'idle' | 'latest' | 'error'>('idle')
let updateFeedbackTimer: number | null = null
let lifecyclePort: chrome.runtime.Port | null = null

function readInstalledVersion(): string {
  try {
    return normalizeVersion(chrome.runtime.getManifest?.().version || '')
  }
  catch {
    return ''
  }
}

function clearUpdateFeedbackTimer() {
  if (updateFeedbackTimer !== null) {
    window.clearTimeout(updateFeedbackTimer)
    updateFeedbackTimer = null
  }
}

function showTemporaryUpdateFeedback(kind: 'latest' | 'error') {
  clearUpdateFeedbackTimer()
  updateCheckFeedback.value = kind
  updateFeedbackTimer = window.setTimeout(() => {
    updateCheckFeedback.value = 'idle'
    updateFeedbackTimer = null
  }, 3500)
}

const systemDark = ref(
  typeof window !== 'undefined' && window.matchMedia?.('(prefers-color-scheme: dark)').matches,
)

const effectiveDark = computed(() => {
  if (prefs.value.theme === 'dark')
    return true
  if (prefs.value.theme === 'light')
    return false
  return systemDark.value
})

const resolvedLang = computed(() => resolveLang(prefs.value.lang))
const currentGroups = computed(() =>
  prefs.value.lastTargetType === 'webpage' ? webpageGroups.value : websiteGroups.value,
)
const allGroupsByType = computed(() => ({
  website: websiteGroups.value,
  webpage: webpageGroups.value,
}))
const selectedGroupId = computed(() =>
  prefs.value.lastTargetType === 'webpage'
    ? prefs.value.lastWebpageGroupId
    : prefs.value.lastWebsiteGroupId,
)

const t = (key: Parameters<typeof translate>[1], params?: Record<string, string | number>) =>
  translate(resolvedLang.value, key, params)

watch(
  effectiveDark,
  (dark) => {
    document.documentElement.setAttribute('data-theme', dark ? 'dark' : 'light')
  },
  { immediate: true },
)

watch(
  resolvedLang,
  (lang) => {
    document.documentElement.setAttribute('lang', lang)
  },
  { immediate: true },
)

watch(
  () => [prefs.value.globalRadiusEnabled, prefs.value.globalRadiusPx] as const,
  ([enabled, px]) => {
    applyGlobalRadiusCssVars(document.documentElement, enabled, px)
  },
  { immediate: true },
)

async function sendRuntime<T = any>(msg: Record<string, unknown>): Promise<T> {
  return chrome.runtime.sendMessage(msg) as Promise<T>
}

async function readActiveTab() {
  try {
    const [tab] = await chrome.tabs.query({ active: true, currentWindow: true })
    const rawUrl = tab?.url || ''
    const supported = isSupportedPageUrl(rawUrl)
    activeTab.value = {
      tabId: typeof tab?.id === 'number' ? tab.id : null,
      title: (tab?.title || '').trim(),
      url: rawUrl,
      favIconUrl: supported && tab?.favIconUrl && !tab.favIconUrl.startsWith('chrome://') ? tab.favIconUrl : '',
      supported,
    }
  }
  catch {
    activeTab.value = { tabId: null, title: '', url: '', favIconUrl: '', supported: false }
  }
}

async function loadGroups(groupType: GroupType, forceRefresh = false) {
  if (!session.value)
    return
  loadingGroups.value = true
  try {
    const res = await sendRuntime<{
      ok: boolean
      groups?: PanelGroupWithItems[]
      errorKind?: string
      error?: string
    }>({
      type: 'FETCH_GROUPS',
      groupType,
      forceRefresh,
    })
    if (!res.ok) {
      if (res.errorKind === 'auth') {
        session.value = null
        viewMode.value = 'quick-add'
      }
      return
    }
    const list = res.groups || []
    if (groupType === 'website')
      websiteGroups.value = list
    else
      webpageGroups.value = list

    const remembered = groupType === 'website'
      ? prefs.value.lastWebsiteGroupId
      : prefs.value.lastWebpageGroupId
    if (list.length > 0 && !list.some(g => g.id === remembered)) {
      const firstId = list[0].id
      prefs.value = await updatePreferences(
        groupType === 'website'
          ? { lastWebsiteGroupId: firstId }
          : { lastWebpageGroupId: firstId },
      )
    }
  }
  finally {
    loadingGroups.value = false
  }
}

async function refreshPanelAppearance() {
  if (!session.value)
    return
  try {
    const res = await sendRuntime<{
      ok: boolean
      preferences?: ExtensionPreferences
      session?: PanelSession
    }>({ type: 'FETCH_PANEL_APPEARANCE' })
    if (res?.ok) {
      if (res.preferences)
        prefs.value = res.preferences
      if (res.session)
        session.value = res.session
    }
  }
  catch {
    // ignore appearance refresh failure
  }
}

function sanitizeUpdateInfo(info: ExtensionUpdateInfo | null | undefined): ExtensionUpdateInfo | null {
  if (!info || !isDedicatedExtensionTag(info.tagName))
    return null
  if (normalizeVersion(info.currentVersion) !== extensionVersion.value)
    return null
  return info
}

async function checkForExtensionUpdate(force = false) {
  if (checkingUpdate.value)
    return
  checkingUpdate.value = true
  if (force) {
    clearUpdateFeedbackTimer()
    updateCheckFeedback.value = 'idle'
  }
  try {
    const res = await sendRuntime<{
      ok: boolean
      updateInfo?: ExtensionUpdateInfo
    }>({
      type: 'CHECK_EXTENSION_UPDATE',
      force,
    })
    const safeUpdate = res?.ok ? sanitizeUpdateInfo(res.updateInfo) : null
    if (safeUpdate) {
      updateInfo.value = safeUpdate
      if (force && !safeUpdate.hasUpdate) {
        showTemporaryUpdateFeedback('latest')
      }
    }
    else if (force) {
      showTemporaryUpdateFeedback('error')
    }
  }
  catch {
    if (force)
      showTemporaryUpdateFeedback('error')
  }
  finally {
    checkingUpdate.value = false
  }
}

async function handleDownloadUpdate() {
  const url = updateInfo.value?.downloadUrl?.trim()
  if (!url)
    return
  await sendRuntime({
    type: 'OPEN_EXTENSION_DOWNLOAD',
    url,
  })
}

async function handleOpenBrowserSettings(payload: { url: string; fallbackUrl?: string }) {
  await sendRuntime({
    type: 'OPEN_BROWSER_SETTINGS',
    url: payload.url,
    fallbackUrl: payload.fallbackUrl,
  })
}

function armBackgroundReloadOnClose(targetVersion: string) {
  if (!targetVersion || lifecyclePort)
    return
  try {
    const port = chrome.runtime.connect({ name: POPUP_LIFECYCLE_PORT })
    lifecyclePort = port
    const msg: PopupLifecycleMessage = {
      type: 'ARM_RELOAD_ON_CLOSE',
      targetVersion,
    }
    port.postMessage(msg)
    port.onDisconnect.addListener(() => {
      if (lifecyclePort === port)
        lifecyclePort = null
    })
  }
  catch {
    lifecyclePort = null
  }
}

async function handleReloadExtension() {
  if (lifecyclePort) {
    try {
      const msg: PopupLifecycleMessage = { type: 'CANCEL_ARMED_RELOAD' }
      lifecyclePort.postMessage(msg)
    }
    catch {
      // ignore port closed
    }
  }
  try {
    await clearUpdateCache()
  }
  catch {
    // 忽略缓存清理失败，继续重载扩展
  }
  chrome.runtime.reload()
}

async function probeForPanel() {
  probing.value = true
  try {
    const res = await sendRuntime<{
      ok: boolean
      session: PanelSession | null
      lastPanelOrigin: string
      preferences?: ExtensionPreferences
    }>({ type: 'PROBE_OPEN_TABS' })
    if (res?.lastPanelOrigin)
      lastPanelOrigin.value = res.lastPanelOrigin
    if (res?.preferences)
      prefs.value = res.preferences
    if (res?.session) {
      session.value = res.session
      groupsReady.value = false
      await Promise.all([
        loadGroups('website', true),
        loadGroups('webpage', true),
        refreshPanelAppearance(),
      ])
      groupsReady.value = true
    }
  }
  finally {
    probing.value = false
  }
}

async function bootstrap() {
  await readActiveTab()
  const state = await sendRuntime<{
    ok: boolean
    session: PanelSession | null
    lastPanelOrigin: string
    preferences: ExtensionPreferences
    updateInfo?: ExtensionUpdateInfo | null
  }>({ type: 'GET_STATE' })

  if (state?.preferences)
    prefs.value = state.preferences
  updateInfo.value = sanitizeUpdateInfo(state?.updateInfo)
  lastPanelOrigin.value = state?.lastPanelOrigin || ''
  session.value = state?.session || null

  // 打开弹窗时后台静默自动检查插件新版本（不阻塞主界面加载）
  void checkForExtensionUpdate(false)

  if (!session.value) {
    await probeForPanel()
    return
  }

  // 同时加载两个分类以便精准跨分类检测重复，并同步主站全局圆角设定
  groupsReady.value = false
  await Promise.all([
    loadGroups('website', false),
    loadGroups('webpage', false),
  ])
  groupsReady.value = true
  void Promise.all([
    loadGroups('website', true),
    loadGroups('webpage', true),
    refreshPanelAppearance(),
  ])
}

async function handleTargetChange(type: GroupType) {
  submitErrorText.value = ''
  submitSuccessText.value = ''
  prefs.value = await updatePreferences({ lastTargetType: type })
  const cached = type === 'webpage' ? webpageGroups.value : websiteGroups.value
  await loadGroups(type, cached.length === 0)
}

async function handleSelectGroup(groupId: number) {
  prefs.value = await updatePreferences(
    prefs.value.lastTargetType === 'webpage'
      ? { lastWebpageGroupId: groupId }
      : { lastWebsiteGroupId: groupId },
  )
}

async function fetchRemoteSiteTitle(url: string): Promise<string> {
  const res = await sendRuntime<{ ok: boolean; pageTitle?: string; errorKind?: string }>({
    type: 'FETCH_SITE_TITLE',
    url,
  })
  if (!res?.ok) {
    if (res?.errorKind === 'auth')
      session.value = null
    return ''
  }
  return res.pageTitle || ''
}

async function handleQuickAddSubmit(payload: {
  title: string
  url: string
  groupId: number
}) {
  submitting.value = true
  submitErrorText.value = ''
  submitSuccessText.value = ''

  try {
    const res = await sendRuntime<{
      ok: boolean
      toastShown?: boolean
      errorKind?: string
      error?: string
    }>({
      type: 'QUICK_ADD_ITEM',
      payload: {
        targetType: prefs.value.lastTargetType,
        groupId: payload.groupId,
        title: payload.title,
        url: payload.url,
        favIconUrl: activeTab.value.favIconUrl,
        tabId: activeTab.value.tabId ?? undefined,
      },
    })

    if (!res.ok) {
      if (res.errorKind === 'auth') {
        session.value = null
        return
      }
      submitErrorText.value = res.errorKind === 'network'
        ? t('errNetwork')
        : (res.error || t('errUnknown'))
      return
    }

    if (res.toastShown) {
      void loadGroups(prefs.value.lastTargetType, true)
      window.setTimeout(() => {
        window.close()
      }, 120)
      return
    }

    const groupName = currentGroups.value.find(g => g.id === payload.groupId)?.title || ''
    submitSuccessText.value = t('savedSuccess', { group: groupName })

    await loadGroups(prefs.value.lastTargetType, true)
    window.setTimeout(() => {
      window.close()
    }, 950)
  }
  finally {
    submitting.value = false
  }
}

async function handleOpenSync() {
  syncResult.value = null
  syncError.value = ''
  viewMode.value = 'sync'
  await Promise.all([
    loadGroups('website', true),
    loadGroups('webpage', true),
  ])
}

async function handleSourceChange(source: BookmarkSourceKey) {
  prefs.value = await updatePreferences({ lastBookmarkSource: source })
}

async function handleExecuteSync(payload: {
  targetType: GroupType
  dedupMode: SyncDedupMode
  sourceKey: BookmarkSourceKey
  folders: Array<{ title: string; items: Array<{ title: string; url: string }> }>
}) {
  syncing.value = true
  syncError.value = ''
  syncResult.value = null
  try {
    const res = await sendRuntime<{
      ok: boolean
      result?: SyncImportResult
      errorKind?: string
      error?: string
    }>({
      type: 'SYNC_BOOKMARK_FOLDERS',
      payload,
    })
    if (!res.ok) {
      if (res.errorKind === 'auth') {
        session.value = null
        viewMode.value = 'quick-add'
        return
      }
      syncError.value = res.errorKind === 'network'
        ? t('errNetwork')
        : (res.error || t('errUnknown'))
      return
    }
    syncResult.value = res.result || null
    void loadGroups(payload.targetType, true)
  }
  finally {
    syncing.value = false
  }
}

async function handleOpenPanel() {
  await sendRuntime({
    type: 'OPEN_PANEL_TAB',
    origin: session.value?.origin || lastPanelOrigin.value,
  })
}

async function handleDisconnect() {
  await sendRuntime({ type: 'DISCONNECT_SESSION' })
  session.value = null
  websiteGroups.value = []
  webpageGroups.value = []
  groupsReady.value = false
  if (viewMode.value === 'sync')
    viewMode.value = 'quick-add'
}

async function handleUpdateNewTab(payload: { newTabEnabled?: boolean; newTabUrl?: string }) {
  const patch: Partial<ExtensionPreferences> = {}
  if (typeof payload.newTabEnabled === 'boolean')
    patch.newTabEnabled = payload.newTabEnabled
  if (typeof payload.newTabUrl === 'string')
    patch.newTabUrl = payload.newTabUrl
  prefs.value = await updatePreferences(patch)
}

async function applyConnectedSession(nextSession: PanelSession, nextPrefs?: ExtensionPreferences, nextOrigin?: string) {
  session.value = nextSession
  if (nextOrigin)
    lastPanelOrigin.value = nextOrigin
  else
    lastPanelOrigin.value = nextSession.origin
  if (nextPrefs)
    prefs.value = nextPrefs
  websiteGroups.value = []
  webpageGroups.value = []
  groupsReady.value = false
  viewMode.value = 'quick-add'
  await Promise.all([
    loadGroups('website', true),
    loadGroups('webpage', true),
    refreshPanelAppearance(),
  ])
  groupsReady.value = true
}

async function handleConnectManualPanel(payload: {
  origin: string
  username: string
  password: string
  verificationId?: string
  vcode?: string
}) {
  const res = await sendRuntime<{
    ok: boolean
    session?: PanelSession
    lastPanelOrigin?: string
    preferences?: ExtensionPreferences
    errorKind?: string
    errorCode?: number
    errorData?: { verificationId?: string }
    error?: string
  }>({
    type: 'CONNECT_MANUAL_PANEL',
    ...payload,
  })
  if (!res?.ok || !res.session) {
    return {
      ok: false,
      errorKind: res?.errorKind,
      errorCode: res?.errorCode,
      errorData: res?.errorData,
      error: res?.error,
    }
  }
  await applyConnectedSession(res.session, res.preferences, res.lastPanelOrigin)
  return { ok: true }
}

const mq = typeof window !== 'undefined' ? window.matchMedia?.('(prefers-color-scheme: dark)') : null
const onMediaChange = (e: MediaQueryListEvent) => {
  systemDark.value = e.matches
}

const onStorageChanged = (changes: { [key: string]: chrome.storage.StorageChange }, area: string) => {
  if (area !== 'local')
    return
  if (changes.ange_panel_preferences?.newValue) {
    prefs.value = {
      ...DEFAULT_PREFERENCES,
      ...(changes.ange_panel_preferences.newValue as Partial<ExtensionPreferences>),
    }
  }
  if (changes.ange_panel_update_cache) {
    const nextUpdate = changes.ange_panel_update_cache.newValue as ExtensionUpdateInfo | undefined
    updateInfo.value = sanitizeUpdateInfo(nextUpdate)
  }
  if (changes.ange_panel_session) {
    const prev = (changes.ange_panel_session.oldValue as PanelSession | undefined) || null
    const next = (changes.ange_panel_session.newValue as PanelSession | undefined) || null
    session.value = next
    if (next) {
      lastPanelOrigin.value = next.origin
      // 仅在同一会话内补齐昵称或角色元数据时，无需重复刷新分组与外观，避免触发循环
      const isSameIdentity = Boolean(
        prev
        && prev.origin === next.origin
        && prev.token === next.token
        && prev.userId === next.userId,
      )
      if (!isSameIdentity) {
        groupsReady.value = false
        void Promise.all([
          loadGroups('website', true),
          loadGroups('webpage', true),
          refreshPanelAppearance(),
        ]).finally(() => {
          groupsReady.value = true
        })
      }
    }
    else {
      groupsReady.value = false
    }
  }
}

onMounted(() => {
  mq?.addEventListener('change', onMediaChange)
  chrome.storage.onChanged.addListener(onStorageChanged)
  if (pendingDiskVersion.value) {
    armBackgroundReloadOnClose(pendingDiskVersion.value)
  }
  void bootstrap()
})

onBeforeUnmount(() => {
  clearUpdateFeedbackTimer()
  mq?.removeEventListener('change', onMediaChange)
  chrome.storage.onChanged.removeListener(onStorageChanged)
})
</script>

<template>
  <main class="popup-shell">
    <!-- 连接设置子页面（已连接与未连接态均可进入，支持重新配置或切换站点） -->
    <SettingsView
      v-if="viewMode === 'settings'"
      :lang="resolvedLang"
      :extension-version="extensionVersion"
      :pending-reload-version="pendingDiskVersionLabel"
      :update-info="effectiveUpdateInfo"
      :checking-update="checkingUpdate"
      :update-feedback="updateCheckFeedback"
      :session="session"
      :last-panel-origin="lastPanelOrigin"
      :new-tab-enabled="prefs.newTabEnabled"
      :new-tab-url="prefs.newTabUrl"
      :connect-manual="handleConnectManualPanel"
      @back="viewMode = 'quick-add'"
      @open-panel="handleOpenPanel"
      @disconnect="handleDisconnect"
      @check-update="checkForExtensionUpdate(true)"
      @download-update="handleDownloadUpdate"
      @reload-extension="handleReloadExtension"
      @open-browser-settings="handleOpenBrowserSettings"
      @update-new-tab="handleUpdateNewTab"
    />

    <!-- 未连接等待自动配对态 -->
    <template v-else-if="!session">
      <HeaderBar
        :session="null"
        :effective-dark="effectiveDark"
        :lang="resolvedLang"
        :update-info="effectiveUpdateInfo"
        @open-settings="viewMode = 'settings'"
      />
      <PendingReloadBanner
        :lang="resolvedLang"
        :version-label="pendingDiskVersionLabel"
        @reload="handleReloadExtension"
      />
      <AwaitConnectView
        :lang="resolvedLang"
        :last-panel-origin="lastPanelOrigin"
        :probing="probing"
        @open-last-panel="handleOpenPanel"
        @recheck="probeForPanel"
      />
    </template>

    <!-- 已连接：同步收藏夹子页面 -->
    <SyncBookmarksView
      v-else-if="viewMode === 'sync'"
      :lang="resolvedLang"
      :pending-reload-version="pendingDiskVersionLabel"
      :initial-source="prefs.lastBookmarkSource"
      :website-groups="websiteGroups"
      :webpage-groups="webpageGroups"
      :syncing="syncing"
      :sync-result="syncResult"
      :sync-error="syncError"
      @back="viewMode = 'quick-add'"
      @open-panel="handleOpenPanel"
      @change-source="handleSourceChange"
      @execute-sync="handleExecuteSync"
      @reload-extension="handleReloadExtension"
    />

    <!-- 已连接：快捷添加主界面 -->
    <template v-else>
      <HeaderBar
        :session="session"
        :effective-dark="effectiveDark"
        :lang="resolvedLang"
        :custom-slogan="prefs.extensionSlogan"
        :update-info="effectiveUpdateInfo"
        @open-sync="handleOpenSync"
        @open-settings="viewMode = 'settings'"
        @open-panel="handleOpenPanel"
        @disconnect="handleDisconnect"
      />
      <PendingReloadBanner
        :lang="resolvedLang"
        :version-label="pendingDiskVersionLabel"
        @reload="handleReloadExtension"
      />
      <QuickAddView
        :tab="activeTab"
        :target-type="prefs.lastTargetType"
        :groups="currentGroups"
        :all-groups-by-type="allGroupsByType"
        :groups-ready="groupsReady"
        :loading-groups="loadingGroups"
        :selected-group-id="selectedGroupId"
        :lang="resolvedLang"
        :submitting="submitting"
        :submit-success-text="submitSuccessText"
        :submit-error-text="submitErrorText"
        :fetch-remote-title="fetchRemoteSiteTitle"
        @change-target="handleTargetChange"
        @select-group="handleSelectGroup"
        @submit="handleQuickAddSubmit"
      />
    </template>
  </main>
</template>

<style scoped>
.popup-shell {
  width: 380px;
  background-color: var(--sp-surface);
  color: var(--sp-ink);
}
</style>
