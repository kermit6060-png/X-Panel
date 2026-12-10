import type { ExtensionUpdateInfo } from '@/shared/types'
import { resolveLang } from '@/shared/i18n'
import { getPreferences, getSession, getUpdateCache, setUpdateCache } from '@/shared/storage'
import {
  compareVersions,
  GITHUB_EXTENSION_RELEASES_API,
  isDedicatedExtensionTag,
  normalizeVersion,
  parsePanelExtensionRelease,
  pickLatestExtensionRelease,
  type GitHubReleaseLike,
} from '@/shared/update'
import { fetchPanelExtensionRelease } from './apiClient'

const AUTO_CHECK_CACHE_TTL_MS = 10 * 60 * 1000

let inflightCheck: Promise<ExtensionUpdateInfo> | null = null

export function getInstalledExtensionVersion(): string {
  try {
    return normalizeVersion(chrome.runtime.getManifest?.().version || '')
  }
  catch {
    return ''
  }
}

export async function getValidCachedUpdateInfo(): Promise<ExtensionUpdateInfo | null> {
  const currentVersion = getInstalledExtensionVersion()
  if (!currentVersion)
    return null
  const cached = await getUpdateCache()
  if (!cached || normalizeVersion(cached.currentVersion) !== currentVersion)
    return null
  // 清理旧版逻辑误缓存的非独立扩展标签（例如历史上主程序 v2.28 附带的 ange-panel-extension_2.28.zip）
  if (!isDedicatedExtensionTag(cached.tagName))
    return null
  return {
    ...cached,
    currentVersion,
    hasUpdate: compareVersions(cached.latestVersion, currentVersion) > 0,
  }
}

async function fetchFromGitHub(currentVersion: string, timeoutMs = 8000): Promise<ExtensionUpdateInfo | null> {
  const controller = new AbortController()
  const timer = setTimeout(() => controller.abort(), timeoutMs)
  try {
    const resp = await fetch(GITHUB_EXTENSION_RELEASES_API, {
      method: 'GET',
      headers: {
        Accept: 'application/vnd.github+json',
      },
      signal: controller.signal,
    })
    if (!resp.ok)
      return null
    const releases = (await resp.json()) as GitHubReleaseLike[]
    if (!Array.isArray(releases))
      return null
    return pickLatestExtensionRelease(releases, currentVersion, Date.now())
  }
  catch {
    return null
  }
  finally {
    clearTimeout(timer)
  }
}

async function fetchFromConnectedPanel(currentVersion: string): Promise<ExtensionUpdateInfo | null> {
  const session = await getSession()
  if (!session)
    return null
  const prefs = await getPreferences()
  const lang = resolveLang(prefs.lang)
  const payload = await fetchPanelExtensionRelease(session, lang)
  return parsePanelExtensionRelease(payload, currentVersion, Date.now())
}

async function runUpdateCheck(force: boolean): Promise<ExtensionUpdateInfo> {
  const currentVersion = getInstalledExtensionVersion()
  if (!currentVersion)
    throw new Error('Unable to read current extension version')

  if (!force) {
    const cached = await getValidCachedUpdateInfo()
    if (cached && Date.now() - cached.checkedAt < AUTO_CHECK_CACHE_TTL_MS) {
      return cached
    }
  }

  let resolved: ExtensionUpdateInfo | null = null
  if (force) {
    // 手动检查优先直连 GitHub 获取最实时版本，失败或限流时自动回退至已连接面板服务端接口
    resolved = await fetchFromGitHub(currentVersion, 7500)
    if (!resolved)
      resolved = await fetchFromConnectedPanel(currentVersion)
  }
  else {
    // 后台自动检查优先走已连接面板（复用服务端缓存且兼容代理环境），无有效结果时回退直连 GitHub
    resolved = await fetchFromConnectedPanel(currentVersion)
    if (!resolved)
      resolved = await fetchFromGitHub(currentVersion, 8000)
  }

  if (!resolved)
    throw new Error('Failed to check latest extension release')

  await setUpdateCache(resolved)
  return resolved
}

export async function checkExtensionUpdate(force = false): Promise<ExtensionUpdateInfo> {
  if (!force && inflightCheck)
    return inflightCheck

  const task = runUpdateCheck(force).finally(() => {
    if (inflightCheck === task)
      inflightCheck = null
  })
  inflightCheck = task
  return task
}
