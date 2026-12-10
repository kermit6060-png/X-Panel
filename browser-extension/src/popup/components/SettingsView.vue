<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import type { ExtensionUpdateInfo, PanelSession, ResolvedLang } from '@/shared/types'
import { detectBrowserProfile } from '@/shared/browserInfo'
import { translate } from '@/shared/i18n'
import { normalizeNewTabTargetUrl } from '@/shared/newTab'
import { formatVersionLabel } from '@/shared/update'
import { normalizePanelOriginInput } from '@/shared/url'
import PendingReloadBanner from './PendingReloadBanner.vue'

const props = defineProps<{
  lang: ResolvedLang
  extensionVersion: string
  pendingReloadVersion?: string
  updateInfo: ExtensionUpdateInfo | null
  checkingUpdate: boolean
  updateFeedback: 'idle' | 'latest' | 'error'
  session: PanelSession | null
  lastPanelOrigin: string
  newTabEnabled: boolean
  newTabUrl: string
  connectManual: (payload: {
    origin: string
    username: string
    password: string
    verificationId?: string
    vcode?: string
  }) => Promise<{ ok: boolean; errorKind?: string; errorCode?: number; errorData?: { verificationId?: string }; error?: string }>
}>()

const emit = defineEmits<{
  (e: 'back'): void
  (e: 'open-panel'): void
  (e: 'disconnect'): void
  (e: 'check-update'): void
  (e: 'download-update'): void
  (e: 'reload-extension'): void
  (e: 'open-browser-settings', payload: { url: string; fallbackUrl?: string }): void
  (e: 'update-new-tab', payload: { newTabEnabled?: boolean; newTabUrl?: string }): void
}>()

const t = (key: Parameters<typeof translate>[1], params?: Record<string, string | number>) =>
  translate(props.lang, key, params)

const browserProfile = detectBrowserProfile()
const browserName = computed(() => browserProfile.names[props.lang])
const browserHomeLabel = computed(() => browserProfile.homeLabels[props.lang])
const browserStartupLabel = computed(() => browserProfile.startupLabels[props.lang])
const browserSetPrefix = computed(() => t('setBrowserPrefix', { browser: browserName.value }))

const settingsCopiedTip = ref('')
let copiedTipTimer: number | null = null

function clearCopiedTipTimer() {
  if (copiedTipTimer !== null) {
    window.clearTimeout(copiedTipTimer)
    copiedTipTimer = null
  }
}

async function copyOriginToClipboard(origin: string): Promise<boolean> {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(origin)
      return true
    }
  }
  catch {
    // 降级到 textarea 复制
  }
  try {
    const textarea = document.createElement('textarea')
    textarea.value = origin
    textarea.setAttribute('readonly', 'true')
    textarea.style.position = 'fixed'
    textarea.style.opacity = '0'
    textarea.style.pointerEvents = 'none'
    document.body.appendChild(textarea)
    textarea.select()
    const ok = document.execCommand('copy')
    document.body.removeChild(textarea)
    return ok
  }
  catch {
    return false
  }
}

async function handleOpenBrowserSettings(target: 'home' | 'startup') {
  const origin = props.session?.origin?.trim()
  if (!origin)
    return
  await copyOriginToClipboard(origin)
  clearCopiedTipTimer()
  settingsCopiedTip.value = t('copiedAndOpeningSettings')
  copiedTipTimer = window.setTimeout(() => {
    settingsCopiedTip.value = ''
    copiedTipTimer = null
  }, 2600)

  const url = target === 'home' ? browserProfile.homeSettingsUrl : browserProfile.startupSettingsUrl
  const fallbackUrl = target === 'home'
    ? browserProfile.fallbackHomeSettingsUrl
    : browserProfile.fallbackStartupSettingsUrl
  emit('open-browser-settings', { url, fallbackUrl })
}

const installedVersionLabel = computed(() => formatVersionLabel(props.extensionVersion))
const latestVersionLabel = computed(() => formatVersionLabel(props.updateInfo?.latestVersion || ''))
const hasUpdate = computed(() => Boolean(props.updateInfo?.hasUpdate && latestVersionLabel.value))
const checkUpdateButtonText = computed(() => {
  if (props.checkingUpdate)
    return t('checkingUpdateBtn')
  if (props.updateFeedback === 'latest')
    return t('alreadyLatestBtn')
  if (props.updateFeedback === 'error')
    return t('checkUpdateFailedBtn')
  return t('checkUpdateBtn')
})

const defaultNewTabUrl = computed(() =>
  normalizeNewTabTargetUrl(props.session?.origin || props.lastPanelOrigin || ''),
)
const newTabUrlInput = ref(props.newTabUrl || defaultNewTabUrl.value)
const newTabUrlError = ref('')
let newTabSaveTimer: number | null = null

function clearNewTabSaveTimer() {
  if (newTabSaveTimer !== null) {
    window.clearTimeout(newTabSaveTimer)
    newTabSaveTimer = null
  }
}

watch(
  () => [props.newTabUrl, defaultNewTabUrl.value] as const,
  ([savedUrl, fallbackUrl]) => {
    const nextDisplay = savedUrl || fallbackUrl
    if (newTabUrlInput.value !== nextDisplay) {
      newTabUrlInput.value = nextDisplay
      newTabUrlError.value = ''
    }
  },
)

function persistNewTabUrl(strict: boolean): boolean {
  clearNewTabSaveTimer()
  const raw = newTabUrlInput.value.trim()
  if (!raw) {
    newTabUrlError.value = ''
    if (strict) {
      newTabUrlInput.value = defaultNewTabUrl.value
    }
    emit('update-new-tab', { newTabUrl: '' })
    return Boolean(defaultNewTabUrl.value)
  }

  const normalized = normalizeNewTabTargetUrl(raw)
  if (!normalized) {
    if (strict)
      newTabUrlError.value = t('errInvalidNewTabUrl')
    return false
  }

  newTabUrlError.value = ''
  if (strict) {
    newTabUrlInput.value = normalized
  }
  const storedValue = defaultNewTabUrl.value && normalized === defaultNewTabUrl.value ? '' : normalized
  emit('update-new-tab', { newTabUrl: storedValue })
  return true
}

function handleNewTabUrlInput() {
  newTabUrlError.value = ''
  clearNewTabSaveTimer()
  newTabSaveTimer = window.setTimeout(() => {
    newTabSaveTimer = null
    persistNewTabUrl(false)
  }, 350)
}

function commitNewTabUrl() {
  persistNewTabUrl(true)
}

function handleToggleNewTab() {
  clearNewTabSaveTimer()
  if (props.newTabEnabled) {
    emit('update-new-tab', { newTabEnabled: false })
    return
  }

  const raw = newTabUrlInput.value.trim()
  if (!raw) {
    if (!defaultNewTabUrl.value) {
      newTabUrlError.value = t('errInvalidNewTabUrl')
      return
    }
    newTabUrlError.value = ''
    newTabUrlInput.value = defaultNewTabUrl.value
    emit('update-new-tab', { newTabEnabled: true, newTabUrl: '' })
    return
  }

  const normalized = normalizeNewTabTargetUrl(raw)
  if (!normalized) {
    newTabUrlError.value = t('errInvalidNewTabUrl')
    return
  }

  newTabUrlError.value = ''
  newTabUrlInput.value = normalized
  const storedValue = defaultNewTabUrl.value && normalized === defaultNewTabUrl.value ? '' : normalized
  emit('update-new-tab', { newTabEnabled: true, newTabUrl: storedValue })
}

function handleResetDefaultNewTab() {
  if (!defaultNewTabUrl.value)
    return
  clearNewTabSaveTimer()
  newTabUrlError.value = ''
  newTabUrlInput.value = defaultNewTabUrl.value
  emit('update-new-tab', { newTabUrl: '' })
}

const panelUrl = ref(props.session?.origin || props.lastPanelOrigin || '')
const username = ref('')
const password = ref('')
const verificationId = ref('')
const vcode = ref('')
const captchaNonce = ref(0)

const connecting = ref(false)
const formError = ref('')
const invalidField = ref<'' | 'url' | 'credentials' | 'captcha'>('')

const normalizedOriginForCaptcha = computed(() => normalizePanelOriginInput(panelUrl.value))

const captchaImgSrc = computed(() => {
  if (!verificationId.value || !normalizedOriginForCaptcha.value)
    return ''
  return `${normalizedOriginForCaptcha.value}/api/captcha/getImageByCaptchaId/${encodeURIComponent(verificationId.value)}/130/38?t=${captchaNonce.value}`
})

watch(
  () => [props.session?.origin, props.lastPanelOrigin] as const,
  ([cur, last]) => {
    if (!panelUrl.value && (cur || last)) {
      panelUrl.value = cur || last || ''
    }
  },
)

function refreshCaptcha() {
  captchaNonce.value += 1
}

function clearFormError() {
  formError.value = ''
  invalidField.value = ''
}

async function handleManualConnect() {
  if (connecting.value)
    return
  clearFormError()

  const parsedOrigin = normalizePanelOriginInput(panelUrl.value)
  if (!parsedOrigin) {
    invalidField.value = 'url'
    formError.value = t('errInvalidPanelUrl')
    return
  }

  if (!username.value.trim() || !password.value) {
    invalidField.value = 'credentials'
    formError.value = t('errCredentialsRequired')
    return
  }

  if (verificationId.value && !vcode.value.trim()) {
    invalidField.value = 'captcha'
    formError.value = t('errCaptchaRequired')
    return
  }

  connecting.value = true
  try {
    const res = await props.connectManual({
      origin: parsedOrigin,
      username: username.value.trim(),
      password: password.value,
      verificationId: verificationId.value || undefined,
      vcode: vcode.value.trim() || undefined,
    })

    if (!res.ok) {
      if (res.errorCode === 1101) {
        const nextVerId = res.errorData?.verificationId || ''
        if (nextVerId) {
          verificationId.value = nextVerId
          vcode.value = ''
          refreshCaptcha()
        }
        invalidField.value = 'captcha'
        formError.value = t('errCaptchaRequired')
        return
      }
      if (res.errorCode === 1102) {
        vcode.value = ''
        refreshCaptcha()
        invalidField.value = 'captcha'
        formError.value = t('errCaptchaFailed')
        return
      }
      if (res.errorCode === 1003) {
        invalidField.value = 'credentials'
        formError.value = t('errLoginFailed')
        if (verificationId.value) {
          vcode.value = ''
          refreshCaptcha()
        }
        return
      }
      formError.value = res.errorKind === 'network'
        ? t('errNetwork')
        : (res.error || t('errUnknown'))
      return
    }
  }
  finally {
    connecting.value = false
  }
}

onBeforeUnmount(() => {
  clearCopiedTipTimer()
  clearNewTabSaveTimer()
})
</script>

<template>
  <div class="settings-view">
    <!-- 顶部子页面栏：返回 + 连接设置 + 插件版本 [版本号] + 检查更新 -->
    <header class="sub-header">
      <div class="sub-header-left">
        <button type="button" class="ghost-icon-btn back-btn" :aria-label="t('backToQuickAdd')" @click="emit('back')">
          <svg class="icon-svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
            <polyline points="15 18 9 12 15 6" />
          </svg>
        </button>
        <h1 class="sub-title">{{ t('settingsTitle') }}</h1>
        <span class="sub-header-sep" aria-hidden="true" />
        <div class="ext-version-meta">
          <span class="ext-version-label">{{ t('extensionVersionLabel') }}</span>
          <span v-if="installedVersionLabel" class="ext-version-pill tabular">{{ installedVersionLabel }}</span>
          <button
            type="button"
            class="ext-reload-btn"
            :title="t('reloadExtensionTip')"
            :aria-label="t('reloadExtensionTip')"
            @click="emit('reload-extension')"
          >
            <svg class="ext-reload-svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path d="M21 12a9 9 0 1 1-2.64-6.36" />
              <polyline points="21 3 21 9 15 9" />
            </svg>
          </button>
        </div>
      </div>

      <button
        type="button"
        class="update-check-btn"
        :class="{
          'is-latest': !checkingUpdate && updateFeedback === 'latest',
          'is-error': !checkingUpdate && updateFeedback === 'error',
        }"
        :disabled="checkingUpdate"
        @click="emit('check-update')"
      >
        <svg
          v-if="checkingUpdate"
          class="update-spin-svg"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          stroke-width="2"
          stroke-linecap="round"
          stroke-linejoin="round"
          aria-hidden="true"
        >
          <path d="M21 12a9 9 0 1 1-6.219-8.56" />
        </svg>
        <span>{{ checkUpdateButtonText }}</span>
      </button>
    </header>

    <!-- 本地已覆盖新版待重载提示条（位于顶栏下方） -->
    <PendingReloadBanner
      :lang="lang"
      :version-label="pendingReloadVersion || ''"
      @reload="emit('reload-extension')"
    />

    <!-- 发现新版本提示条（打开弹窗后台自动检查或手动点击检查后按需展示） -->
    <div v-if="!pendingReloadVersion && hasUpdate" class="update-banner" role="status">
      <div class="update-banner-left">
        <svg class="update-banner-svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <circle cx="12" cy="12" r="9.5" />
          <path d="M12 16V8" />
          <path d="m8.5 11.5 3.5-3.5 3.5 3.5" />
        </svg>
        <span class="update-banner-text">
          <span>{{ t('updateAvailablePrefix') }}</span>
          <span class="update-banner-ver tabular">{{ latestVersionLabel }}</span>
        </span>
      </div>
      <button type="button" class="update-download-btn" @click="emit('download-update')">
        <svg class="download-btn-svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4" />
          <polyline points="7 10 12 15 17 10" />
          <line x1="12" y1="15" x2="12" y2="3" />
        </svg>
        <span>{{ t('downloadUpdateBtn') }}</span>
      </button>
    </div>

    <div class="settings-body">
      <!-- 1. 当前连接状态 -->
      <section class="settings-section">
        <div class="section-head">
          <span class="field-label">{{ t('currentConnection') }}</span>
          <div v-if="session" class="section-inline-links">
            <span class="inline-link-prefix">{{ browserSetPrefix }}</span>
            <button
              type="button"
              class="text-action-btn"
              :title="t('setBrowserHomeTip', { browser: browserName, target: browserHomeLabel })"
              @click="handleOpenBrowserSettings('home')"
            >
              <span>{{ browserHomeLabel }}</span>
            </button>
            <span class="inline-link-sep" aria-hidden="true">|</span>
            <button
              type="button"
              class="text-action-btn"
              :title="t('setBrowserHomeTip', { browser: browserName, target: browserStartupLabel })"
              @click="handleOpenBrowserSettings('startup')"
            >
              <span>{{ browserStartupLabel }}</span>
              <svg class="inline-chevron" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <path d="M4.25 2.5L7.75 6L4.25 9.5" />
              </svg>
            </button>
          </div>
        </div>

        <div v-if="session" class="conn-card">
          <div class="conn-info">
            <div class="conn-title-row">
              <span class="status-dot" />
              <span class="conn-origin tabular" :title="session.origin">{{ session.origin }}</span>
            </div>
            <div class="conn-user">{{ t('connectedAs', { user: session.username }) }}</div>
          </div>
          <div class="conn-actions">
            <button type="button" class="mini-btn" @click="emit('open-panel')">
              {{ t('openShort') }}
            </button>
            <button type="button" class="mini-btn is-danger" @click="emit('disconnect')">
              {{ t('disconnectShort') }}
            </button>
          </div>
        </div>
        <div v-else class="empty-hint-box">
          {{ t('notConnectedStatus') }}
        </div>
        <p v-if="settingsCopiedTip" class="copied-settings-tip" role="status">
          <svg class="copied-tip-svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <polyline points="20 6 9 17 4 12" />
          </svg>
          <span>{{ settingsCopiedTip }}</span>
        </p>
      </section>

      <!-- 2. 新建页签打开（左侧标题 + 开关，右侧「恢复默认 >」，下方默认带出面板地址的可编辑文本框） -->
      <section class="settings-section">
        <div class="section-head">
          <div class="section-head-left">
            <label class="field-label" for="settings-newtab-url">{{ t('newTabOpenLabel') }}</label>
            <button
              type="button"
              role="switch"
              class="sp-switch"
              :class="{ 'is-checked': newTabEnabled }"
              :aria-checked="newTabEnabled"
              :aria-label="t('newTabOpenLabel')"
              @click="handleToggleNewTab"
            >
              <span class="sp-switch-thumb" />
            </button>
          </div>
          <button
            type="button"
            class="text-action-btn"
            :disabled="!defaultNewTabUrl"
            :title="t('resetDefaultNewTabTip')"
            @click="handleResetDefaultNewTab"
          >
            <span>{{ t('resetDefaultBtn') }}</span>
            <svg class="inline-chevron" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path d="M4.25 2.5L7.75 6L4.25 9.5" />
            </svg>
          </button>
        </div>

        <input
          id="settings-newtab-url"
          v-model="newTabUrlInput"
          type="text"
          inputmode="url"
          class="field-input"
          :class="{ 'is-error': Boolean(newTabUrlError), 'is-muted-input': !newTabEnabled }"
          :placeholder="defaultNewTabUrl || t('panelUrlPlaceholder')"
          autocomplete="url"
          spellcheck="false"
          @input="handleNewTabUrlInput"
          @blur="commitNewTabUrl"
          @keydown.enter.prevent="commitNewTabUrl"
        />
        <p v-if="newTabUrlError" class="inline-error-text" role="alert">{{ newTabUrlError }}</p>
      </section>

      <!-- 3. 手动配置 / 切换 AnGe-Panel 站点 -->
      <form id="settings-manual-form" class="settings-section manual-form" @submit.prevent="handleManualConnect">
        <div class="field-group">
          <label class="field-label" for="settings-panel-url">{{ t('manualPanelUrlLabel') }}</label>
          <input
            id="settings-panel-url"
            v-model="panelUrl"
            type="text"
            inputmode="url"
            class="field-input"
            :class="{ 'is-error': invalidField === 'url' }"
            :placeholder="t('panelUrlPlaceholder')"
            autocomplete="url"
            spellcheck="false"
            @input="clearFormError"
          />
        </div>

        <div class="field-row-2">
          <div class="field-group">
            <label class="sub-label" for="settings-username">{{ t('accountLabel') }}</label>
            <input
              id="settings-username"
              v-model="username"
              type="text"
              class="field-input"
              :class="{ 'is-error': invalidField === 'credentials' }"
              :placeholder="t('accountPlaceholder')"
              autocomplete="username"
              @input="clearFormError"
            />
          </div>
          <div class="field-group">
            <label class="sub-label" for="settings-password">{{ t('passwordLabel') }}</label>
            <input
              id="settings-password"
              v-model="password"
              type="password"
              class="field-input"
              :class="{ 'is-error': invalidField === 'credentials' }"
              :placeholder="t('passwordPlaceholder')"
              autocomplete="current-password"
              @input="clearFormError"
            />
          </div>
        </div>

        <!-- 仅当站点启用登录验证码时按需展示 -->
        <div v-if="verificationId && captchaImgSrc" class="field-group">
          <label class="sub-label" for="settings-captcha">{{ t('captchaLabel') }}</label>
          <div class="captcha-row">
            <input
              id="settings-captcha"
              v-model="vcode"
              type="text"
              class="field-input"
              :class="{ 'is-error': invalidField === 'captcha' }"
              :placeholder="t('captchaPlaceholder')"
              maxlength="6"
              autocomplete="off"
              @input="clearFormError"
            />
            <button
              type="button"
              class="captcha-btn"
              :title="t('captchaRefreshTip')"
              @click="refreshCaptcha"
            >
              <img :src="captchaImgSrc" alt="captcha" class="captcha-img" />
            </button>
          </div>
        </div>

      </form>
    </div>

    <!-- 底部操作区（与快捷添加、同步收藏夹统一全宽顶部分隔线） -->
    <footer class="settings-footer">
      <p v-if="formError" class="form-error-text" role="alert">{{ formError }}</p>
      <button type="submit" form="settings-manual-form" class="btn-primary" :disabled="connecting">
        {{ connecting ? t('connectingBtn') : t('connectSaveBtn') }}
      </button>
    </footer>
  </div>
</template>

<style scoped>
.settings-view {
  display: flex;
  flex-direction: column;
  max-height: 580px;
}

.sub-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 13px 14px 12px;
  border-bottom: 1px solid var(--sp-border);
  background-color: var(--sp-surface);
  flex-shrink: 0;
}

.sub-header-left {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.back-btn {
  width: 24px;
  height: 24px;
  margin-left: -2px;
  flex-shrink: 0;
}

.sub-title {
  margin: 0;
  font-size: 14.5px;
  font-weight: 600;
  line-height: 1.35;
  letter-spacing: -0.015em;
  color: var(--sp-ink);
  white-space: nowrap;
  flex-shrink: 0;
}

.sub-header-sep {
  width: 1px;
  height: 12px;
  background-color: var(--sp-border-strong);
  margin: 0 1px;
  flex-shrink: 0;
}

.ext-version-meta {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-width: 0;
}

.ext-version-label {
  font-size: 12px;
  font-weight: 500;
  line-height: 1.2;
  color: var(--sp-ink-secondary);
  white-space: nowrap;
}

.ext-version-pill {
  display: inline-flex;
  align-items: center;
  height: 18px;
  padding: 0 5px;
  border-radius: var(--sp-ui-radius-pill);
  background-color: var(--sp-subtle);
  color: var(--sp-ink-secondary);
  font-size: 10.5px;
  font-weight: 500;
  line-height: 1;
  white-space: nowrap;
  flex-shrink: 0;
}

.ext-reload-btn {
  width: 20px;
  height: 20px;
  border-radius: var(--sp-ui-radius-pill);
  color: var(--sp-ink-muted);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  transition:
    background-color var(--sp-dur-fast) var(--sp-ease),
    color var(--sp-dur-fast) var(--sp-ease),
    transform var(--sp-dur-fast) var(--sp-ease);
}

.ext-reload-btn:hover {
  background-color: var(--sp-subtle);
  color: var(--sp-accent);
}

.ext-reload-btn:active {
  transform: scale(0.92);
}

.ext-reload-svg {
  width: 12.5px;
  height: 12.5px;
  display: block;
  transition: transform 200ms var(--sp-ease);
}

.ext-reload-btn:hover .ext-reload-svg {
  transform: rotate(45deg);
}

.update-check-btn {
  height: 26px;
  padding: 0 9px;
  border-radius: var(--sp-ui-radius-xs);
  border: 1px solid var(--sp-border);
  background-color: var(--sp-surface);
  color: var(--sp-ink-secondary);
  font-size: 11.5px;
  font-weight: 500;
  line-height: 1;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 4px;
  white-space: nowrap;
  flex-shrink: 0;
  transition:
    border-color var(--sp-dur-fast) var(--sp-ease),
    background-color var(--sp-dur-fast) var(--sp-ease),
    color var(--sp-dur-fast) var(--sp-ease),
    transform var(--sp-dur-fast) var(--sp-ease);
}

.update-check-btn:hover:not(:disabled) {
  border-color: var(--sp-hover-border);
  color: var(--sp-accent);
}

.update-check-btn:active:not(:disabled) {
  transform: scale(0.97);
}

.update-check-btn:disabled {
  opacity: 0.72;
}

.update-check-btn.is-latest {
  border-color: transparent;
  background-color: var(--sp-emerald-bg);
  color: var(--sp-emerald);
}

.update-check-btn.is-error {
  border-color: var(--sp-crimson-border);
  background-color: var(--sp-crimson-bg);
  color: var(--sp-crimson);
}

@keyframes spin-update {
  to { transform: rotate(360deg); }
}

.update-spin-svg {
  width: 12px;
  height: 12px;
  flex-shrink: 0;
  animation: spin-update 0.8s linear infinite;
}

.update-banner {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 8px 16px;
  border-bottom: 1px solid var(--sp-border);
  background-color: var(--sp-accent-tint);
  flex-shrink: 0;
}

.update-banner-left {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.update-banner-svg {
  width: 14px;
  height: 14px;
  color: var(--sp-accent);
  flex-shrink: 0;
}

.update-banner-text {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: 12px;
  font-weight: 500;
  color: var(--sp-ink);
  white-space: nowrap;
}

.update-banner-ver {
  color: var(--sp-accent);
  font-weight: 600;
}

.update-download-btn {
  height: 24px;
  padding: 0 10px;
  border-radius: var(--sp-ui-radius-xs);
  border: 1px solid var(--sp-btn-primary-border);
  background-color: var(--sp-btn-primary-bg);
  color: var(--sp-btn-primary-text);
  font-size: 11.5px;
  font-weight: 500;
  line-height: 1;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 4px;
  white-space: nowrap;
  flex-shrink: 0;
  box-shadow: var(--sp-btn-primary-shadow);
  transition:
    background-color var(--sp-dur-fast) var(--sp-ease),
    border-color var(--sp-dur-fast) var(--sp-ease),
    transform var(--sp-dur-fast) var(--sp-ease);
}

.update-download-btn:hover {
  background-color: var(--sp-btn-primary-hover);
  border-color: var(--sp-btn-primary-border-hover);
  color: #FFFFFF;
}

.update-download-btn:active {
  background-color: var(--sp-btn-primary-pressed);
  transform: scale(0.97);
}

.download-btn-svg {
  width: 12px;
  height: 12px;
  flex-shrink: 0;
}

.settings-body {
  flex: 1;
  min-height: 0;
  padding: 14px 16px 14px;
  display: flex;
  flex-direction: column;
  gap: 14px;
  overflow-y: auto;
}

.settings-footer {
  padding: 12px 16px 16px;
  border-top: 1px solid var(--sp-border);
  background-color: var(--sp-surface);
  display: flex;
  flex-direction: column;
  gap: 8px;
  flex-shrink: 0;
}

.settings-section {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.section-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.field-label {
  font-size: 12.5px;
  font-weight: 500;
  line-height: 1.4;
  color: var(--sp-ink-secondary);
  white-space: nowrap;
  flex-shrink: 0;
}

.section-inline-links {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-width: 0;
  white-space: nowrap;
}

.inline-link-prefix {
  font-size: 12px;
  font-weight: 500;
  line-height: 1.4;
  color: var(--sp-ink-muted);
}

.inline-link-sep {
  font-size: 11px;
  line-height: 1;
  color: var(--sp-border-strong);
}

.sub-label {
  font-size: 12px;
  font-weight: 500;
  line-height: 1.35;
  color: var(--sp-ink-secondary);
}

.text-action-btn {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  font-size: 12.5px;
  font-weight: 500;
  line-height: 1.4;
  color: var(--sp-accent);
  white-space: nowrap;
  transition: color var(--sp-dur-fast) var(--sp-ease), opacity var(--sp-dur-fast) var(--sp-ease);
}

.text-action-btn:hover:not(:disabled) {
  color: var(--sp-accent-hover);
}

.text-action-btn:disabled {
  opacity: 0.5;
}

.inline-chevron {
  width: 11px;
  height: 11px;
  flex-shrink: 0;
  transition: transform var(--sp-dur-fast) var(--sp-ease);
}

.text-action-btn:hover:not(:disabled) .inline-chevron {
  transform: translateX(1.5px);
}

.copied-settings-tip {
  margin: 0;
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: 11.5px;
  line-height: 1.4;
  color: var(--sp-emerald);
}

.copied-tip-svg {
  width: 12px;
  height: 12px;
  flex-shrink: 0;
}

.conn-card {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 10px 12px;
  border-radius: var(--sp-ui-radius-sm);
  border: 1px solid var(--sp-border);
  background-color: var(--sp-subtle);
}

.conn-info {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.conn-title-row {
  display: flex;
  align-items: center;
  gap: 7px;
  min-width: 0;
}

.status-dot {
  width: 7px;
  height: 7px;
  border-radius: var(--sp-ui-radius-pill);
  background-color: var(--sp-emerald);
  flex-shrink: 0;
}

.conn-origin {
  font-size: 12.5px;
  font-weight: 500;
  color: var(--sp-ink);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.conn-user {
  font-size: 11.5px;
  color: var(--sp-ink-muted);
  padding-left: 14px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.conn-actions {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.mini-btn {
  height: 28px;
  padding: 0 10px;
  border-radius: var(--sp-ui-radius-xs);
  border: 1px solid var(--sp-border);
  background-color: var(--sp-surface);
  color: var(--sp-ink-secondary);
  font-size: 12px;
  font-weight: 500;
  white-space: nowrap;
  transition:
    border-color var(--sp-dur-fast) var(--sp-ease),
    background-color var(--sp-dur-fast) var(--sp-ease),
    color var(--sp-dur-fast) var(--sp-ease);
}

.mini-btn:hover:not(:disabled) {
  border-color: var(--sp-hover-border);
  color: var(--sp-accent);
}

.mini-btn.is-accent {
  border-color: var(--sp-accent);
  background-color: var(--sp-accent-tint);
  color: var(--sp-accent);
}

.mini-btn.is-accent:hover:not(:disabled) {
  background-color: var(--sp-btn-primary-bg);
  color: #FFFFFF;
}

.mini-btn.is-danger:hover:not(:disabled) {
  border-color: var(--sp-crimson);
  background-color: var(--sp-crimson-bg);
  color: var(--sp-crimson);
}

.empty-hint-box {
  padding: 10px 12px;
  border-radius: var(--sp-ui-radius-sm);
  border: 1px solid var(--sp-border);
  background-color: var(--sp-subtle);
  font-size: 12px;
  color: var(--sp-ink-muted);
}

.section-head-left {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.sp-switch {
  position: relative;
  width: 34px;
  height: 18px;
  padding: 2px;
  border-radius: 9999px;
  background-color: var(--sp-border-strong);
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
  transition: background-color var(--sp-dur-fast) var(--sp-ease);
}

.sp-switch.is-checked {
  background-color: var(--sp-accent);
}

.sp-switch:focus-visible {
  outline: none;
  box-shadow: 0 0 0 2px var(--sp-focus-ring);
}

.sp-switch-thumb {
  width: 14px;
  height: 14px;
  border-radius: 9999px;
  background-color: #FFFFFF;
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.16);
  transform: translateX(0);
  transition: transform 180ms cubic-bezier(0.16, 1, 0.3, 1);
}

.sp-switch.is-checked .sp-switch-thumb {
  transform: translateX(16px);
}

.field-input.is-muted-input {
  opacity: 0.72;
}

.field-input.is-muted-input:hover,
.field-input.is-muted-input:focus {
  opacity: 1;
}

.inline-error-text {
  margin: 0;
  font-size: 11.5px;
  line-height: 1.4;
  color: var(--sp-crimson);
}

.manual-form {
  padding-top: 12px;
  border-top: 1px solid var(--sp-border);
  gap: 10px;
}

.field-group {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.field-row-2 {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 10px;
}

.captcha-row {
  display: flex;
  align-items: center;
  gap: 8px;
}

.captcha-btn {
  width: 116px;
  height: 38px;
  flex-shrink: 0;
  border-radius: var(--sp-ui-radius-sm);
  border: 1px solid var(--sp-border);
  background-color: var(--sp-surface);
  overflow: hidden;
  display: inline-flex;
  align-items: center;
  justify-content: center;
}

.captcha-img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
}

.form-error-text {
  margin: 0;
  font-size: 12.5px;
  line-height: 1.45;
  color: var(--sp-crimson);
  word-break: break-word;
}
</style>
