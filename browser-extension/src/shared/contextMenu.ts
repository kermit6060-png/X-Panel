import type {
  GroupType,
  PanelGroup,
  PanelGroupWithItems,
  PanelItem,
  ResolvedLang,
} from './types'
import { translate } from './i18n'
import {
  extractItemDomainKey,
  extractTitlePrefix,
  formatUrlToRoot,
  isSupportedPageUrl,
  normalizeNavigationUrl,
  normalizeUrlForExactMatch,
} from './url'

export const CTX_ROOT_ID = 'ange-panel-ctx-root'
export const CTX_WEBSITE_ID = 'ange-panel-ctx-website'
export const CTX_WEBPAGE_ID = 'ange-panel-ctx-webpage'
export const CTX_NOT_CONNECTED_ID = 'ange-panel-ctx-not-connected'
export const CTX_EMPTY_WEBSITE_ID = 'ange-panel-ctx-empty-website'
export const CTX_EMPTY_WEBPAGE_ID = 'ange-panel-ctx-empty-webpage'
export const CTX_GROUP_ID_PREFIX = 'ange-panel-ctx-group:'

export const CTX_MENU_CONTEXTS: ['page', 'link'] = ['page', 'link']

export interface ContextMenuEntry {
  id: string
  parentId?: string
  title: string
  enabled?: boolean
  contexts: ['page', 'link']
}

export interface ContextMenuPlan {
  entries: ContextMenuEntry[]
  signature: string
}

/**
 * 清理并转义 Chrome 右键菜单标题：
 * - 去除控制字符并限制合理长度
 * - 将 `&` 转义为 `&&`，避免 Chromium 将其解析为快捷键下划线助记符
 */
export function escapeContextMenuTitle(raw: string): string {
  const cleaned = (raw || '')
    .replace(/[\r\n\t]+/g, ' ')
    .replace(/[\u0000-\u001F\u007F]+/g, '')
    .trim()
  if (!cleaned)
    return ''
  const chars = Array.from(cleaned)
  const truncated = chars.length > 48 ? `${chars.slice(0, 47).join('').trim()}…` : cleaned
  return truncated.replace(/&/g, '&&')
}

export function buildGroupMenuItemId(groupType: GroupType, groupId: number): string {
  return `${CTX_GROUP_ID_PREFIX}${groupType}:${groupId}`
}

export function parseGroupMenuItemId(
  menuItemId: string | number,
): { groupType: GroupType; groupId: number } | null {
  if (typeof menuItemId !== 'string' || !menuItemId.startsWith(CTX_GROUP_ID_PREFIX))
    return null
  const rest = menuItemId.slice(CTX_GROUP_ID_PREFIX.length)
  const sepIdx = rest.indexOf(':')
  if (sepIdx <= 0)
    return null
  const rawType = rest.slice(0, sepIdx)
  const rawId = rest.slice(sepIdx + 1)
  if (rawType !== 'website' && rawType !== 'webpage')
    return null
  if (!/^\d+$/.test(rawId))
    return null
  const groupId = Number(rawId)
  if (!Number.isSafeInteger(groupId) || groupId <= 0)
    return null
  return { groupType: rawType, groupId }
}

function appendLeafGroupEntries(
  entries: ContextMenuEntry[],
  groupType: GroupType,
  parentId: string,
  emptyId: string,
  groups: ReadonlyArray<Pick<PanelGroup, 'id' | 'title'>>,
  lang: ResolvedLang,
): void {
  const seen = new Set<number>()
  let added = 0
  for (const g of groups) {
    if (typeof g.id !== 'number' || !Number.isSafeInteger(g.id) || g.id <= 0 || seen.has(g.id))
      continue
    seen.add(g.id)
    const title = escapeContextMenuTitle(g.title) || `#${g.id}`
    entries.push({
      id: buildGroupMenuItemId(groupType, g.id),
      parentId,
      title,
      enabled: true,
      contexts: CTX_MENU_CONTEXTS,
    })
    added += 1
  }

  if (added === 0) {
    entries.push({
      id: emptyId,
      parentId,
      title: translate(lang, 'ctxNoGroups'),
      enabled: false,
      contexts: CTX_MENU_CONTEXTS,
    })
  }
}

/**
 * 构建右键三级菜单结构：
 * - 已连接：添加到 AnGe-Panel -> 网站导航 / 网页收藏 -> 末级分组列表
 * - 未连接：添加到 AnGe-Panel -> 尚未连接面板，点击打开 AnGe-Panel
 */
export function buildContextMenuPlan(input: {
  connected: boolean
  lang: ResolvedLang
  websiteGroups: ReadonlyArray<Pick<PanelGroup, 'id' | 'title'>>
  webpageGroups: ReadonlyArray<Pick<PanelGroup, 'id' | 'title'>>
}): ContextMenuPlan {
  const entries: ContextMenuEntry[] = [
    {
      id: CTX_ROOT_ID,
      title: translate(input.lang, 'ctxRoot'),
      enabled: true,
      contexts: CTX_MENU_CONTEXTS,
    },
  ]

  if (!input.connected) {
    entries.push({
      id: CTX_NOT_CONNECTED_ID,
      parentId: CTX_ROOT_ID,
      title: translate(input.lang, 'ctxNotConnected'),
      enabled: true,
      contexts: CTX_MENU_CONTEXTS,
    })
  }
  else {
    entries.push({
      id: CTX_WEBSITE_ID,
      parentId: CTX_ROOT_ID,
      title: translate(input.lang, 'ctxWebsite'),
      enabled: true,
      contexts: CTX_MENU_CONTEXTS,
    })
    appendLeafGroupEntries(
      entries,
      'website',
      CTX_WEBSITE_ID,
      CTX_EMPTY_WEBSITE_ID,
      input.websiteGroups,
      input.lang,
    )

    entries.push({
      id: CTX_WEBPAGE_ID,
      parentId: CTX_ROOT_ID,
      title: translate(input.lang, 'ctxWebpage'),
      enabled: true,
      contexts: CTX_MENU_CONTEXTS,
    })
    appendLeafGroupEntries(
      entries,
      'webpage',
      CTX_WEBPAGE_ID,
      CTX_EMPTY_WEBPAGE_ID,
      input.webpageGroups,
      input.lang,
    )
  }

  const signature = JSON.stringify(
    entries.map(e => [e.id, e.parentId || '', e.title, e.enabled !== false]),
  )
  return { entries, signature }
}

/**
 * 与 QuickAddView.vue 与后端完全一致的同分类重复检测：
 * - 网站导航：按完整域名或精确 URL 匹配
 * - 网页收藏：按规范化完整 URL 精确匹配
 */
export function findDuplicateItemInTypeGroups(
  targetType: GroupType,
  effectiveUrl: string,
  groups: ReadonlyArray<PanelGroupWithItems>,
): { item: PanelItem; group: PanelGroupWithItems } | null {
  if (!effectiveUrl)
    return null
  const targetNorm = normalizeUrlForExactMatch(effectiveUrl)
  const targetDomain = extractItemDomainKey(effectiveUrl)

  for (const g of groups) {
    for (const item of g.items) {
      const exactSame = Boolean(targetNorm) && normalizeUrlForExactMatch(item.url) === targetNorm
      const domainSame = targetType === 'website'
        && Boolean(targetDomain)
        && extractItemDomainKey(item.url) === targetDomain
      if (exactSame || domainSame) {
        return { item, group: g }
      }
    }
  }
  return null
}

export function extractToastDisplayHost(rawUrl?: string): string {
  const normalized = normalizeNavigationUrl(rawUrl)
  if (!normalized)
    return ''
  try {
    const parsed = new URL(normalized)
    return parsed.host || ''
  }
  catch {
    return ''
  }
}

export interface ResolvedContextSaveTarget {
  rawUrl: string
  finalUrl: string
  title: string
  displayHost: string
}

export function resolveContextSaveTarget(
  targetType: GroupType,
  input: {
    linkUrl?: string
    pageUrl?: string
    tabUrl?: string
    selectionText?: string
    tabTitle?: string
  },
): ResolvedContextSaveTarget | null {
  const rawUrl = (input.linkUrl || input.pageUrl || input.tabUrl || '').trim()
  if (!isSupportedPageUrl(rawUrl))
    return null

  const finalUrl = targetType === 'website'
    ? formatUrlToRoot(rawUrl)
    : normalizeNavigationUrl(rawUrl)
  if (!finalUrl)
    return null

  const title = input.linkUrl
    ? (input.selectionText?.trim() || extractTitlePrefix(finalUrl) || finalUrl)
    : (input.tabTitle?.trim() || extractTitlePrefix(finalUrl) || finalUrl)

  return {
    rawUrl,
    finalUrl,
    title,
    displayHost: extractToastDisplayHost(finalUrl),
  }
}
