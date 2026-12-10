import type { ResolvedLang } from './types'

export type BrowserProfileId =
  | 'chrome'
  | 'edge'
  | 'brave'
  | 'vivaldi'
  | 'opera'
  | 'arc'
  | 'browser360'
  | 'qq'
  | 'quark'
  | 'yandex'
  | 'generic'

export interface BrowserSettingsProfile {
  id: BrowserProfileId
  names: Record<ResolvedLang, string>
  homeLabels: Record<ResolvedLang, string>
  startupLabels: Record<ResolvedLang, string>
  homeSettingsUrl: string
  startupSettingsUrl: string
  fallbackHomeSettingsUrl: string
  fallbackStartupSettingsUrl: string
}

const DEFAULT_HOME_URL = 'chrome://settings/appearance'
const DEFAULT_STARTUP_URL = 'chrome://settings/onStartup'

const BROWSER_PROFILES: Record<BrowserProfileId, BrowserSettingsProfile> = {
  chrome: {
    id: 'chrome',
    names: { 'zh-CN': 'Chrome', 'zh-TW': 'Chrome', 'en-US': 'Chrome' },
    homeLabels: { 'zh-CN': '主页', 'zh-TW': '首頁', 'en-US': 'Home' },
    startupLabels: { 'zh-CN': '起始页面', 'zh-TW': '起始網頁', 'en-US': 'Startup' },
    homeSettingsUrl: 'chrome://settings/appearance',
    startupSettingsUrl: 'chrome://settings/onStartup',
    fallbackHomeSettingsUrl: DEFAULT_HOME_URL,
    fallbackStartupSettingsUrl: DEFAULT_STARTUP_URL,
  },
  edge: {
    id: 'edge',
    names: { 'zh-CN': 'Edge', 'zh-TW': 'Edge', 'en-US': 'Edge' },
    homeLabels: { 'zh-CN': '主页', 'zh-TW': '首頁', 'en-US': 'Home' },
    startupLabels: { 'zh-CN': '启动页', 'zh-TW': '啟動頁面', 'en-US': 'Start page' },
    homeSettingsUrl: 'edge://settings/startHomeNTP',
    startupSettingsUrl: 'edge://settings/startHomeNTP',
    fallbackHomeSettingsUrl: DEFAULT_HOME_URL,
    fallbackStartupSettingsUrl: DEFAULT_STARTUP_URL,
  },
  brave: {
    id: 'brave',
    names: { 'zh-CN': 'Brave', 'zh-TW': 'Brave', 'en-US': 'Brave' },
    homeLabels: { 'zh-CN': '主页', 'zh-TW': '首頁', 'en-US': 'Home' },
    startupLabels: { 'zh-CN': '启动页', 'zh-TW': '啟動頁面', 'en-US': 'Get Started' },
    homeSettingsUrl: 'brave://settings/appearance',
    startupSettingsUrl: 'brave://settings/getStarted',
    fallbackHomeSettingsUrl: DEFAULT_HOME_URL,
    fallbackStartupSettingsUrl: DEFAULT_STARTUP_URL,
  },
  vivaldi: {
    id: 'vivaldi',
    names: { 'zh-CN': 'Vivaldi', 'zh-TW': 'Vivaldi', 'en-US': 'Vivaldi' },
    homeLabels: { 'zh-CN': '主页', 'zh-TW': '首頁', 'en-US': 'Homepage' },
    startupLabels: { 'zh-CN': '启动页', 'zh-TW': '啟動頁面', 'en-US': 'Startup' },
    homeSettingsUrl: 'vivaldi://settings/general/',
    startupSettingsUrl: 'vivaldi://settings/general/',
    fallbackHomeSettingsUrl: DEFAULT_HOME_URL,
    fallbackStartupSettingsUrl: DEFAULT_STARTUP_URL,
  },
  opera: {
    id: 'opera',
    names: { 'zh-CN': 'Opera', 'zh-TW': 'Opera', 'en-US': 'Opera' },
    homeLabels: { 'zh-CN': '主页', 'zh-TW': '首頁', 'en-US': 'Home' },
    startupLabels: { 'zh-CN': '启动页', 'zh-TW': '啟動頁面', 'en-US': 'Startup' },
    homeSettingsUrl: 'opera://settings/onStartup',
    startupSettingsUrl: 'opera://settings/onStartup',
    fallbackHomeSettingsUrl: DEFAULT_HOME_URL,
    fallbackStartupSettingsUrl: DEFAULT_STARTUP_URL,
  },
  arc: {
    id: 'arc',
    names: { 'zh-CN': 'Arc', 'zh-TW': 'Arc', 'en-US': 'Arc' },
    homeLabels: { 'zh-CN': '主页', 'zh-TW': '首頁', 'en-US': 'Home' },
    startupLabels: { 'zh-CN': '启动页', 'zh-TW': '啟動頁面', 'en-US': 'Startup' },
    homeSettingsUrl: DEFAULT_HOME_URL,
    startupSettingsUrl: DEFAULT_STARTUP_URL,
    fallbackHomeSettingsUrl: DEFAULT_HOME_URL,
    fallbackStartupSettingsUrl: DEFAULT_STARTUP_URL,
  },
  browser360: {
    id: 'browser360',
    names: { 'zh-CN': '360浏览器', 'zh-TW': '360瀏覽器', 'en-US': '360' },
    homeLabels: { 'zh-CN': '主页', 'zh-TW': '首頁', 'en-US': 'Home' },
    startupLabels: { 'zh-CN': '启动页', 'zh-TW': '啟動頁面', 'en-US': 'Startup' },
    homeSettingsUrl: DEFAULT_HOME_URL,
    startupSettingsUrl: DEFAULT_STARTUP_URL,
    fallbackHomeSettingsUrl: DEFAULT_HOME_URL,
    fallbackStartupSettingsUrl: DEFAULT_STARTUP_URL,
  },
  qq: {
    id: 'qq',
    names: { 'zh-CN': 'QQ浏览器', 'zh-TW': 'QQ瀏覽器', 'en-US': 'QQ Browser' },
    homeLabels: { 'zh-CN': '主页', 'zh-TW': '首頁', 'en-US': 'Home' },
    startupLabels: { 'zh-CN': '启动页', 'zh-TW': '啟動頁面', 'en-US': 'Startup' },
    homeSettingsUrl: DEFAULT_HOME_URL,
    startupSettingsUrl: DEFAULT_STARTUP_URL,
    fallbackHomeSettingsUrl: DEFAULT_HOME_URL,
    fallbackStartupSettingsUrl: DEFAULT_STARTUP_URL,
  },
  quark: {
    id: 'quark',
    names: { 'zh-CN': '夸克', 'zh-TW': '夸克', 'en-US': 'Quark' },
    homeLabels: { 'zh-CN': '主页', 'zh-TW': '首頁', 'en-US': 'Home' },
    startupLabels: { 'zh-CN': '启动页', 'zh-TW': '啟動頁面', 'en-US': 'Startup' },
    homeSettingsUrl: DEFAULT_HOME_URL,
    startupSettingsUrl: DEFAULT_STARTUP_URL,
    fallbackHomeSettingsUrl: DEFAULT_HOME_URL,
    fallbackStartupSettingsUrl: DEFAULT_STARTUP_URL,
  },
  yandex: {
    id: 'yandex',
    names: { 'zh-CN': 'Yandex', 'zh-TW': 'Yandex', 'en-US': 'Yandex' },
    homeLabels: { 'zh-CN': '主页', 'zh-TW': '首頁', 'en-US': 'Home' },
    startupLabels: { 'zh-CN': '启动页', 'zh-TW': '啟動頁面', 'en-US': 'Startup' },
    homeSettingsUrl: 'browser://settings/',
    startupSettingsUrl: 'browser://settings/',
    fallbackHomeSettingsUrl: DEFAULT_HOME_URL,
    fallbackStartupSettingsUrl: DEFAULT_STARTUP_URL,
  },
  generic: {
    id: 'generic',
    names: { 'zh-CN': '浏览器', 'zh-TW': '瀏覽器', 'en-US': 'Browser' },
    homeLabels: { 'zh-CN': '主页', 'zh-TW': '首頁', 'en-US': 'Home' },
    startupLabels: { 'zh-CN': '启动页', 'zh-TW': '啟動頁面', 'en-US': 'Startup' },
    homeSettingsUrl: DEFAULT_HOME_URL,
    startupSettingsUrl: DEFAULT_STARTUP_URL,
    fallbackHomeSettingsUrl: DEFAULT_HOME_URL,
    fallbackStartupSettingsUrl: DEFAULT_STARTUP_URL,
  },
}

const ALLOWED_BROWSER_SETTINGS_PREFIXES = [
  'chrome://settings/',
  'edge://settings/',
  'brave://settings/',
  'vivaldi://settings/',
  'opera://settings/',
  'browser://settings/',
]

export function isAllowedBrowserSettingsUrl(raw?: string): boolean {
  const clean = (raw || '').trim().toLowerCase()
  if (!clean)
    return false
  return ALLOWED_BROWSER_SETTINGS_PREFIXES.some(prefix => clean.startsWith(prefix))
}

export function detectBrowserProfile(
  userAgent = typeof navigator !== 'undefined' ? navigator.userAgent : '',
  brands?: ReadonlyArray<{ brand: string }>,
  isBraveFlag?: boolean,
): BrowserSettingsProfile {
  const nav = typeof navigator !== 'undefined'
    ? (navigator as Navigator & {
      brave?: unknown
      userAgentData?: { brands?: ReadonlyArray<{ brand: string }> }
    })
    : undefined

  const detectedBrave = isBraveFlag ?? Boolean(nav?.brave)
  if (detectedBrave)
    return BROWSER_PROFILES.brave

  const brandList = brands ?? nav?.userAgentData?.brands
  if (Array.isArray(brandList)) {
    if (brandList.some(b => /edge/i.test(b.brand)))
      return BROWSER_PROFILES.edge
    if (brandList.some(b => /brave/i.test(b.brand)))
      return BROWSER_PROFILES.brave
    if (brandList.some(b => /opera/i.test(b.brand)))
      return BROWSER_PROFILES.opera
    if (brandList.some(b => /vivaldi/i.test(b.brand)))
      return BROWSER_PROFILES.vivaldi
    if (brandList.some(b => /\barc\b/i.test(b.brand)))
      return BROWSER_PROFILES.arc
    if (brandList.some(b => /yandex/i.test(b.brand)))
      return BROWSER_PROFILES.yandex
    if (brandList.some(b => /360/i.test(b.brand)))
      return BROWSER_PROFILES.browser360
    if (brandList.some(b => /qq\s*browser/i.test(b.brand)))
      return BROWSER_PROFILES.qq
    if (brandList.some(b => /quark/i.test(b.brand)))
      return BROWSER_PROFILES.quark
    if (brandList.some(b => /google chrome/i.test(b.brand)))
      return BROWSER_PROFILES.chrome
  }

  if (/\bEdg(?:e|A|iOS)?\//i.test(userAgent))
    return BROWSER_PROFILES.edge
  if (/\bBrave\//i.test(userAgent))
    return BROWSER_PROFILES.brave
  if (/\b(?:OPR|Opera)\//i.test(userAgent))
    return BROWSER_PROFILES.opera
  if (/\bVivaldi\//i.test(userAgent))
    return BROWSER_PROFILES.vivaldi
  if (/\bYaBrowser\//i.test(userAgent))
    return BROWSER_PROFILES.yandex
  if (/(?:QIHU\s*360|360SE|360EE)/i.test(userAgent))
    return BROWSER_PROFILES.browser360
  if (/\bQQBrowser\//i.test(userAgent))
    return BROWSER_PROFILES.qq
  if (/\bQuark\//i.test(userAgent))
    return BROWSER_PROFILES.quark
  if (/\bArc\//i.test(userAgent))
    return BROWSER_PROFILES.arc
  if (/\b(?:SamsungBrowser|UCBrowser|Maxthon|MetaSr|LBBROWSER)\//i.test(userAgent))
    return BROWSER_PROFILES.generic
  if (/\bChrome\//i.test(userAgent))
    return BROWSER_PROFILES.chrome

  return BROWSER_PROFILES.generic
}
