import { describe, expect, it } from 'vitest'
import { detectBrowserProfile, isAllowedBrowserSettingsUrl } from '@/shared/browserInfo'

describe('browserInfo profile detection & settings URL guard', () => {
  it('identifies Chrome with aligned homepage and startup labels', () => {
    const profile = detectBrowserProfile(
      'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/134.0.0.0 Safari/537.36',
      [{ brand: 'Google Chrome' }],
      false,
    )
    expect(profile.id).toBe('chrome')
    expect(profile.names['zh-CN']).toBe('Chrome')
    expect(profile.homeLabels['zh-CN']).toBe('主页')
    expect(profile.startupLabels['zh-CN']).toBe('起始页面')
    expect(profile.homeLabels['zh-TW']).toBe('首頁')
    expect(profile.startupLabels['zh-TW']).toBe('起始網頁')
    expect(profile.homeLabels['en-US']).toBe('Home')
    expect(profile.startupLabels['en-US']).toBe('Startup')
    expect(profile.homeSettingsUrl).toBe('chrome://settings/appearance')
    expect(profile.startupSettingsUrl).toBe('chrome://settings/onStartup')
  })

  it('identifies Edge with aligned 启动页 label and edge://settings URL', () => {
    const profile = detectBrowserProfile(
      'Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/134.0.0.0 Safari/537.36 Edg/134.0.0.0',
      [{ brand: 'Microsoft Edge' }],
      false,
    )
    expect(profile.id).toBe('edge')
    expect(profile.names['zh-CN']).toBe('Edge')
    expect(profile.homeLabels['zh-CN']).toBe('主页')
    expect(profile.startupLabels['zh-CN']).toBe('启动页')
    expect(profile.startupLabels['en-US']).toBe('Start page')
    expect(profile.homeSettingsUrl).toBe('edge://settings/startHomeNTP')
    expect(profile.startupSettingsUrl).toBe('edge://settings/startHomeNTP')
  })

  it('identifies Brave via navigator.brave flag even when UA spoofs Chrome', () => {
    const profile = detectBrowserProfile(
      'Mozilla/5.0 Chrome/134.0.0.0 Safari/537.36',
      [{ brand: 'Google Chrome' }],
      true,
    )
    expect(profile.id).toBe('brave')
    expect(profile.names['zh-CN']).toBe('Brave')
    expect(profile.homeLabels['zh-CN']).toBe('主页')
    expect(profile.startupLabels['zh-CN']).toBe('启动页')
    expect(profile.homeSettingsUrl).toBe('brave://settings/appearance')
    expect(profile.startupSettingsUrl).toBe('brave://settings/getStarted')
  })

  it('identifies Opera, Vivaldi, Yandex, 360, QQ, Quark, and Arc browsers', () => {
    expect(detectBrowserProfile('Mozilla/5.0 Chrome/134.0.0.0 Safari/537.36 OPR/118.0.0.0', [], false).id).toBe('opera')
    expect(detectBrowserProfile('Mozilla/5.0 Chrome/134.0.0.0 Safari/537.36 Vivaldi/7.1', [], false).id).toBe('vivaldi')
    expect(detectBrowserProfile('Mozilla/5.0 Chrome/134.0.0.0 YaBrowser/25.1', [], false).id).toBe('yandex')
    expect(detectBrowserProfile('Mozilla/5.0 Chrome/134.0.0.0 QIHU 360SE', [], false).names['zh-CN']).toBe('360浏览器')
    expect(detectBrowserProfile('Mozilla/5.0 Chrome/134.0.0.0 QQBrowser/13.0', [], false).names['zh-CN']).toBe('QQ浏览器')
    expect(detectBrowserProfile('Mozilla/5.0 Chrome/134.0.0.0 Quark/3.5', [], false).names['zh-CN']).toBe('夸克')
    expect(detectBrowserProfile('', [{ brand: 'Arc' }], false).id).toBe('arc')
  })

  it('falls back to generic 浏览器 label for unknown browsers', () => {
    const unknownUa = detectBrowserProfile('Mozilla/5.0 CustomBrowser/1.0 Safari/537.36', [], false)
    expect(unknownUa.id).toBe('generic')
    expect(unknownUa.names['zh-CN']).toBe('浏览器')
    expect(unknownUa.names['zh-TW']).toBe('瀏覽器')
    expect(unknownUa.names['en-US']).toBe('Browser')
    expect(unknownUa.homeLabels['zh-CN']).toBe('主页')
    expect(unknownUa.startupLabels['zh-CN']).toBe('启动页')

    const genericChromium = detectBrowserProfile('Mozilla/5.0 Chrome/134.0.0.0 UCBrowser/15.0', [], false)
    expect(genericChromium.id).toBe('generic')
  })

  it('strictly allows only browser settings scheme prefixes', () => {
    expect(isAllowedBrowserSettingsUrl('chrome://settings/appearance')).toBe(true)
    expect(isAllowedBrowserSettingsUrl('chrome://settings/onStartup')).toBe(true)
    expect(isAllowedBrowserSettingsUrl('edge://settings/startHomeNTP')).toBe(true)
    expect(isAllowedBrowserSettingsUrl('brave://settings/getStarted')).toBe(true)
    expect(isAllowedBrowserSettingsUrl('vivaldi://settings/general/')).toBe(true)
    expect(isAllowedBrowserSettingsUrl('opera://settings/onStartup')).toBe(true)
    expect(isAllowedBrowserSettingsUrl('browser://settings/')).toBe(true)

    expect(isAllowedBrowserSettingsUrl('')).toBe(false)
    expect(isAllowedBrowserSettingsUrl('chrome://extensions')).toBe(false)
    expect(isAllowedBrowserSettingsUrl('https://evil.example/chrome://settings/')).toBe(false)
    expect(isAllowedBrowserSettingsUrl('javascript:alert(1)')).toBe(false)
    expect(isAllowedBrowserSettingsUrl('file:///etc/passwd')).toBe(false)
  })
})
