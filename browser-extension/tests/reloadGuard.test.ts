import { describe, expect, it } from 'vitest'
import {
  detectPendingDiskVersion,
  shouldAutoReloadOnPopupClose,
} from '@/shared/reloadGuard'

describe('extension disk reload guard', () => {
  it('detects pending disk version only when both versions are valid and differ', () => {
    expect(detectPendingDiskVersion('1.0.6', '1.0.7')).toBe('1.0.7')
    expect(detectPendingDiskVersion('v1.0.6', 'v1.0.7')).toBe('1.0.7')
    expect(detectPendingDiskVersion('1.0.7', '1.0.6')).toBe('1.0.6')
    expect(detectPendingDiskVersion('1.0.6', '1.0.6')).toBe('')
    expect(detectPendingDiskVersion('1.0.6', '1.0.6.0')).toBe('')
    expect(detectPendingDiskVersion('', '1.0.7')).toBe('')
    expect(detectPendingDiskVersion('1.0.6', '')).toBe('')
  })

  it('allows silent reload on popup close once per target version and prevents loops', () => {
    expect(
      shouldAutoReloadOnPopupClose({
        pendingVersion: '1.0.7',
        runtimeVersion: '1.0.6',
        lastAutoReloadedVersion: '',
      }),
    ).toBe(true)

    // 同一目标版本已自动重载过，禁止循环触发
    expect(
      shouldAutoReloadOnPopupClose({
        pendingVersion: '1.0.7',
        runtimeVersion: '1.0.6',
        lastAutoReloadedVersion: '1.0.7',
      }),
    ).toBe(false)

    // 覆盖到更新版本 1.0.8 后重新允许触发一次
    expect(
      shouldAutoReloadOnPopupClose({
        pendingVersion: '1.0.8',
        runtimeVersion: '1.0.6',
        lastAutoReloadedVersion: '1.0.7',
      }),
    ).toBe(true)

    // 运行版本已与磁盘一致，无需重载
    expect(
      shouldAutoReloadOnPopupClose({
        pendingVersion: '1.0.7',
        runtimeVersion: '1.0.7',
        lastAutoReloadedVersion: '',
      }),
    ).toBe(false)
  })
})
