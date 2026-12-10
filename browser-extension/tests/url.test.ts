import { describe, expect, it } from 'vitest'
import {
  detectBrowserBrand,
  extractDomainParts,
  extractItemDomainKey,
  extractPrimaryDomainLabel,
  extractSyncDedupKey,
  extractTitlePrefix,
  formatCompactUrlDisplay,
  formatUrlToRoot,
  isSupportedPageUrl,
  normalizePanelOriginInput,
  normalizeUrlForExactMatch,
} from '@/shared/url'

describe('url utilities (AnGe-Panel parity)', () => {
  it('simplifies website URLs to root origin while preserving non-default port', () => {
    expect(formatUrlToRoot('https://github.com/vercel/next.js/issues/1420?tab=1#top')).toBe('https://github.com')
    expect(formatUrlToRoot('http://192.168.1.10:3005/panel/settings')).toBe('http://192.168.1.10:3005')
    expect(formatUrlToRoot('https://example.com:443/path')).toBe('https://example.com')
    expect(formatUrlToRoot('chrome://extensions')).toBe('')
  })

  it('checks supported http/https URLs strictly', () => {
    expect(isSupportedPageUrl('https://github.com')).toBe(true)
    expect(isSupportedPageUrl('http://localhost:3005')).toBe(true)
    expect(isSupportedPageUrl('chrome://settings')).toBe(false)
    expect(isSupportedPageUrl('edge://favorites')).toBe(false)
    expect(isSupportedPageUrl('javascript:alert(1)')).toBe(false)
    expect(isSupportedPageUrl('about:blank')).toBe(false)
  })

  it('extracts subdomain prefix & primary domain matching main AnGe-Panel behavior', () => {
    expect(extractDomainParts('https://docs.github.com/zh')).toEqual({ prefix: 'docs', domain: 'github' })
    expect(extractDomainParts('https://www.baidu.com/s?wd=1')).toEqual({ prefix: '', domain: 'baidu' })
    expect(extractDomainParts('https://news.bbc.co.uk/world')).toEqual({ prefix: 'news', domain: 'bbc' })

    expect(extractTitlePrefix('https://docs.github.com/zh')).toBe('Docs')
    expect(extractTitlePrefix('https://www.github.com/vercel')).toBe('Github')
    expect(extractTitlePrefix('http://192.168.1.10:3005')).toBe('192.168.1.10')

    expect(extractPrimaryDomainLabel('https://docs.github.com/zh')).toBe('Github.com')
    expect(extractPrimaryDomainLabel('https://news.bbc.co.uk/world')).toBe('Bbc.co.uk')
    expect(extractPrimaryDomainLabel('http://192.168.1.10:3005/home')).toBe('192.168.1.10:3005')
  })

  it('computes domain dedup key identical to Go backend extractItemDomainKey', () => {
    expect(extractItemDomainKey('https://www.google.com/search?q=1')).toBe('www.google.com')
    expect(extractItemDomainKey('http://WWW.GOOGLE.COM:80/foo')).toBe('www.google.com')
    expect(extractItemDomainKey('https://mail.google.com:443/mail')).toBe('mail.google.com')
    expect(extractItemDomainKey('http://192.168.3.21:3005/a')).toBe('192.168.3.21:3005')
    expect(extractItemDomainKey('http://192.168.3.21:8080/b')).toBe('192.168.3.21:8080')
  })

  it('normalizes exact URL match without trailing slash or default port sensitivity', () => {
    expect(normalizeUrlForExactMatch('https://GitHub.com/')).toBe('https://github.com')
    expect(normalizeUrlForExactMatch('https://github.com')).toBe('https://github.com')
    expect(normalizeUrlForExactMatch('https://GITHUB.COM:443/a/b/')).toBe('https://github.com/a/b')
    expect(normalizeUrlForExactMatch('https://github.com/a/b')).toBe('https://github.com/a/b')
    expect(normalizeUrlForExactMatch('https://github.com/a/b?tab=readme#top')).toBe('https://github.com/a/b?tab=readme#top')
    expect(normalizeUrlForExactMatch('http://192.168.1.10:80/panel/')).toBe('http://192.168.1.10/panel')
    expect(normalizeUrlForExactMatch('http://192.168.1.10:3005/panel/')).toBe('http://192.168.1.10:3005/panel')
  })

  it('computes sync dedup key by domain or exact URL and formats compact URL display', () => {
    expect(extractSyncDedupKey('https://github.com/org/repo1', 'domain')).toBe('github.com')
    expect(extractSyncDedupKey('https://github.com/org/repo2', 'domain')).toBe('github.com')
    expect(extractSyncDedupKey('https://github.com/org/repo1/', 'url')).toBe('https://github.com/org/repo1')
    expect(extractSyncDedupKey('https://github.com/org/repo2', 'url')).toBe('https://github.com/org/repo2')

    expect(formatCompactUrlDisplay('https://github.com/liandu2024/AnGe-Panel/')).toBe('github.com/liandu2024/AnGe-Panel')
    expect(formatCompactUrlDisplay('http://192.168.1.10:3005/')).toBe('192.168.1.10:3005')
  })

  it('detects Chrome, Edge, and generic Chromium browser brands', () => {
    expect(detectBrowserBrand('Mozilla/5.0 Chrome/130.0.0.0 Safari/537.36 Edg/130.0.0.0', [])).toBe('edge')
    expect(detectBrowserBrand('Mozilla/5.0 Chrome/130.0.0.0 Safari/537.36', [])).toBe('chrome')
    expect(detectBrowserBrand('Mozilla/5.0 Chrome/130.0.0.0 Safari/537.36 OPR/114.0.0.0', [])).toBe('generic')
    expect(detectBrowserBrand('', [{ brand: 'Microsoft Edge' }])).toBe('edge')
    expect(detectBrowserBrand('', [{ brand: 'Google Chrome' }])).toBe('chrome')
  })

  it('normalizes manual panel origin input with http fallback for LAN IP and localhost', () => {
    expect(normalizePanelOriginInput('192.168.3.12:3005')).toBe('http://192.168.3.12:3005')
    expect(normalizePanelOriginInput('http://192.168.3.12:3005/#/home')).toBe('http://192.168.3.12:3005')
    expect(normalizePanelOriginInput('localhost:3005')).toBe('http://localhost:3005')
    expect(normalizePanelOriginInput('ange.ok1248.cn:4433')).toBe('https://ange.ok1248.cn:4433')
    expect(normalizePanelOriginInput('https://ange.ok1248.cn:4433/path')).toBe('https://ange.ok1248.cn:4433')
    expect(normalizePanelOriginInput('chrome://settings')).toBe('')
    expect(normalizePanelOriginInput('javascript:alert(1)')).toBe('')
  })
})
