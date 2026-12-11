import { describe, expect, it } from 'vitest'
import {
  isBlankNewTabUrl,
  normalizeNewTabTargetUrl,
  resolveEffectiveNewTabUrl,
  shouldRedirectCreatedTab,
} from '@/shared/newTab'

describe('newTab redirect rules & URL normalization', () => {
  it('identifies blank new tab URLs across Chromium browsers and ignores normal pages', () => {
    expect(isBlankNewTabUrl('chrome://newtab/')).toBe(true)
    expect(isBlankNewTabUrl('chrome://new-tab-page/')).toBe(true)
    expect(isBlankNewTabUrl('edge://newtab/')).toBe(true)
    expect(isBlankNewTabUrl('brave://newtab/')).toBe(true)
    expect(isBlankNewTabUrl('vivaldi://newtab/')).toBe(true)
    expect(isBlankNewTabUrl('opera://startpage/')).toBe(true)
    expect(isBlankNewTabUrl('about:newtab')).toBe(true)

    // 严禁误伤普通网页、设置页、about:blank 弹窗
    expect(isBlankNewTabUrl('about:blank')).toBe(false)
    expect(isBlankNewTabUrl('chrome://settings/')).toBe(false)
    expect(isBlankNewTabUrl('https://github.com')).toBe(false)
    expect(isBlankNewTabUrl('')).toBe(false)
  })

  it('normalizes valid http/https URLs including bare hosts, ports, and paths while rejecting unsafe schemes', () => {
    expect(normalizeNewTabTargetUrl('https://ange.ok1248.cn:4433/')).toBe('https://ange.ok1248.cn:4433')
    expect(normalizeNewTabTargetUrl('https://ange.ok1248.cn:4433/#/work')).toBe('https://ange.ok1248.cn:4433/#/work')
    expect(normalizeNewTabTargetUrl('ange.ok1248.cn:4433')).toBe('https://ange.ok1248.cn:4433')
    expect(normalizeNewTabTargetUrl('localhost:3005')).toBe('http://localhost:3005')
    expect(normalizeNewTabTargetUrl('192.168.3.12:3005')).toBe('http://192.168.3.12:3005')
    expect(normalizeNewTabTargetUrl('github.com/kermit6060-png')).toBe('https://github.com/kermit6060-png')

    expect(normalizeNewTabTargetUrl('')).toBe('')
    expect(normalizeNewTabTargetUrl('javascript:alert(1)')).toBe('')
    expect(normalizeNewTabTargetUrl('file:///etc/passwd')).toBe('')
    expect(normalizeNewTabTargetUrl('chrome://extensions')).toBe('')
    expect(normalizeNewTabTargetUrl('about:blank')).toBe('')
    expect(normalizeNewTabTargetUrl('invalid host name')).toBe('')
    expect(normalizeNewTabTargetUrl('singleword')).toBe('')
  })

  it('resolves effective redirect URL with custom override and panel origin fallback', () => {
    expect(
      resolveEffectiveNewTabUrl({
        enabled: false,
        customUrl: 'https://example.com',
        sessionOrigin: 'https://ange.ok1248.cn:4433',
        lastPanelOrigin: 'http://192.168.3.12:3005',
      }),
    ).toBe('')

    // 默认跟随当前面板地址
    expect(
      resolveEffectiveNewTabUrl({
        enabled: true,
        customUrl: '',
        sessionOrigin: 'https://ange.ok1248.cn:4433',
        lastPanelOrigin: 'http://192.168.3.12:3005',
      }),
    ).toBe('https://ange.ok1248.cn:4433')

    // 用户自定义网址优先于当前面板
    expect(
      resolveEffectiveNewTabUrl({
        enabled: true,
        customUrl: 'https://ange.ok1248.cn:4433/#/custom',
        sessionOrigin: 'https://ange.ok1248.cn:4433',
        lastPanelOrigin: '',
      }),
    ).toBe('https://ange.ok1248.cn:4433/#/custom')

    // 临时断开连接时回退到上次面板地址
    expect(
      resolveEffectiveNewTabUrl({
        enabled: true,
        customUrl: '',
        sessionOrigin: '',
        lastPanelOrigin: 'http://192.168.3.12:3005',
      }),
    ).toBe('http://192.168.3.12:3005')

    // 均为空时不跳转
    expect(
      resolveEffectiveNewTabUrl({
        enabled: true,
        customUrl: '',
        sessionOrigin: '',
        lastPanelOrigin: '',
      }),
    ).toBe('')
  })

  it('redirects only newly created blank new-tab pages with valid tab id', () => {
    expect(shouldRedirectCreatedTab({ id: 12, pendingUrl: 'chrome://newtab/' })).toBe(true)
    expect(shouldRedirectCreatedTab({ id: 15, url: 'edge://newtab/' })).toBe(true)
    expect(shouldRedirectCreatedTab({ id: 16, pendingUrl: 'https://github.com' })).toBe(false)
    expect(shouldRedirectCreatedTab({ id: 17, pendingUrl: 'about:blank' })).toBe(false)
    expect(shouldRedirectCreatedTab({ pendingUrl: 'chrome://newtab/' })).toBe(false)
  })
})
