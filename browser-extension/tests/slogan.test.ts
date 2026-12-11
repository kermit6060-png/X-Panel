import { describe, expect, it } from 'vitest'
import { EXTENSION_SLOGAN_MAX_LENGTH, sanitizeExtensionSlogan } from '@/shared/slogan'
import { translate } from '@/shared/i18n'

describe('extension slogan defaults and sanitization', () => {
  it('exposes updated default brandSlogan across locales', () => {
    expect(translate('zh-CN', 'brandSlogan')).toBe('一键收藏，快速访问')
    expect(translate('zh-TW', 'brandSlogan')).toBe('一鍵收藏，快速訪問')
    expect(translate('en-US', 'brandSlogan')).toBe('One-click save, instant access')
  })

  it('strips control characters, normalizes line breaks, and trims whitespace', () => {
    expect(sanitizeExtensionSlogan('  一键收藏\n快速访问\u0007  ')).toBe('一键收藏 快速访问')
    expect(sanitizeExtensionSlogan('   \t\r\n  ')).toBe('')
    expect(sanitizeExtensionSlogan(null)).toBe('')
    expect(sanitizeExtensionSlogan(123)).toBe('')
  })

  it('truncates long slogans by Unicode code points up to max length', () => {
    const longText = '书'.repeat(EXTENSION_SLOGAN_MAX_LENGTH + 15)
    const result = sanitizeExtensionSlogan(longText)
    expect(Array.from(result).length).toBe(EXTENSION_SLOGAN_MAX_LENGTH)
  })
})
