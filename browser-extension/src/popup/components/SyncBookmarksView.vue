<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type {
  BookmarkSourceKey,
  BookmarkSourceSnapshot,
  GroupType,
  MergedBookmarkFolder,
  PanelGroupWithItems,
  ResolvedLang,
  SyncDedupMode,
  SyncImportResult,
} from '@/shared/types'
import { flattenSourceBookmarks, resolveBookmarkRoots } from '@/shared/bookmarks'
import { detectBrowserProfile } from '@/shared/browserInfo'
import { translate } from '@/shared/i18n'
import { buildTextIconInfo } from '@/shared/textIcon'
import {
  extractSyncDedupKey,
  formatCompactUrlDisplay,
} from '@/shared/url'
import PendingReloadBanner from './PendingReloadBanner.vue'

const props = defineProps<{
  lang: ResolvedLang
  pendingReloadVersion?: string
  initialSource: BookmarkSourceKey
  websiteGroups: PanelGroupWithItems[]
  webpageGroups: PanelGroupWithItems[]
  syncing: boolean
  syncResult: SyncImportResult | null
  syncError: string
}>()

const emit = defineEmits<{
  (e: 'back'): void
  (e: 'open-panel'): void
  (e: 'change-source', source: BookmarkSourceKey): void
  (e: 'reload-extension'): void
  (e: 'execute-sync', payload: {
    targetType: GroupType
    dedupMode: SyncDedupMode
    sourceKey: BookmarkSourceKey
    folders: Array<{ title: string; items: Array<{ title: string; url: string }> }>
  }): void
}>()

const t = (key: Parameters<typeof translate>[1], params?: Record<string, string | number>) =>
  translate(props.lang, key, params)

const browserProfile = detectBrowserProfile()
const activeTarget = ref<GroupType>('website')
const dedupMode = ref<SyncDedupMode>('domain')
const dedupDropdownOpen = ref(false)
const dedupDropdownRef = ref<HTMLElement | null>(null)

const activeSource = ref<BookmarkSourceKey>(props.initialSource)
const scanning = ref(false)
const rawBookmarkRoots = ref<ReturnType<typeof resolveBookmarkRoots> | null>(null)
const snapshots = ref<Record<BookmarkSourceKey, BookmarkSourceSnapshot | null>>({
  'bookmarks-bar': null,
  'other': null,
  'mobile': null,
})
/** 按单条记录粒度管理勾选态（仅非重复项可进入该集合） */
const selectedItemIds = ref<Set<string>>(new Set())
const expandedFolderIds = ref<Set<string>>(new Set())
const failedIconIds = ref<Set<string>>(new Set())

const bookmarkSourceLabel = computed(() => {
  if (browserProfile.id === 'generic')
    return t('selectBookmarkGroupGeneric')
  return t('selectBookmarkGroupNamed', { browser: browserProfile.names[props.lang] })
})

const dedupOptions = computed<Array<{ value: SyncDedupMode; label: string }>>(() => [
  { value: 'url', label: t('dedupByUrl') },
  { value: 'domain', label: t('dedupByDomain') },
])

const activeDedupLabel = computed(() =>
  dedupMode.value === 'url' ? t('dedupByUrl') : t('dedupByDomain'),
)

function getBookmarkFaviconUrl(pageUrl: string): string {
  try {
    if (typeof chrome === 'undefined' || !chrome.runtime?.getURL)
      return ''
    const u = new URL(chrome.runtime.getURL('/_favicon/'))
    u.searchParams.set('pageUrl', pageUrl)
    u.searchParams.set('size', '32')
    return u.toString()
  }
  catch {
    return ''
  }
}

function markIconFailed(id: string) {
  if (failedIconIds.value.has(id))
    return
  const next = new Set(failedIconIds.value)
  next.add(id)
  failedIconIds.value = next
}

function getFallbackGlyph(title: string, url: string) {
  return buildTextIconInfo(title, url)
}

function getRecordAddressLabel(item: { url: string; domainKey: string }): string {
  if (dedupMode.value === 'url')
    return formatCompactUrlDisplay(item.url) || item.url
  return item.domainKey || item.url
}

/** 仅比对当前目标分类（网站导航与网页收藏严格分开） */
const existingDedupSet = computed(() => {
  const set = new Set<string>()
  const groups = activeTarget.value === 'webpage' ? props.webpageGroups : props.websiteGroups
  for (const g of groups) {
    for (const it of g.items) {
      const key = extractSyncDedupKey(it.url, dedupMode.value)
      if (key)
        set.add(key)
    }
  }
  return set
})

const currentFolders = computed(() => snapshots.value[activeSource.value]?.folders || [])

const displayFolders = computed(() => {
  const rootLoose: MergedBookmarkFolder[] = []
  const subfolders: MergedBookmarkFolder[] = []
  for (const f of currentFolders.value) {
    if (f.isRootLoose)
      rootLoose.push(f)
    else
      subfolders.push(f)
  }
  return [...rootLoose, ...subfolders]
})

const subfolderList = computed(() => currentFolders.value.filter(f => !f.isRootLoose))
const hasSubfolders = computed(() => subfolderList.value.length > 0)
const allSubfoldersExpanded = computed(() =>
  hasSubfolders.value && subfolderList.value.every(f => expandedFolderIds.value.has(f.id)),
)

const allSelectableIds = computed(() => {
  const ids: string[] = []
  for (const f of currentFolders.value) {
    for (const it of f.items) {
      if (!it.isDuplicate)
        ids.push(it.id)
    }
  }
  return ids
})

const totalDuplicateCount = computed(() =>
  currentFolders.value.reduce((sum, f) => sum + f.duplicateCount, 0),
)

const selectedItemCount = computed(() => {
  let count = 0
  for (const id of allSelectableIds.value) {
    if (selectedItemIds.value.has(id))
      count++
  }
  return count
})

const selectedFolderPayload = computed(() => {
  const out: Array<{ title: string; items: Array<{ title: string; url: string }> }> = []
  for (const f of currentFolders.value) {
    const picked = f.items
      .filter(it => !it.isDuplicate && selectedItemIds.value.has(it.id))
      .map(it => ({ title: it.title, url: it.url }))
    if (picked.length > 0) {
      out.push({ title: f.title, items: picked })
    }
  }
  return out
})

const syncPrimaryBtnLabel = computed(() =>
  activeTarget.value === 'webpage'
    ? t('syncBtnWebpage')
    : t('syncBtnWebsite'),
)

function folderSelectableItems(folder: MergedBookmarkFolder) {
  return folder.items.filter(it => !it.isDuplicate)
}

function folderCheckState(folder: MergedBookmarkFolder): 'disabled' | 'none' | 'partial' | 'all' {
  const selectable = folderSelectableItems(folder)
  if (selectable.length === 0)
    return 'disabled'
  let picked = 0
  for (const it of selectable) {
    if (selectedItemIds.value.has(it.id))
      picked++
  }
  if (picked === 0)
    return 'none'
  if (picked === selectable.length)
    return 'all'
  return 'partial'
}

function folderSelectedCount(folder: MergedBookmarkFolder): number {
  let count = 0
  for (const it of folder.items) {
    if (!it.isDuplicate && selectedItemIds.value.has(it.id))
      count++
  }
  return count
}

function rootLooseTitle(key: BookmarkSourceKey): string {
  if (key === 'other')
    return t('rootLooseOther')
  if (key === 'mobile')
    return t('rootLooseMobile')
  return t('rootLooseBookmarksBar')
}

function selectAllDefaultForCurrentSource(preserveExpanded = false) {
  // 默认全选当前来源全部非重复记录；子目录默认不展开，仅在切换目标/去重方式时保留用户已展开项
  selectedItemIds.value = new Set(allSelectableIds.value)
  if (preserveExpanded && expandedFolderIds.value.size > 0) {
    const validIds = new Set(subfolderList.value.map(f => f.id))
    const kept = new Set<string>()
    for (const id of expandedFolderIds.value) {
      if (validIds.has(id))
        kept.add(id)
    }
    expandedFolderIds.value = kept
    return
  }
  expandedFolderIds.value = new Set()
}

function rebuildSnapshots(preserveExpanded = false) {
  const roots = rawBookmarkRoots.value
  if (!roots)
    return
  const keys: BookmarkSourceKey[] = ['bookmarks-bar', 'other', 'mobile']
  const nextSnapshots: Record<BookmarkSourceKey, BookmarkSourceSnapshot | null> = {
    'bookmarks-bar': null,
    'other': null,
    'mobile': null,
  }
  for (const k of keys) {
    nextSnapshots[k] = flattenSourceBookmarks(
      k,
      roots[k],
      existingDedupSet.value,
      rootLooseTitle(k),
      dedupMode.value,
    )
  }
  snapshots.value = nextSnapshots
  selectAllDefaultForCurrentSource(preserveExpanded)
}

async function scanBrowserBookmarks() {
  scanning.value = true
  try {
    const tree = await chrome.bookmarks.getTree()
    rawBookmarkRoots.value = resolveBookmarkRoots(tree)
    rebuildSnapshots(false)
  }
  finally {
    scanning.value = false
  }
}

function switchTarget(target: GroupType) {
  dedupDropdownOpen.value = false
  if (activeTarget.value === target)
    return
  activeTarget.value = target
  // 网站导航默认按域名去重，网页收藏默认按链接去重
  dedupMode.value = target === 'webpage' ? 'url' : 'domain'
  rebuildSnapshots(true)
}

function selectDedupMode(mode: SyncDedupMode) {
  dedupDropdownOpen.value = false
  if (dedupMode.value === mode)
    return
  dedupMode.value = mode
  rebuildSnapshots(true)
}

function switchSource(source: BookmarkSourceKey) {
  dedupDropdownOpen.value = false
  if (activeSource.value === source)
    return
  activeSource.value = source
  emit('change-source', source)
  selectAllDefaultForCurrentSource(false)
}

function handleSelectAll() {
  selectedItemIds.value = new Set(allSelectableIds.value)
}

function handleInvertSelection() {
  const next = new Set<string>()
  for (const id of allSelectableIds.value) {
    if (!selectedItemIds.value.has(id))
      next.add(id)
  }
  selectedItemIds.value = next
}

function handleClearSelection() {
  selectedItemIds.value = new Set()
}

function toggleFolder(folder: MergedBookmarkFolder) {
  const state = folderCheckState(folder)
  if (state === 'disabled')
    return
  const next = new Set(selectedItemIds.value)
  const selectable = folderSelectableItems(folder)
  if (state === 'all') {
    for (const it of selectable)
      next.delete(it.id)
  }
  else {
    for (const it of selectable)
      next.add(it.id)
  }
  selectedItemIds.value = next
}

function toggleSingleItem(id: string, isDuplicate: boolean) {
  if (isDuplicate)
    return
  const next = new Set(selectedItemIds.value)
  if (next.has(id))
    next.delete(id)
  else
    next.add(id)
  selectedItemIds.value = next
}

function toggleExpand(folderId: string) {
  const next = new Set(expandedFolderIds.value)
  if (next.has(folderId))
    next.delete(folderId)
  else
    next.add(folderId)
  expandedFolderIds.value = next
}

function toggleAllSubfolders() {
  if (!hasSubfolders.value)
    return
  if (allSubfoldersExpanded.value) {
    expandedFolderIds.value = new Set()
    return
  }
  expandedFolderIds.value = new Set(subfolderList.value.map(f => f.id))
}

function handleStartSync() {
  if (props.syncing || selectedFolderPayload.value.length === 0)
    return
  dedupDropdownOpen.value = false
  emit('execute-sync', {
    targetType: activeTarget.value,
    dedupMode: dedupMode.value,
    sourceKey: activeSource.value,
    folders: selectedFolderPayload.value,
  })
}

function handleClickOutside(e: MouseEvent) {
  if (!dedupDropdownOpen.value)
    return
  if (dedupDropdownRef.value && !dedupDropdownRef.value.contains(e.target as Node)) {
    dedupDropdownOpen.value = false
  }
}

function handleKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape' && dedupDropdownOpen.value)
    dedupDropdownOpen.value = false
}

watch(
  () => [props.lang, props.websiteGroups, props.webpageGroups] as const,
  () => {
    if (rawBookmarkRoots.value)
      rebuildSnapshots(true)
    else
      void scanBrowserBookmarks()
  },
)

onMounted(() => {
  document.addEventListener('mousedown', handleClickOutside)
  document.addEventListener('keydown', handleKeydown)
  void scanBrowserBookmarks()
})

onBeforeUnmount(() => {
  document.removeEventListener('mousedown', handleClickOutside)
  document.removeEventListener('keydown', handleKeydown)
})
</script>

<template>
  <div class="sync-view">
    <!-- 顶部子页面栏（内边距与按钮风格复用主站弹窗头） -->
    <header class="sub-header">
      <div class="sub-header-left">
        <button type="button" class="ghost-icon-btn" :aria-label="t('backToQuickAdd')" @click="emit('back')">
          <svg class="icon-svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
            <polyline points="15 18 9 12 15 6" />
          </svg>
        </button>
        <h1 class="sub-title">{{ t('syncTitle') }}</h1>
      </div>

      <button
        type="button"
        class="ghost-icon-btn"
        :title="t('refreshBookmarks')"
        :aria-label="t('refreshBookmarks')"
        :disabled="scanning || syncing"
        @click="scanBrowserBookmarks"
      >
        <svg class="icon-svg" :class="{ spinning: scanning }" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
          <polyline points="23 4 23 10 17 10" />
          <path d="M20.49 15a9 9 0 1 1-2.12-9.36L23 10" />
        </svg>
      </button>
    </header>

    <PendingReloadBanner
      :lang="lang"
      :version-label="pendingReloadVersion || ''"
      @reload="emit('reload-extension')"
    />

    <!-- 同步完成结果态 -->
    <section v-if="syncResult" class="result-pane">
      <div class="result-icon-ring">
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.1" stroke-linecap="round" stroke-linejoin="round">
          <polyline points="20 6 9 17 4 12" />
        </svg>
      </div>
      <h2 class="result-title">{{ t('syncDoneTitle') }}</h2>
      <p class="result-desc">
        {{ t('syncDoneDetail', { items: syncResult.items, groups: syncResult.groups, skipped: syncResult.skippedItems }) }}
      </p>
      <div class="result-actions">
        <button type="button" class="btn-primary" @click="emit('open-panel')">
          {{ t('openPanel') }}
        </button>
        <button type="button" class="btn-secondary" @click="emit('back')">
          {{ t('backToQuickAdd') }}
        </button>
      </div>
    </section>

    <template v-else>
      <!-- 书签组切换 + 全选/反选/取消 -->
      <section class="sync-controls">
        <!-- 选择 Chrome（或 Edge）书签组 -->
        <div class="control-group">
          <div class="control-label">{{ bookmarkSourceLabel }}</div>
          <div class="segmented-track cols-3 source-segmented" role="tablist">
            <button
              v-for="tab in ([
                { key: 'bookmarks-bar', label: t('sourceBookmarksBar') },
                { key: 'other', label: t('sourceOther') },
                { key: 'mobile', label: t('sourceMobile') },
              ] as const)"
              :key="tab.key"
              type="button"
              role="tab"
              class="segmented-btn"
              :class="{ active: activeSource === tab.key }"
              :aria-selected="activeSource === tab.key"
              :disabled="syncing"
              @click="switchSource(tab.key)"
            >
              {{ tab.label }}
            </button>
          </div>
        </div>

        <div class="bulk-action-row">
          <div class="bulk-btns">
            <button
              type="button"
              class="bulk-text-btn"
              :disabled="allSelectableIds.length === 0 || selectedItemCount === allSelectableIds.length"
              @click="handleSelectAll"
            >
              {{ t('selectAllShort') }}
            </button>
            <span class="bulk-sep" aria-hidden="true">|</span>
            <button
              type="button"
              class="bulk-text-btn"
              :disabled="allSelectableIds.length === 0"
              @click="handleInvertSelection"
            >
              {{ t('invertSelectShort') }}
            </button>
            <span class="bulk-sep" aria-hidden="true">|</span>
            <button
              type="button"
              class="bulk-text-btn"
              :disabled="selectedItemCount === 0"
              @click="handleClearSelection"
            >
              {{ t('clearSelectShort') }}
            </button>
          </div>
          <div class="bulk-right">
            <span class="selected-counter tabular">
              <template v-if="totalDuplicateCount > 0">
                {{ t('selectedWithDup', { count: selectedItemCount, dup: totalDuplicateCount }) }}
              </template>
              <template v-else>
                {{ t('selectedCount', { count: selectedItemCount }) }}
              </template>
            </span>
            <button
              type="button"
              class="subfolders-toggle-btn"
              :disabled="!hasSubfolders"
              :aria-expanded="hasSubfolders ? allSubfoldersExpanded : false"
              :aria-label="hasSubfolders ? (allSubfoldersExpanded ? t('collapseSubfolders') : t('expandSubfolders')) : t('noSubfolders')"
              :title="hasSubfolders ? (allSubfoldersExpanded ? t('collapseSubfolders') : t('expandSubfolders')) : t('noSubfolders')"
              @click="toggleAllSubfolders"
            >
              <svg
                class="expand-chevron"
                :class="{ rotated: allSubfoldersExpanded }"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="1.9"
                stroke-linecap="round"
                stroke-linejoin="round"
                aria-hidden="true"
              >
                <polyline points="6 9 12 15 18 9" />
              </svg>
            </button>
          </div>
        </div>
      </section>

      <!-- 根目录书签直接展示；子目录显示为折叠标题行（默认收起） -->
      <section class="folder-list">
        <div v-if="scanning" class="list-skeleton">
          <div class="skeleton-line" />
          <div class="skeleton-line" />
          <div class="skeleton-line" />
        </div>

        <div v-else-if="displayFolders.length === 0" class="empty-source">
          {{ t('emptySource') }}
        </div>

        <div
          v-for="folder in displayFolders"
          v-else
          :key="folder.id"
          class="folder-item"
          :class="{
            'is-folder-disabled': folderCheckState(folder) === 'disabled',
            'is-root-loose': folder.isRootLoose,
          }"
        >
          <div v-if="!folder.isRootLoose" class="folder-main-row">
            <button
              type="button"
              class="folder-check-btn"
              :disabled="folderCheckState(folder) === 'disabled'"
              :aria-label="folder.title"
              @click="toggleFolder(folder)"
            >
              <span class="checkbox-box" :class="folderCheckState(folder)">
                <svg v-if="folderCheckState(folder) === 'all'" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.6" stroke-linecap="round" stroke-linejoin="round">
                  <polyline points="20 6 9 17 4 12" />
                </svg>
                <svg v-else-if="folderCheckState(folder) === 'partial'" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.6" stroke-linecap="round">
                  <line x1="6" y1="12" x2="18" y2="12" />
                </svg>
              </span>
            </button>

            <button type="button" class="folder-summary-btn" @click="toggleExpand(folder.id)">
              <span class="folder-info">
                <span class="folder-name-row">
                  <span class="folder-name">{{ folder.title }}</span>
                  <span v-if="folderCheckState(folder) === 'disabled'" class="dup-pill">{{ t('folderAllDuplicate') }}</span>
                  <span v-else class="folder-ratio tabular">
                    {{ folderSelectedCount(folder) }}/{{ folderSelectableItems(folder).length }}
                  </span>
                </span>
                <span class="folder-sub">
                  <template v-if="folder.mergedSubfolders.length > 0">
                    {{ t('folderCountMerged', { count: folder.items.length, sub: folder.mergedSubfolders.length }) }}
                  </template>
                  <template v-else>
                    {{ t('folderCountOnly', { count: folder.items.length }) }}
                  </template>
                </span>
              </span>

              <svg
                class="expand-chevron"
                :class="{ rotated: expandedFolderIds.has(folder.id) }"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="1.9"
                stroke-linecap="round"
                stroke-linejoin="round"
              >
                <polyline points="6 9 12 15 18 9" />
              </svg>
            </button>
          </div>

          <!-- 根目录散落书签直接展示；子目录点击后展开逐条记录列表 -->
          <div
            v-if="folder.isRootLoose || expandedFolderIds.has(folder.id)"
            class="records-card"
            :class="{ 'is-flat': folder.isRootLoose }"
          >
            <button
              v-for="item in folder.items"
              :key="item.id"
              type="button"
              class="record-row"
              :class="{ 'is-dup': item.isDuplicate }"
              :disabled="item.isDuplicate"
              :title="`${item.title}\n${item.url}`"
              @click="toggleSingleItem(item.id, item.isDuplicate)"
            >
              <span
                class="checkbox-box sm"
                :class="item.isDuplicate ? 'disabled' : (selectedItemIds.has(item.id) ? 'all' : 'none')"
              >
                <svg v-if="!item.isDuplicate && selectedItemIds.has(item.id)" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.8" stroke-linecap="round" stroke-linejoin="round">
                  <polyline points="20 6 9 17 4 12" />
                </svg>
              </span>

              <span class="record-icon-box" aria-hidden="true">
                <img
                  v-if="getBookmarkFaviconUrl(item.url) && !failedIconIds.has(item.id)"
                  :src="getBookmarkFaviconUrl(item.url)"
                  alt=""
                  class="record-favicon"
                  loading="lazy"
                  @error="markIconFailed(item.id)"
                />
                <span
                  v-else
                  class="record-text-glyph"
                  :style="{ backgroundColor: getFallbackGlyph(item.title, item.url).backgroundColor }"
                >
                  {{ getFallbackGlyph(item.title, item.url).text }}
                </span>
              </span>

              <span class="record-inline">
                <span class="record-title">{{ item.title }}</span>
                <span class="record-domain tabular">{{ getRecordAddressLabel(item) }}</span>
              </span>

              <span v-if="item.isDuplicate" class="dup-pill">{{ t('itemDuplicateBadge') }}</span>
            </button>
          </div>
        </div>
      </section>

      <div class="sync-inset-divider" aria-hidden="true" />

      <!-- 同步到：网站导航/网页收藏 + 去重方式下拉框（置底紧邻操作按钮，与快捷添加一致） -->
      <section class="sync-target-controls">
        <div class="control-group">
          <div class="control-label">{{ t('syncTargetLabel') }}</div>
          <div class="target-dedup-row">
            <div class="segmented-track cols-2 target-segmented" role="tablist">
              <button
                type="button"
                role="tab"
                class="segmented-btn"
                :class="{ active: activeTarget === 'website' }"
                :aria-selected="activeTarget === 'website'"
                :disabled="syncing"
                @click="switchTarget('website')"
              >
                {{ t('websiteNav') }}
              </button>
              <button
                type="button"
                role="tab"
                class="segmented-btn"
                :class="{ active: activeTarget === 'webpage' }"
                :aria-selected="activeTarget === 'webpage'"
                :disabled="syncing"
                @click="switchTarget('webpage')"
              >
                {{ t('webpageFav') }}
              </button>
            </div>

            <div ref="dedupDropdownRef" class="dedup-select-wrap">
              <button
                type="button"
                class="dedup-trigger"
                :class="{ 'is-open': dedupDropdownOpen }"
                :disabled="syncing"
                aria-haspopup="listbox"
                :aria-expanded="dedupDropdownOpen"
                @click="dedupDropdownOpen = !dedupDropdownOpen"
              >
                <span class="dedup-trigger-text">{{ activeDedupLabel }}</span>
                <svg
                  class="dedup-chevron"
                  :class="{ rotated: dedupDropdownOpen }"
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  stroke-width="1.9"
                  stroke-linecap="round"
                  stroke-linejoin="round"
                >
                  <polyline points="6 9 12 15 18 9" />
                </svg>
              </button>

              <div v-if="dedupDropdownOpen" class="dedup-dropdown" role="listbox">
                <button
                  v-for="opt in dedupOptions"
                  :key="opt.value"
                  type="button"
                  role="option"
                  class="dedup-option"
                  :class="{ active: dedupMode === opt.value }"
                  :aria-selected="dedupMode === opt.value"
                  @click="selectDedupMode(opt.value)"
                >
                  <span>{{ opt.label }}</span>
                  <svg
                    v-if="dedupMode === opt.value"
                    class="dedup-check-icon"
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    stroke-width="2.4"
                    stroke-linecap="round"
                    stroke-linejoin="round"
                  >
                    <polyline points="20 6 9 17 4 12" />
                  </svg>
                </button>
              </div>
            </div>
          </div>
        </div>
      </section>

      <!-- 底部吸底主按钮 -->
      <footer class="sync-footer">
        <p v-if="syncError" class="sync-error">{{ syncError }}</p>
        <button
          type="button"
          class="btn-primary"
          :disabled="syncing || selectedFolderPayload.length === 0"
          @click="handleStartSync"
        >
          <span v-if="syncing">{{ t('syncingIcons') }}</span>
          <span v-else-if="selectedFolderPayload.length === 0">{{ t('syncBtnEmpty') }}</span>
          <span v-else>{{ syncPrimaryBtnLabel }}</span>
        </button>
      </footer>
    </template>
  </div>
</template>

<style scoped>
.sync-view {
  display: flex;
  flex-direction: column;
  max-height: 580px;
}

.sub-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 16px 16px 14px;
  border-bottom: 1px solid var(--sp-border);
  background-color: var(--sp-surface);
}

.sub-header-left {
  display: flex;
  align-items: center;
  gap: 8px;
}

.sub-title {
  margin: 0;
  font-size: 16px;
  font-weight: 600;
  line-height: 1.4;
  letter-spacing: -0.015em;
  color: var(--sp-ink);
}

@keyframes spin-slow {
  to { transform: rotate(360deg); }
}

.spinning {
  animation: spin-slow 0.8s linear infinite;
}

.sync-controls {
  padding: 12px 16px 10px;
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.sync-inset-divider {
  height: 1px;
  margin: 0 16px;
  background-color: var(--sp-border);
  flex-shrink: 0;
}

.sync-target-controls {
  padding: 12px 16px;
  background-color: var(--sp-surface);
}

.control-group {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.control-label {
  font-size: 12.5px;
  font-weight: 500;
  line-height: 1.4;
  color: var(--sp-ink-secondary);
}

.target-dedup-row {
  display: flex;
  align-items: center;
  gap: 8px;
}

.target-segmented {
  flex: 1;
  min-width: 0;
  height: 36px;
  padding: 3px;
  border-radius: var(--sp-ui-radius-sm);
}

.target-segmented .segmented-btn {
  min-height: 30px;
  padding: 0 10px;
  font-size: 12.5px;
  border-radius: max(0px, calc(var(--sp-ui-radius-sm) - 3px));
}

.source-segmented {
  height: 38px;
  padding: 4px;
  border-radius: var(--sp-ui-radius-sm);
}

.source-segmented .segmented-btn {
  min-height: 30px;
  padding: 0 10px;
  font-size: 12.5px;
  border-radius: max(0px, calc(var(--sp-ui-radius-sm) - 4px));
}

.dedup-select-wrap {
  position: relative;
  flex-shrink: 0;
}

.dedup-trigger {
  height: 36px;
  min-width: 112px;
  padding: 0 10px 0 12px;
  border-radius: var(--sp-ui-radius-sm);
  border: 1px solid var(--sp-border);
  background-color: var(--sp-surface);
  color: var(--sp-ink);
  display: inline-flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  font-size: 12.5px;
  font-weight: 500;
  white-space: nowrap;
  transition:
    border-color var(--sp-dur-fast) var(--sp-ease),
    box-shadow var(--sp-dur-fast) var(--sp-ease),
    background-color var(--sp-dur-fast) var(--sp-ease);
}

.dedup-trigger:hover:not(:disabled) {
  border-color: var(--sp-hover-border);
  box-shadow: 0 0 8px var(--sp-hover-ring);
}

.dedup-trigger.is-open,
.dedup-trigger:focus-visible:not(:disabled) {
  outline: none;
  border-color: var(--sp-accent);
  box-shadow: 0 0 0 2px var(--sp-focus-ring);
}

.dedup-trigger:disabled {
  background-color: var(--sp-subtle);
  color: var(--sp-ink-muted);
  opacity: 0.72;
}

.dedup-trigger-text {
  line-height: 1.3;
}

.dedup-chevron {
  width: 14px;
  height: 14px;
  color: var(--sp-ink-muted);
  flex-shrink: 0;
  transition: transform var(--sp-dur-fast) var(--sp-ease);
}

.dedup-chevron.rotated {
  transform: rotate(180deg);
}

.dedup-dropdown {
  position: absolute;
  bottom: calc(100% + 5px);
  right: 0;
  min-width: 100%;
  z-index: 40;
  padding: 4px;
  border-radius: var(--sp-ui-radius-sm);
  background-color: var(--sp-surface);
  border: 1px solid var(--sp-border);
  box-shadow: var(--sp-shadow-md);
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.dedup-option {
  width: 100%;
  min-height: 32px;
  padding: 5px 10px;
  border-radius: var(--sp-ui-radius-xs);
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  font-size: 12.5px;
  font-weight: 500;
  color: var(--sp-ink);
  white-space: nowrap;
  text-align: left;
  transition:
    background-color var(--sp-dur-fast) var(--sp-ease),
    color var(--sp-dur-fast) var(--sp-ease);
}

.dedup-option:hover {
  background-color: var(--sp-subtle);
}

.dedup-option.active {
  background-color: var(--sp-accent-tint);
  color: var(--sp-accent);
  font-weight: 600;
}

.dedup-check-icon {
  width: 13px;
  height: 13px;
  flex-shrink: 0;
}

.bulk-action-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.bulk-btns {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.bulk-text-btn {
  font-size: 12.5px;
  font-weight: 500;
  color: var(--sp-accent);
  transition: color var(--sp-dur-fast) var(--sp-ease), opacity var(--sp-dur-fast) var(--sp-ease);
}

.bulk-text-btn:hover:not(:disabled) {
  color: var(--sp-accent-hover);
}

.bulk-text-btn:disabled {
  color: var(--sp-ink-muted);
  opacity: 0.52;
}

.bulk-sep {
  font-size: 11px;
  color: var(--sp-border-strong);
}

.bulk-right {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.selected-counter {
  font-size: 12px;
  color: var(--sp-ink-secondary);
  white-space: nowrap;
}

.subfolders-toggle-btn {
  width: 22px;
  height: 22px;
  margin-right: -3px;
  border-radius: var(--sp-ui-radius-xs);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  color: var(--sp-accent);
  transition:
    background-color var(--sp-dur-fast) var(--sp-ease),
    color var(--sp-dur-fast) var(--sp-ease),
    opacity var(--sp-dur-fast) var(--sp-ease);
}

.subfolders-toggle-btn:hover:not(:disabled) {
  color: var(--sp-accent-hover);
  background-color: var(--sp-accent-tint);
}

.subfolders-toggle-btn:disabled {
  color: var(--sp-ink-muted);
  opacity: 0.42;
  cursor: not-allowed;
}

.subfolders-toggle-btn .expand-chevron {
  color: currentColor;
}

.checkbox-box {
  width: 17px;
  height: 17px;
  border-radius: var(--sp-ui-radius-check);
  border: 1.5px solid var(--sp-border-strong);
  background-color: var(--sp-surface);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  color: #FFFFFF;
  transition:
    background-color var(--sp-dur-fast) var(--sp-ease),
    border-color var(--sp-dur-fast) var(--sp-ease);
}

.checkbox-box.sm {
  width: 15px;
  height: 15px;
}

.checkbox-box.all,
.checkbox-box.partial {
  background-color: var(--sp-btn-primary-bg);
  border-color: var(--sp-btn-primary-bg);
}

.checkbox-box.disabled {
  background-color: var(--sp-subtle);
  border-color: var(--sp-border);
  opacity: 0.65;
}

.checkbox-box svg {
  width: 11px;
  height: 11px;
}

.checkbox-box.sm svg {
  width: 10px;
  height: 10px;
}

.folder-list {
  flex: 1;
  min-height: 150px;
  max-height: 274px;
  overflow-y: auto;
}

.list-skeleton {
  padding: 16px;
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.empty-source {
  padding: 40px 16px;
  text-align: center;
  font-size: 13px;
  color: var(--sp-ink-muted);
}

.folder-item {
  border-bottom: 1px solid var(--sp-border);
  margin: 0 16px;
  padding: 12px 0;
}

.folder-item:first-child {
  padding-top: 0;
}

.folder-item:last-child {
  border-bottom: none;
}

.folder-item.is-folder-disabled .folder-name {
  color: var(--sp-ink-muted);
}

.folder-main-row {
  display: flex;
  align-items: center;
  gap: 10px;
}

.folder-check-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
}

.folder-summary-btn {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  text-align: left;
}

.folder-info {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.folder-name-row {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.folder-name {
  font-size: 13.5px;
  font-weight: 500;
  line-height: 1.4;
  color: var(--sp-ink);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.folder-ratio {
  font-size: 11.5px;
  color: var(--sp-ink-muted);
  flex-shrink: 0;
}

.folder-sub {
  font-size: 12px;
  line-height: 1.45;
  color: var(--sp-ink-muted);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.expand-chevron {
  width: 15px;
  height: 15px;
  color: var(--sp-ink-muted);
  flex-shrink: 0;
  transition: transform var(--sp-dur-fast) var(--sp-ease);
}

.expand-chevron.rotated {
  transform: rotate(180deg);
}

/* 展开的逐条记录列表（顶格左右对齐，复用主站表格/列表圆角 --sp-ui-radius-sm） */
.records-card {
  margin: 10px 0 0;
  width: 100%;
  border-radius: var(--sp-ui-radius-sm);
  background-color: var(--sp-subtle);
  border: 1px solid var(--sp-border);
  overflow: hidden;
}

.records-card.is-flat {
  margin-top: 0;
}

.record-row {
  width: 100%;
  height: 36px;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 0 12px;
  text-align: left;
  transition: background-color var(--sp-dur-fast) var(--sp-ease);
}

.record-row + .record-row {
  border-top: 1px solid var(--sp-border);
}

.record-row:hover:not(:disabled) {
  background-color: var(--sp-accent-tint);
}

.record-row.is-dup {
  opacity: 0.56;
  cursor: not-allowed;
}

.record-icon-box {
  width: 16px;
  height: 16px;
  border-radius: var(--sp-ui-radius-check);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  overflow: hidden;
  flex-shrink: 0;
}

.record-favicon {
  width: 16px;
  height: 16px;
  object-fit: contain;
  display: block;
}

.record-text-glyph {
  width: 100%;
  height: 100%;
  display: flex;
  align-items: center;
  justify-content: center;
  color: #FFFFFF;
  font-size: 9.5px;
  font-weight: 600;
  line-height: 1;
}

.record-inline {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: baseline;
  gap: 6px;
  overflow: hidden;
}

.record-title {
  flex: 0 1 auto;
  min-width: 0;
  max-width: 62%;
  font-size: 12.5px;
  font-weight: 500;
  line-height: 1.35;
  color: var(--sp-ink);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.record-row.is-dup .record-title {
  color: var(--sp-ink-secondary);
}

.record-domain {
  flex: 1 1 auto;
  min-width: 0;
  font-size: 10.5px;
  line-height: 1.35;
  color: var(--sp-ink-muted);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* 标签（复用主站 NTag tiny 圆角与边线） */
.dup-pill {
  padding: 1px 8px;
  border-radius: var(--sp-ui-radius-xs);
  background-color: var(--sp-surface);
  border: 1px solid var(--sp-border);
  font-size: 11px;
  line-height: 1.45;
  color: var(--sp-ink-muted);
  white-space: nowrap;
  flex-shrink: 0;
}

.sync-footer {
  padding: 12px 16px 16px;
  border-top: 1px solid var(--sp-border);
  background-color: var(--sp-surface);
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.sync-error {
  margin: 0;
  font-size: 12.5px;
  color: var(--sp-crimson);
}

/* 同步完成态 */
.result-pane {
  padding: 24px 16px 16px;
  display: flex;
  flex-direction: column;
  align-items: center;
  text-align: center;
  gap: 10px;
}

.result-icon-ring {
  width: 44px;
  height: 44px;
  border-radius: var(--sp-ui-radius-pill);
  background-color: var(--sp-emerald-bg);
  color: var(--sp-emerald);
  display: flex;
  align-items: center;
  justify-content: center;
}

.result-icon-ring svg {
  width: 22px;
  height: 22px;
}

.result-title {
  margin: 2px 0 0;
  font-size: 16px;
  font-weight: 600;
  color: var(--sp-ink);
}

.result-desc {
  margin: 0;
  font-size: 13px;
  color: var(--sp-ink-secondary);
  line-height: 1.55;
}

.result-actions {
  margin-top: 8px;
  width: 100%;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
</style>
