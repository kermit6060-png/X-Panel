import { describe, expect, it } from 'vitest'
import {
  compareVersions,
  extractExplicitExtensionVersion,
  formatVersionLabel,
  isTrustedExtensionDownloadUrl,
  parsePanelExtensionRelease,
  pickLatestExtensionRelease,
} from '@/shared/update'

describe('extension update utilities', () => {
  it('compares semantic versions accurately', () => {
    expect(compareVersions('1.0.5', '1.0.5')).toBe(0)
    expect(compareVersions('v1.0.6', '1.0.5')).toBe(1)
    expect(compareVersions('1.0.5', '1.0.10')).toBe(-1)
    expect(compareVersions('1.1.0', '1.0.9')).toBe(1)
    expect(compareVersions('1.0.5', '1.0.5.0')).toBe(0)
    expect(formatVersionLabel('1.0.5')).toBe('v1.0.5')
    expect(formatVersionLabel('v1.0.6')).toBe('v1.0.6')
  })

  it('extracts explicit extension version without confusing panel releases', () => {
    expect(extractExplicitExtensionVersion('ext-v1.0.6', 'ange-panel-extension.zip')).toBe('1.0.6')
    expect(extractExplicitExtensionVersion('extension-v1.1.0', 'ange-panel-extension.zip')).toBe('1.1.0')
    expect(extractExplicitExtensionVersion('v2.40', 'ange-panel-extension-v1.0.6.zip')).toBe('1.0.6')
    expect(extractExplicitExtensionVersion('v2.40', 'ange-panel-extension.zip')).toBe('')
    expect(extractExplicitExtensionVersion('v2.28', 'ange-panel-extension_2.28.zip')).toBe('')
    expect(extractExplicitExtensionVersion('v2.28', 'ange-panel-extension-v2.28.zip')).toBe('')
  })

  it('validates only trusted https GitHub download URLs', () => {
    expect(isTrustedExtensionDownloadUrl('https://github.com/liandu2024/AnGe-Panel/releases/download/ext-v1.0.6/ange-panel-extension.zip')).toBe(true)
    expect(isTrustedExtensionDownloadUrl('https://objects.githubusercontent.com/assets/ext.zip')).toBe(true)
    expect(isTrustedExtensionDownloadUrl('http://github.com/liandu2024/AnGe-Panel/releases/download/ext-v1.0.6/ange-panel-extension.zip')).toBe(false)
    expect(isTrustedExtensionDownloadUrl('https://evil.example.com/ange-panel-extension.zip')).toBe(false)
  })

  it('picks highest dedicated extension release and ignores panel-only tags and drafts', () => {
    const picked = pickLatestExtensionRelease(
      [
        {
          tag_name: 'v2.40',
          published_at: '2026-12-08T00:00:00Z',
          html_url: 'https://github.com/liandu2024/AnGe-Panel/releases/tag/v2.40',
          assets: [
            {
              name: 'ange-panel-extension.zip',
              browser_download_url: 'https://github.com/liandu2024/AnGe-Panel/releases/download/v2.40/ange-panel-extension.zip',
            },
          ],
        },
        {
          tag_name: 'ext-v1.0.7',
          draft: true,
          published_at: '2026-12-08T01:00:00Z',
          assets: [
            {
              name: 'ange-panel-extension.zip',
              browser_download_url: 'https://github.com/liandu2024/AnGe-Panel/releases/download/ext-v1.0.7/ange-panel-extension.zip',
            },
          ],
        },
        {
          tag_name: 'ext-v1.0.5',
          published_at: '2026-12-07T10:00:00Z',
          html_url: 'https://github.com/liandu2024/AnGe-Panel/releases/tag/ext-v1.0.5',
          assets: [
            {
              name: 'ange-panel-extension.zip',
              browser_download_url: 'https://github.com/liandu2024/AnGe-Panel/releases/download/ext-v1.0.5/ange-panel-extension.zip',
            },
          ],
        },
        {
          tag_name: 'ext-v1.0.6',
          published_at: '2026-12-08T06:00:00Z',
          html_url: 'https://github.com/liandu2024/AnGe-Panel/releases/tag/ext-v1.0.6',
          assets: [
            {
              name: 'ange-panel-extension.zip',
              browser_download_url: 'https://github.com/liandu2024/AnGe-Panel/releases/download/ext-v1.0.6/ange-panel-extension.zip',
            },
          ],
        },
      ],
      '1.0.5',
      1700000000000,
    )

    expect(picked).toEqual({
      currentVersion: '1.0.5',
      latestVersion: '1.0.6',
      hasUpdate: true,
      tagName: 'ext-v1.0.6',
      assetName: 'ange-panel-extension.zip',
      downloadUrl: 'https://github.com/liandu2024/AnGe-Panel/releases/download/ext-v1.0.6/ange-panel-extension.zip',
      releaseUrl: 'https://github.com/liandu2024/AnGe-Panel/releases/tag/ext-v1.0.6',
      checkedAt: 1700000000000,
      source: 'github_api',
    })
  })

  it('ignores legacy panel releases whose extension zip carries the panel version (e.g. v2.28)', () => {
    const picked = pickLatestExtensionRelease(
      [
        {
          tag_name: 'ext-v1.0.6',
          published_at: '2026-12-08T01:52:27Z',
          html_url: 'https://github.com/liandu2024/AnGe-Panel/releases/tag/ext-v1.0.6',
          assets: [
            {
              name: 'ange-panel-extension.zip',
              browser_download_url: 'https://github.com/liandu2024/AnGe-Panel/releases/download/ext-v1.0.6/ange-panel-extension.zip',
            },
          ],
        },
        {
          tag_name: 'v2.28',
          published_at: '2026-12-06T08:12:12Z',
          html_url: 'https://github.com/liandu2024/AnGe-Panel/releases/tag/v2.28',
          assets: [
            {
              name: 'ange-panel-extension_2.28.zip',
              browser_download_url: 'https://github.com/liandu2024/AnGe-Panel/releases/download/v2.28/ange-panel-extension_2.28.zip',
            },
          ],
        },
      ],
      '1.0.6',
      1700000000000,
    )

    expect(picked).toMatchObject({
      currentVersion: '1.0.6',
      latestVersion: '1.0.6',
      hasUpdate: false,
      tagName: 'ext-v1.0.6',
    })
  })

  it('parses panel extension release payload and rejects fallback or non-extension tags', () => {
    expect(
      parsePanelExtensionRelease(
        {
          tagName: 'ext-v1.0.6',
          version: '1.0.6',
          assetName: 'ange-panel-extension.zip',
          downloadUrl: 'https://github.com/liandu2024/AnGe-Panel/releases/download/ext-v1.0.6/ange-panel-extension.zip',
          releaseUrl: 'https://github.com/liandu2024/AnGe-Panel/releases/tag/ext-v1.0.6',
          source: 'github_api',
        },
        '1.0.5',
        123,
      ),
    ).toMatchObject({
      latestVersion: '1.0.6',
      hasUpdate: true,
      source: 'panel_api',
    })

    expect(
      parsePanelExtensionRelease(
        {
          tagName: 'v2.40',
          version: '2.40',
          assetName: 'ange-panel-extension.zip',
          downloadUrl: 'https://github.com/liandu2024/AnGe-Panel/releases/download/v2.40/ange-panel-extension.zip',
          source: 'github_api',
        },
        '1.0.5',
      ),
    ).toBeNull()

    expect(
      parsePanelExtensionRelease(
        {
          downloadUrl: 'https://github.com/liandu2024/AnGe-Panel/releases/latest/download/ange-panel-extension.zip',
          source: 'fallback',
        },
        '1.0.5',
      ),
    ).toBeNull()
  })
})
