import { compareVersions, normalizeVersion } from './update'

export const POPUP_LIFECYCLE_PORT = 'ange-panel-popup-lifecycle'

export type PopupLifecycleMessage
  = | { type: 'ARM_RELOAD_ON_CLOSE'; targetVersion: string }
    | { type: 'CANCEL_ARMED_RELOAD' }

/**
 * 读取当前构建包（磁盘上的最新前端脚本）注入的版本号。
 * 当用户解压新版 zip 覆盖原扩展目录但尚未在浏览器中重载扩展时：
 * - 弹窗前端 JS 会直接从磁盘加载新版，readBuildVersion() 返回新版号；
 * - chrome.runtime.getManifest().version 仍停留在内存里的旧版号。
 */
export function readBuildVersion(): string {
  try {
    if (typeof __EXT_BUILD_VERSION__ === 'string')
      return normalizeVersion(__EXT_BUILD_VERSION__)
  }
  catch {
    // 非构建环境（如单元测试）安全降级
  }
  return ''
}

/**
 * 对比内存运行版本与磁盘构建版本：
 * 两者均有效且版本号不一致时返回待生效的磁盘版本号，否则返回空字符串。
 */
export function detectPendingDiskVersion(runtimeVersion: string, diskVersion: string): string {
  const normRuntime = normalizeVersion(runtimeVersion)
  const normDisk = normalizeVersion(diskVersion)
  if (!normRuntime || !normDisk)
    return ''
  if (compareVersions(normDisk, normRuntime) === 0)
    return ''
  return normDisk
}

/**
 * 判断弹窗关闭后后台是否应当静默执行一次 chrome.runtime.reload()：
 * 必须存在待生效版本号、与当前运行版本不同，且同一目标版本尚未自动重载过（防死循环）。
 */
export function shouldAutoReloadOnPopupClose(params: {
  pendingVersion: string
  runtimeVersion: string
  lastAutoReloadedVersion: string
}): boolean {
  const pending = detectPendingDiskVersion(params.runtimeVersion, params.pendingVersion)
  if (!pending)
    return false
  const last = normalizeVersion(params.lastAutoReloadedVersion)
  if (last && compareVersions(last, pending) === 0)
    return false
  return true
}
