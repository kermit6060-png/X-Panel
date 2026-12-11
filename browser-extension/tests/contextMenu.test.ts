import { describe, expect, it } from 'vitest'
import type { PanelGroupWithItems } from '@/shared/types'
import {
  buildContextMenuPlan,
  buildGroupMenuItemId,
  CTX_EMPTY_WEBPAGE_ID,
  CTX_EMPTY_WEBSITE_ID,
  CTX_NOT_CONNECTED_ID,
  CTX_ROOT_ID,
  CTX_WEBPAGE_ID,
  CTX_WEBSITE_ID,
  escapeContextMenuTitle,
  findDuplicateItemInTypeGroups,
  parseGroupMenuItemId,
  resolveContextSaveTarget,
} from '@/shared/contextMenu'

function makeGroup(
  id: number,
  title: string,
  groupType: 'website' | 'webpage',
  urls: string[] = [],
): PanelGroupWithItems {
  return {
    id,
    title,
    icon: 'lucide:folder',
    sort: id,
    groupType,
    isPrivate: false,
    items: urls.map((url, idx) => ({
      id: id * 100 + idx + 1,
      title: `Item ${idx + 1}`,
      url,
      openMethod: 2,
      sort: idx + 1,
      itemIconGroupId: id,
      icon: { itemType: 1, src: '', text: 'A', backgroundColor: '#0F766E' },
    })),
  }
}

describe('context menu 3-level plan & helpers', () => {
  it('builds a disconnected 2-level fallback menu when no panel session exists', () => {
    const plan = buildContextMenuPlan({
      connected: false,
      lang: 'zh-CN',
      websiteGroups: [],
      webpageGroups: [],
    })
    expect(plan.entries).toEqual([
      {
        id: CTX_ROOT_ID,
        title: '添加到 AnGe-Panel',
        enabled: true,
        contexts: ['page', 'link'],
      },
      {
        id: CTX_NOT_CONNECTED_ID,
        parentId: CTX_ROOT_ID,
        title: '尚未连接面板，点击打开 AnGe-Panel',
        enabled: true,
        contexts: ['page', 'link'],
      },
    ])
  })

  it('builds a 3-level cascading menu down to leaf categories for both website and webpage', () => {
    const plan = buildContextMenuPlan({
      connected: true,
      lang: 'zh-CN',
      websiteGroups: [
        { id: 10, title: '常用工具' },
        { id: 22, title: 'R&D 文档' },
      ],
      webpageGroups: [
        { id: 35, title: '稍后阅读' },
      ],
    })

    expect(plan.entries.map(e => [e.id, e.parentId, e.title, e.enabled])).toEqual([
      [CTX_ROOT_ID, undefined, '添加到 AnGe-Panel', true],
      [CTX_WEBSITE_ID, CTX_ROOT_ID, '网站导航', true],
      ['ange-panel-ctx-group:website:10', CTX_WEBSITE_ID, '常用工具', true],
      ['ange-panel-ctx-group:website:22', CTX_WEBSITE_ID, 'R&&D 文档', true],
      [CTX_WEBPAGE_ID, CTX_ROOT_ID, '网页收藏', true],
      ['ange-panel-ctx-group:webpage:35', CTX_WEBPAGE_ID, '稍后阅读', true],
    ])
  })

  it('renders disabled empty placeholders when a category has no groups', () => {
    const plan = buildContextMenuPlan({
      connected: true,
      lang: 'en-US',
      websiteGroups: [],
      webpageGroups: [],
    })
    const emptyWebsite = plan.entries.find(e => e.id === CTX_EMPTY_WEBSITE_ID)
    const emptyWebpage = plan.entries.find(e => e.id === CTX_EMPTY_WEBPAGE_ID)
    expect(emptyWebsite).toMatchObject({ parentId: CTX_WEBSITE_ID, title: 'No groups yet', enabled: false })
    expect(emptyWebpage).toMatchObject({ parentId: CTX_WEBPAGE_ID, title: 'No groups yet', enabled: false })
  })

  it('produces identical signatures for unchanged state and different signatures when groups or language change', () => {
    const base = buildContextMenuPlan({
      connected: true,
      lang: 'zh-CN',
      websiteGroups: [{ id: 1, title: '开发' }],
      webpageGroups: [{ id: 2, title: '文章' }],
    })
    const same = buildContextMenuPlan({
      connected: true,
      lang: 'zh-CN',
      websiteGroups: [{ id: 1, title: '开发' }],
      webpageGroups: [{ id: 2, title: '文章' }],
    })
    const renamed = buildContextMenuPlan({
      connected: true,
      lang: 'zh-CN',
      websiteGroups: [{ id: 1, title: '开发文档' }],
      webpageGroups: [{ id: 2, title: '文章' }],
    })
    const enLang = buildContextMenuPlan({
      connected: true,
      lang: 'en-US',
      websiteGroups: [{ id: 1, title: '开发' }],
      webpageGroups: [{ id: 2, title: '文章' }],
    })

    expect(base.signature).toBe(same.signature)
    expect(base.signature).not.toBe(renamed.signature)
    expect(base.signature).not.toBe(enLang.signature)
  })

  it('escapes ampersands and trims long titles safely', () => {
    expect(escapeContextMenuTitle('Q&A\t&\nDocs')).toBe('Q&&A && Docs')
    const longTitle = 'A'.repeat(60)
    expect(escapeContextMenuTitle(longTitle).length).toBe(48)
    expect(escapeContextMenuTitle(longTitle).endsWith('…')).toBe(true)
  })

  it('round-trips leaf menu item IDs and rejects malformed IDs', () => {
    const webId = buildGroupMenuItemId('website', 42)
    const pageId = buildGroupMenuItemId('webpage', 108)
    expect(parseGroupMenuItemId(webId)).toEqual({ groupType: 'website', groupId: 42 })
    expect(parseGroupMenuItemId(pageId)).toEqual({ groupType: 'webpage', groupId: 108 })

    expect(parseGroupMenuItemId(CTX_ROOT_ID)).toBeNull()
    expect(parseGroupMenuItemId('ange-panel-ctx-group:other:1')).toBeNull()
    expect(parseGroupMenuItemId('ange-panel-ctx-group:website:0')).toBeNull()
    expect(parseGroupMenuItemId('ange-panel-ctx-group:website:abc')).toBeNull()
    expect(parseGroupMenuItemId(123)).toBeNull()
  })

  it('detects duplicates identically to QuickAddView across website and webpage categories', () => {
    const websiteGroups = [
      makeGroup(1, '开发文档', 'website', ['https://docs.cloudflare.com/']),
    ]
    const webpageGroups = [
      makeGroup(2, '技术文章', 'webpage', ['https://docs.cloudflare.com/workers/get-started/']),
    ]

    // Website matches by domain or exact URL
    expect(
      findDuplicateItemInTypeGroups('website', 'https://docs.cloudflare.com/pages', websiteGroups)?.group.title,
    ).toBe('开发文档')
    expect(
      findDuplicateItemInTypeGroups('website', 'https://github.com', websiteGroups),
    ).toBeNull()

    // Webpage matches strictly by normalized URL (different path on same domain is allowed)
    expect(
      findDuplicateItemInTypeGroups('webpage', 'https://docs.cloudflare.com/workers/get-started', webpageGroups)?.group.title,
    ).toBe('技术文章')
    expect(
      findDuplicateItemInTypeGroups('webpage', 'https://docs.cloudflare.com/workers/pricing', webpageGroups),
    ).toBeNull()
  })

  it('resolves context menu save targets for pages, links, and rejects internal browser URLs', () => {
    const webTarget = resolveContextSaveTarget('website', {
      pageUrl: 'https://docs.cloudflare.com/workers/get-started',
      tabTitle: 'Get started · Cloudflare Workers',
    })
    expect(webTarget).toEqual({
      rawUrl: 'https://docs.cloudflare.com/workers/get-started',
      finalUrl: 'https://docs.cloudflare.com',
      title: 'Get started · Cloudflare Workers',
      displayHost: 'docs.cloudflare.com',
    })

    const linkTarget = resolveContextSaveTarget('webpage', {
      linkUrl: 'https://github.com/liandu2024/AnGe-Panel/releases',
      pageUrl: 'https://news.ycombinator.com',
      selectionText: 'AnGe-Panel Releases',
    })
    expect(linkTarget).toEqual({
      rawUrl: 'https://github.com/liandu2024/AnGe-Panel/releases',
      finalUrl: 'https://github.com/liandu2024/AnGe-Panel/releases',
      title: 'AnGe-Panel Releases',
      displayHost: 'github.com',
    })

    expect(resolveContextSaveTarget('website', { pageUrl: 'chrome://extensions' })).toBeNull()
    expect(resolveContextSaveTarget('webpage', { pageUrl: 'about:blank' })).toBeNull()
  })
})
