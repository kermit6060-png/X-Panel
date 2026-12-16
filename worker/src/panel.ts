import { strFromU8, strToU8, unzipSync, zipSync } from 'fflate'
import { createHash } from 'node:crypto'
import type { AppVariables, Env } from './env'
import { VERSION_NAME } from './env'
import { asNumber, errorByCode, errorCode, errorMsg, errorParam, ok, okList, readJson } from './http'
import { ensureApiKeyTable, generateApiKey, hashApiKey } from './apiKeys'
import { publicMode, requireLogin } from './middleware'

type AppHono = import('hono').Hono<{ Bindings: Env, Variables: AppVariables }>

interface IconInfo {
  itemType?: number
  src?: string
  text?: string
  backgroundColor?: string
  scale?: number
}

interface ExtraLink {
  title?: string
  url?: string
}

export function normalizeUrlForDup(raw: string) {
  return raw.trim().toLowerCase().replace(/^https?:\/\//, '').replace(/^www\./, '').replace(/\/$/, '')
}

function nowIso() {
  return new Date().toISOString()
}

function clip(value: string, max: number) {
  return Array.from(value).slice(0, max).join('')
}

function sanitizeUrl(raw: unknown) {
  const cleaned = String(raw ?? '').replace(/[\u0000-\u0020\u007f]/g, '').trim()
  if (!cleaned)
    return { ok: true as const, url: '' }
  if (cleaned.startsWith('/')) {
    if (cleaned.startsWith('//') || cleaned.startsWith('/\\'))
      return { ok: false as const, url: '' }
    return { ok: true as const, url: clip(cleaned, 1000) }
  }
  try {
    const parsed = new URL(cleaned)
    if ((parsed.protocol === 'http:' || parsed.protocol === 'https:') && parsed.host)
      return { ok: true as const, url: clip(cleaned, 1000) }
  }
  catch {
    return { ok: false as const, url: '' }
  }
  return { ok: false as const, url: '' }
}

function safeIconSrc(src: string) {
  const value = src.trim()
  if (!value)
    return true
  if ([...value].some(ch => ch.charCodeAt(0) <= 0x20 || ch.charCodeAt(0) === 0x7f))
    return false
  const lower = value.toLowerCase()
  if (lower.startsWith('data:image/svg+xml') && (lower.includes('<script') || value.length > 65000))
    return false
  if (lower.startsWith('data:image/') && value.length <= 65000)
    return true
  if (value.length > 2048)
    return false
  return sanitizeUrl(value).ok
}

function normalizeIcon(raw: unknown): IconInfo {
  const icon = (raw && typeof raw === 'object' ? raw : {}) as IconInfo
  const itemType = asNumber(icon.itemType)
  const next: IconInfo = {
    itemType,
    src: String(icon.src ?? '').trim(),
    text: String(icon.text ?? '').trim(),
    backgroundColor: String(icon.backgroundColor ?? '').trim(),
  }
  if (itemType === 1)
    next.src = ''
  if (itemType === 2)
    next.text = ''
  if (icon.scale)
    next.scale = Math.max(-20, Math.min(20, asNumber(icon.scale)))
  return next
}

function mapGroup(row: Record<string, unknown>) {
  return {
    id: asNumber(row.id),
    createTime: String(row.created_at ?? ''),
    updateTime: String(row.updated_at ?? ''),
    icon: String(row.icon ?? ''),
    title: String(row.title ?? ''),
    description: String(row.description ?? ''),
    sort: asNumber(row.sort),
    groupType: String(row.group_type || 'website'),
    isPrivate: asNumber(row.is_private) === 1,
    userId: asNumber(row.user_id),
  }
}

function mapItem(row: Record<string, unknown>) {
  let icon: IconInfo = { itemType: 0, src: '', text: '', backgroundColor: '' }
  if (row.icon_json) {
    try {
      icon = normalizeIcon(JSON.parse(String(row.icon_json)))
    }
    catch {
      icon = { itemType: 0, src: '', text: '', backgroundColor: '' }
    }
  }
  let extraLinks: ExtraLink[] = []
  if (row.extra_links_json) {
    try {
      const parsed = JSON.parse(String(row.extra_links_json))
      if (Array.isArray(parsed))
        extraLinks = parsed
    }
    catch {
      extraLinks = []
    }
  }
  if (extraLinks.length === 0 && String(row.lan_url ?? '').trim())
    extraLinks = [{ title: '内网链接', url: String(row.lan_url) }]
  return {
    id: asNumber(row.id),
    createTime: String(row.created_at ?? ''),
    updateTime: String(row.updated_at ?? ''),
    title: String(row.title ?? ''),
    url: String(row.url ?? ''),
    urlTitle: String(row.url_title ?? ''),
    lanUrl: String(row.lan_url ?? ''),
    extraLinks,
    description: String(row.description ?? ''),
    note: String(row.note ?? ''),
    openMethod: asNumber(row.open_method),
    sort: asNumber(row.sort),
    pinned: asNumber(row.pinned) === 1,
    itemIconGroupId: asNumber(row.item_icon_group_id),
    userId: asNumber(row.user_id),
    icon,
  }
}

async function ownedGroup(env: Env, userId: number, groupId: number) {
  return env.DB.prepare(
    'SELECT id FROM item_icon_group WHERE id = ? AND user_id = ? AND deleted_at IS NULL',
  ).bind(groupId, userId).first<{ id: number }>()
}

async function queryGroups(env: Env, userId: number, groupType: string, onlyPublic: boolean) {
  const params: unknown[] = [userId]
  let sql = 'SELECT * FROM item_icon_group WHERE user_id = ? AND deleted_at IS NULL'
  if (groupType) {
    sql += ' AND group_type = ?'
    params.push(groupType === 'webpage' ? 'webpage' : 'website')
  }
  if (onlyPublic)
    sql += ' AND (is_private = 0 OR is_private IS NULL)'
  sql += ' ORDER BY sort ASC, created_at ASC'
  const rows = await env.DB.prepare(sql).bind(...params).all<Record<string, unknown>>()
  return (rows.results ?? []).map(mapGroup)
}

async function ensureGroups(env: Env, userId: number, rawGroupType: string, readOnly: boolean) {
  await env.DB.prepare(
    `UPDATE item_icon_group SET group_type = 'website' WHERE user_id = ? AND deleted_at IS NULL AND (group_type = '' OR group_type IS NULL)`,
  ).bind(userId).run()
  const existing = await queryGroups(env, userId, rawGroupType, readOnly)
  if (existing.length > 0 || readOnly)
    return existing
  const stamp = nowIso()
  const type = rawGroupType.trim() ? (rawGroupType.trim().toLowerCase() === 'webpage' ? 'webpage' : 'website') : ''
  const insert = async (title: string, icon: string, groupType: string, sort: number) => {
    await env.DB.prepare(
      `INSERT INTO item_icon_group (created_at, updated_at, icon, title, description, sort, group_type, is_private, user_id)
       VALUES (?, ?, ?, ?, '', ?, ?, 0, ?)`,
    ).bind(stamp, stamp, icon, title, sort, groupType, userId).run()
  }
  if (!type) {
    await insert('网站', 'material-symbols:language', 'website', 1)
    await insert('网页', 'material-symbols:web-asset', 'webpage', 1)
  }
  else {
    await insert(type === 'webpage' ? '网页' : '网站', type === 'webpage' ? 'material-symbols:web-asset' : 'material-symbols:language', type, 1)
  }
  return queryGroups(env, userId, rawGroupType, false)
}

function prepareLinks(body: Record<string, unknown>, lanUrl: string) {
  const raw = Array.isArray(body.extraLinks) ? body.extraLinks as ExtraLink[] : []
  const source = raw.length > 0 ? raw : (lanUrl ? [{ title: '内网链接', url: lanUrl }] : [])
  const cleaned: ExtraLink[] = []
  for (const link of source) {
    const url = sanitizeUrl(link?.url)
    if (!String(link?.url ?? '').trim())
      continue
    if (!url.ok)
      return { ok: false as const, message: 'URL scheme must be http or https' }
    if (cleaned.length >= 20)
      return { ok: false as const, message: 'Too many extra links (max 20)' }
    cleaned.push({ title: clip(String(link?.title ?? '').trim(), 30), url: url.url })
  }
  return { ok: true as const, links: cleaned, lanUrl: cleaned[0]?.url ?? '' }
}

const ITEM_INSERT_SQL = `INSERT INTO item_icon (created_at, updated_at, icon_json, title, url, url_title, lan_url, extra_links_json, description, note, open_method, sort, pinned, item_icon_group_id, user_id)
     VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

function itemInsertParams(userId: number, groupId: number, body: Record<string, unknown>, sortFallback: number) {
  const url = sanitizeUrl(body.url)
  if (!url.ok)
    return { ok: false as const, message: 'URL scheme must be http or https' }
  const links = prepareLinks(body, sanitizeUrl(body.lanUrl).ok ? sanitizeUrl(body.lanUrl).url : '')
  if (!links.ok)
    return links
  const icon = normalizeIcon(body.icon)
  if (!safeIconSrc(icon.src || ''))
    return { ok: false as const, message: 'Invalid icon src URL' }
  const iconJson = JSON.stringify(icon)
  if (iconJson.length > 65000)
    return { ok: false as const, message: 'Icon configuration is too large' }
  const stamp = nowIso()
  const sort = asNumber(body.sort) || sortFallback
  return {
    ok: true as const,
    params: [
      stamp,
      stamp,
      iconJson,
      clip(String(body.title ?? '').trim(), 200),
      url.url,
      clip(String(body.urlTitle ?? '').trim(), 30),
      links.lanUrl,
      JSON.stringify(links.links),
      clip(String(body.description ?? '').trim(), 1000),
      clip(String(body.note ?? ''), 4000),
      asNumber(body.openMethod) || 2,
      sort,
      body.pinned ? 1 : 0,
      groupId,
      userId,
    ],
  }
}

async function insertItem(env: Env, userId: number, groupId: number, body: Record<string, unknown>, sortFallback: number) {
  const prepared = itemInsertParams(userId, groupId, body, sortFallback)
  if (!prepared.ok)
    return prepared
  const inserted = await env.DB.prepare(ITEM_INSERT_SQL).bind(...prepared.params).run()
  const row = await env.DB.prepare('SELECT * FROM item_icon WHERE id = ?').bind(inserted.meta?.last_row_id ?? 0).first<Record<string, unknown>>()
  return { ok: true as const, item: row ? mapItem(row) : null }
}

async function runBatch(env: Env, statements: ReturnType<ReturnType<Env['DB']['prepare']>['bind']>[]) {
  if (statements.length === 0)
    return []
  return env.DB.batch(statements)
}

async function replaceGroups(env: Env, userId: number, groups: Array<Record<string, unknown>>, mode: 'append' | 'overwrite') {
  // 追加导入去重（界面承诺“自动跳过重复项目”）：同名同类型分组复用，
  // 组内 URL 已存在的条目跳过，不再整组复制一份。
  const existingGroupId = new Map<string, number>()
  const existingUrls = new Map<number, Set<string>>()
  if (mode === 'append') {
    const rows = await env.DB.prepare(
      'SELECT id, title, group_type FROM item_icon_group WHERE user_id = ? AND deleted_at IS NULL',
    ).bind(userId).all<{ id: number, title: string, group_type: string }>()
    for (const row of rows.results ?? [])
      existingGroupId.set(`${row.group_type === 'webpage' ? 'webpage' : 'website'}\n${String(row.title ?? '').trim()}`, asNumber(row.id))
    const itemRows = await env.DB.prepare(
      'SELECT item_icon_group_id, url FROM item_icon WHERE user_id = ? AND deleted_at IS NULL',
    ).bind(userId).all<{ item_icon_group_id: number, url: string }>()
    for (const row of itemRows.results ?? []) {
      const gid = asNumber(row.item_icon_group_id)
      const set = existingUrls.get(gid) ?? new Set<string>()
      set.add(String(row.url ?? ''))
      existingUrls.set(gid, set)
    }
  }
  const planned: Array<{ params: unknown[], items: unknown[][], existingId: number }> = []
  let skipped = 0
  let itemTotal = 0
  for (const group of groups) {
    const title = String(group.title ?? '').trim()
    const rawItems = (Array.isArray(group.items) ? group.items : Array.isArray(group.children) ? group.children : []) as Record<string, unknown>[]
    if (!title) {
      skipped += rawItems.length
      continue
    }
    const stamp = nowIso()
    const groupType = String(group.groupType ?? '').toLowerCase() === 'webpage' ? 'webpage' : 'website'
    const existingId = mode === 'append' ? (existingGroupId.get(`${groupType}\n${title}`) ?? 0) : 0
    const seenUrls = new Set<string>(existingId ? (existingUrls.get(existingId) ?? []) : [])
    const itemParams: unknown[][] = []
    let index = 0
    for (const item of rawItems) {
      index++
      itemTotal++
      const prepared = itemInsertParams(userId, 0, item, index)
      if (!prepared.ok) {
        skipped++
        continue
      }
      if (mode === 'append') {
        const url = String(prepared.params[4] ?? '')
        if (url && seenUrls.has(url)) {
          skipped++
          continue
        }
        if (url)
          seenUrls.add(url)
      }
      itemParams.push(prepared.params)
    }
    planned.push({
      params: [stamp, stamp, String(group.icon ?? ''), clip(title, 50), clip(String(group.description ?? ''), 1000), asNumber(group.sort) || 9999, groupType, group.isPrivate ? 1 : 0, userId],
      items: itemParams,
      existingId,
    })
  }
  if (planned.length + itemTotal > 1000)
    return { groups: 0, items: 0, skippedItems: skipped, error: '单次导入最多 1000 个分组和图标，请拆开后再导入' }
  if (mode === 'overwrite') {
    // 覆盖导入直接硬删旧数据，不留软删除死行（jin 2026-12-12 定：旧的自动清）。
    await env.DB.prepare('DELETE FROM item_icon WHERE user_id = ?').bind(userId).run()
    await env.DB.prepare('DELETE FROM item_icon_group WHERE user_id = ?').bind(userId).run()
  }
  if (planned.length === 0)
    return { groups: 0, items: 0, skippedItems: skipped }
  const newGroups = planned.filter(group => !group.existingId)
  const groupResults = await runBatch(env, newGroups.map(group => env.DB.prepare(
    `INSERT INTO item_icon_group (created_at, updated_at, icon, title, description, sort, group_type, is_private, user_id)
     VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
  ).bind(...group.params)))
  let newIndex = 0
  const itemStatements = []
  for (const group of planned) {
    const groupId = group.existingId || asNumber(groupResults[newIndex++]?.meta?.last_row_id)
    for (const params of group.items) {
      params[13] = groupId
      itemStatements.push(env.DB.prepare(ITEM_INSERT_SQL).bind(...params))
    }
  }
  if (itemStatements.length > 0)
    await runBatch(env, itemStatements)
  return { groups: planned.length, items: itemStatements.length, skippedItems: skipped }
}

function manifestFromRows(groups: ReturnType<typeof mapGroup>[], items: ReturnType<typeof mapItem>[], userConfig: { panel?: unknown, searchEngine?: unknown } | null, fileMetas: Array<Record<string, unknown>> = []) {
  const byGroup = new Map<number, ReturnType<typeof mapItem>[]>()
  for (const item of items) {
    const list = byGroup.get(item.itemIconGroupId) ?? []
    list.push(item)
    byGroup.set(item.itemIconGroupId, list)
  }
  const icons = groups.map(group => ({
    title: group.title,
    icon: group.icon,
    description: group.description,
    sort: group.sort,
    groupType: group.groupType,
    isPrivate: group.isPrivate,
    children: (byGroup.get(group.id) ?? []).map(item => ({
      icon: item.icon,
      sort: item.sort,
      title: item.title,
      url: item.url,
      urlTitle: item.urlTitle,
      lanUrl: item.lanUrl,
      extraLinks: item.extraLinks,
      description: item.description,
      note: item.note,
      openMethod: item.openMethod,
      pinned: item.pinned,
    })),
  }))
  const manifest: Record<string, unknown> = {
    version: 2,
    format: 'x-panel-backup',
    appName: 'X-Panel',
    exportTime: nowIso(),
    appVersion: VERSION_NAME,
    icons,
    userConfig: userConfig ?? undefined,
    files: fileMetas,
  }
  const md5 = createHash('md5').update(JSON.stringify({ ...manifest, md5: undefined })).digest('hex')
  manifest.md5 = md5
  return manifest
}

async function loadUserBundle(env: Env, userId: number) {
  const groups = await queryGroups(env, userId, '', false)
  const items = await env.DB.prepare(
    'SELECT * FROM item_icon WHERE user_id = ? AND deleted_at IS NULL ORDER BY sort ASC, id ASC',
  ).bind(userId).all<Record<string, unknown>>()
  const cfg = await env.DB.prepare('SELECT panel_json, search_engine_json FROM user_config WHERE user_id = ?').bind(userId).first<{ panel_json: string, search_engine_json: string }>()
  let userConfig: { panel?: unknown, searchEngine?: unknown } | null = null
  if (cfg) {
    userConfig = {}
    if (cfg.panel_json)
      userConfig.panel = JSON.parse(cfg.panel_json)
    if (cfg.search_engine_json)
      userConfig.searchEngine = JSON.parse(cfg.search_engine_json)
  }
  const mappedItems = (items.results ?? []).map(mapItem)
  // 导出必须带上 R2 里的图标/壁纸文件，否则导回本地版一样裂图。
  const referenced = new Set<string>()
  for (const item of mappedItems) {
    const src = String((item.icon as { src?: string } | undefined)?.src ?? '')
    if (src.startsWith('/uploads/'))
      referenced.add(src.slice(1))
  }
  const panel = userConfig?.panel as { backgroundImageSrc?: string } | undefined
  if (panel?.backgroundImageSrc?.startsWith('/uploads/'))
    referenced.add(panel.backgroundImageSrc.slice(1))
  const files: BackupFileEntry[] = []
  const fileMetas: Array<Record<string, unknown>> = []
  for (const key of referenced) {
    if (key.includes('..'))
      continue
    const object = await env.BUCKET.get(key)
    if (!object)
      continue
    const bytes = new Uint8Array(await object.arrayBuffer())
    files.push({ key, bytes })
    fileMetas.push({
      zipPath: key,
      publicUrl: `/${key}`,
      fileName: key.slice(key.lastIndexOf('/') + 1),
      ext: key.slice(key.lastIndexOf('.')).toLowerCase(),
      fileType: panel?.backgroundImageSrc === `/${key}` ? 'wallpaper' : 'icon',
    })
  }
  return { manifest: manifestFromRows(groups, mappedItems, userConfig, fileMetas), files }
}

interface BackupFileEntry {
  key: string
  bytes: Uint8Array
}

const BACKUP_FILE_EXTS = new Set(['.png', '.jpg', '.jpeg', '.gif', '.webp', '.svg', '.ico'])

function backupFileContentType(key: string) {
  const ext = key.slice(key.lastIndexOf('.')).toLowerCase()
  if (ext === '.svg')
    return 'image/svg+xml; charset=utf-8'
  if (ext === '.png')
    return 'image/png'
  if (ext === '.jpg' || ext === '.jpeg')
    return 'image/jpeg'
  if (ext === '.gif')
    return 'image/gif'
  if (ext === '.webp')
    return 'image/webp'
  if (ext === '.ico')
    return 'image/x-icon'
  return 'application/octet-stream'
}

// 备份 zip 里的图标/壁纸文件在 uploads/... 下，与库里 /uploads/... 地址一一对应。
// 导入必须把它们同步进 R2，否则条目在、图标 404（2026-12-12 实测 65 个裂图）。
function collectBackupFiles(entries: Record<string, Uint8Array>): BackupFileEntry[] {
  const files: BackupFileEntry[] = []
  for (const [name, bytes] of Object.entries(entries)) {
    const key = name.replace(/\\/g, '/').replace(/^\.\//, '').replace(/^\//, '')
    if (!key.startsWith('uploads/') || key.includes('..') || key.endsWith('/'))
      continue
    const ext = key.slice(key.lastIndexOf('.')).toLowerCase()
    if (!BACKUP_FILE_EXTS.has(ext))
      continue
    const limit = ext === '.svg' ? 1024 * 1024 : 10 * 1024 * 1024
    if (bytes.length === 0 || bytes.length > limit)
      continue
    if (ext === '.svg') {
      const text = new TextDecoder().decode(bytes).toLowerCase()
      if (!text.includes('<svg') || text.includes('<script') || text.includes('javascript:'))
        continue
    }
    files.push({ key, bytes })
    if (files.length >= 2000)
      break
  }
  return files
}

async function uploadBackupFiles(env: Env, files: BackupFileEntry[]) {
  let uploaded = 0
  for (let i = 0; i < files.length; i += 10) {
    const chunk = files.slice(i, i + 10)
    const results = await Promise.allSettled(chunk.map(file =>
      env.BUCKET.put(file.key, file.bytes, { httpMetadata: { contentType: backupFileContentType(file.key) } }),
    ))
    uploaded += results.filter(result => result.status === 'fulfilled').length
  }
  return uploaded
}

// 导入后自动清旧：软删除残留行 + R2 里没人引用的旧图标/壁纸文件。
// R2 清理是尽力而为，失败不影响导入结果，下次导入继续清。
async function purgeImportLeftovers(env: Env, userId: number) {
  await env.DB.prepare('DELETE FROM item_icon WHERE user_id = ? AND deleted_at IS NOT NULL').bind(userId).run()
  await env.DB.prepare('DELETE FROM item_icon_group WHERE user_id = ? AND deleted_at IS NOT NULL').bind(userId).run()
  try {
    const referenced = new Set<string>()
    const items = await env.DB.prepare(
      'SELECT icon_json FROM item_icon WHERE deleted_at IS NULL',
    ).all<{ icon_json: string }>()
    for (const row of items.results ?? []) {
      try {
        const src = String((JSON.parse(row.icon_json || '{}') as { src?: string }).src ?? '')
        if (src.startsWith('/uploads/'))
          referenced.add(src.slice(1))
      }
      catch { /* ignore broken icon json */ }
    }
    const configs = await env.DB.prepare('SELECT panel_json FROM user_config').all<{ panel_json: string }>()
    for (const row of configs.results ?? []) {
      for (const match of String(row.panel_json ?? '').matchAll(/"(\/uploads\/[^"]+)"/g))
        referenced.add(match[1].slice(1))
    }
    const fileRows = await env.DB.prepare(
      'SELECT src FROM file WHERE deleted_at IS NULL',
    ).all<{ src: string }>()
    for (const row of fileRows.results ?? []) {
      if (row.src?.startsWith('/uploads/'))
        referenced.add(row.src.slice(1))
    }
    const orphans: string[] = []
    let cursor: string | undefined
    do {
      const listed = await env.BUCKET.list({ prefix: 'uploads/', cursor, limit: 1000 })
      for (const object of listed.objects) {
        if (!referenced.has(object.key))
          orphans.push(object.key)
      }
      cursor = listed.truncated ? listed.cursor : undefined
    } while (cursor && orphans.length < 300)
    for (let i = 0; i < Math.min(orphans.length, 300); i += 10) {
      await Promise.allSettled(orphans.slice(i, i + 10).map(key => env.BUCKET.delete(key)))
    }
    if (orphans.length > 0)
      console.log(`X-Panel import cleanup: removed ${Math.min(orphans.length, 300)} orphan R2 files`)
  }
  catch (error) {
    console.log('X-Panel import cleanup skipped:', error instanceof Error ? error.message : String(error))
  }
}

async function applyManifest(env: Env, userId: number, manifest: Record<string, unknown>, mode: 'append' | 'overwrite', importIcons: boolean, importStyle: boolean, files: BackupFileEntry[] = [], waitUntil?: (promise: Promise<unknown>) => void) {
  const icons = Array.isArray(manifest.icons) ? manifest.icons as Record<string, unknown>[] : []
  let stats: { groups: number, items: number, skippedItems: number, error?: string } = { groups: 0, items: 0, skippedItems: 0 }
  if (importIcons) {
    stats = await replaceGroups(env, userId, icons, mode)
    if (stats.error)
      return { ...stats, files: 0, styleRestored: false }
  }
  const uploadedFiles = files.length > 0 ? await uploadBackupFiles(env, files) : 0
  let styleRestored = false
  const userConfig = manifest.userConfig as { panel?: Record<string, unknown>, searchEngine?: Record<string, unknown> } | undefined
  if (importStyle && userConfig) {
    const current = await env.DB.prepare('SELECT user_id, panel_json, search_engine_json FROM user_config WHERE user_id = ?').bind(userId).first<{ panel_json: string, search_engine_json: string }>()
    const panelJson = userConfig.panel ? JSON.stringify(userConfig.panel) : (current?.panel_json || '{}')
    const searchJson = userConfig.searchEngine ? JSON.stringify(userConfig.searchEngine) : (current?.search_engine_json || '{}')
    if (!current) {
      await env.DB.prepare('INSERT INTO user_config (user_id, panel_json, search_engine_json) VALUES (?, ?, ?)').bind(userId, panelJson, searchJson).run()
    }
    else {
      await env.DB.prepare('UPDATE user_config SET panel_json = ?, search_engine_json = ? WHERE user_id = ?').bind(panelJson, searchJson, userId).run()
    }
    styleRestored = true
  }
  if (importIcons) {
    const cleanup = purgeImportLeftovers(env, userId)
    if (waitUntil)
      waitUntil(cleanup)
    else
      await cleanup
  }
  return { ...stats, files: uploadedFiles, styleRestored }
}

function parseBackupBytes(bytes: Uint8Array, filename: string): { manifest: Record<string, unknown>, files: BackupFileEntry[] } {
  if (bytes.length >= 2 && bytes[0] === 0x50 && bytes[1] === 0x4B) {
    const entries = unzipSync(bytes)
    const raw = entries['backup.json'] || Object.entries(entries).find(([name]) => name.endsWith('.json') && !name.includes('/'))?.[1]
    if (!raw)
      throw new Error('Backup archive does not contain backup.json')
    return { manifest: JSON.parse(strFromU8(raw)) as Record<string, unknown>, files: collectBackupFiles(entries) }
  }
  const asText = new TextDecoder().decode(bytes).trim()
  if (filename.toLowerCase().endsWith('.json') || asText.startsWith('{'))
    return { manifest: JSON.parse(asText) as Record<string, unknown>, files: [] }
  throw new Error('Invalid ZIP backup archive')
}

export interface AIConfig {
  provider: string
  apiKey: string
  baseUrl: string
  model: string
  chatProvider?: string
  chatApiKey?: string
  chatBaseUrl?: string
  chatModel?: string
}

// 对话模型配置：填了对话专用就用它，否则跟随主配置
export function chatConfigOf(c: AIConfig): AIConfig {
  if (!c.chatProvider && !c.chatBaseUrl && !c.chatModel)
    return c
  return {
    ...c,
    provider: c.chatProvider || c.provider,
    baseUrl: c.chatBaseUrl || c.baseUrl,
    model: c.chatModel || c.model,
    apiKey: c.chatApiKey || c.apiKey,
  }
}

// AI 配置：与 Go 版 getAIConfig 一致，从 module_config name="aiConfig" 读，
// 默认 OpenAI 兼容、指向 VM206 FREE 网关（局域网地址，Worker 访问不到，见 callOpenAI 的提示）。
export async function getAIConfig(env: Env, userId: number): Promise<AIConfig> {
  const config: AIConfig = {
    provider: 'workers-ai',
    apiKey: '',
    baseUrl: 'http://192.168.1.60:3001/v1',
    model: 'auto',
  }
  const row = await env.DB.prepare(
    'SELECT value_json FROM module_config WHERE user_id = ? AND name = ? AND deleted_at IS NULL LIMIT 1',
  ).bind(userId, 'aiConfig').first<{ value_json: string }>()
  if (!row?.value_json)
    return config
  try {
    const saved = JSON.parse(row.value_json) as Partial<AIConfig>
    if (typeof saved.provider === 'string' && saved.provider)
      config.provider = saved.provider
    if (typeof saved.apiKey === 'string')
      config.apiKey = saved.apiKey
    if (typeof saved.baseUrl === 'string' && saved.baseUrl)
      config.baseUrl = saved.baseUrl
    if (typeof saved.model === 'string' && saved.model)
      config.model = saved.model
    for (const k of ['chatProvider', 'chatApiKey', 'chatBaseUrl', 'chatModel'] as const) {
      if (typeof saved[k] === 'string')
        config[k] = saved[k]
    }
  }
  catch {
    // 配置损坏时用默认配置
  }
  return config
}

function isPrivateUrl(raw: string): boolean {
  try {
    const host = new URL(raw).hostname.toLowerCase()
    if (host === 'localhost' || host === '::1' || host === '0.0.0.0' || host.endsWith('.local'))
      return true
    if (/^127\./.test(host) || /^10\./.test(host) || /^192\.168\./.test(host))
      return true
    const m = /^172\.(\d+)\./.exec(host)
    if (m && Number(m[1]) >= 16 && Number(m[1]) <= 31)
      return true
    return false
  }
  catch {
    return false
  }
}

const AI_TIMEOUT_MS = 90000

async function callOpenAI(config: AIConfig, prompt: string, maxTokens = 120): Promise<string> {
  const base = (config.baseUrl || 'http://192.168.1.60:3001/v1').replace(/\/$/, '')
  if (isPrivateUrl(base))
    throw new Error('Worker 无法访问局域网地址，请在 AI 设置里改用 Cloudflare Workers AI')
  const headers: Record<string, string> = { 'Content-Type': 'application/json' }
  if (config.apiKey)
    headers.Authorization = `Bearer ${config.apiKey}`
  let resp: Response
  try {
    resp = await fetch(`${base}/chat/completions`, {
      method: 'POST',
      headers,
      body: JSON.stringify({ model: config.model, messages: [{ role: 'user', content: prompt }], stream: false, max_tokens: maxTokens, chat_template_kwargs: { enable_thinking: false }, reasoning_effort: 'low' }),
      signal: AbortSignal.timeout(AI_TIMEOUT_MS),
    })
  }
  catch (error) {
    throw new Error(`调用 AI 服务失败: ${error instanceof Error ? error.message : String(error)}`)
  }
  if (!resp.ok)
    throw new Error(`AI 服务返回错误: ${resp.status}`)
  const data = await resp.json() as { choices?: Array<{ message?: { content?: string, reasoning_content?: string } }> }
  const content = data.choices?.[0]?.message?.content?.trim() || data.choices?.[0]?.message?.reasoning_content?.trim() || ''
  if (!content)
    throw new Error('AI 未返回描述')
  return content
}

async function callGemini(config: AIConfig, prompt: string, maxTokens = 120): Promise<string> {
  const model = config.model || 'gemini-2.0-flash'
  const url = `https://generativelanguage.googleapis.com/v1beta/models/${encodeURIComponent(model)}:generateContent?key=${encodeURIComponent(config.apiKey)}`
  let resp: Response
  try {
    resp = await fetch(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ contents: [{ parts: [{ text: prompt }] }], generationConfig: { maxOutputTokens: maxTokens } }),
      signal: AbortSignal.timeout(AI_TIMEOUT_MS),
    })
  }
  catch (error) {
    throw new Error(`调用 Gemini 失败: ${error instanceof Error ? error.message : String(error)}`)
  }
  if (!resp.ok)
    throw new Error(`Gemini 返回错误: ${resp.status}`)
  const data = await resp.json() as { candidates?: Array<{ content?: { parts?: Array<{ text?: string }> } }> }
  const text = data.candidates?.[0]?.content?.parts?.[0]?.text?.trim() ?? ''
  if (!text)
    throw new Error('Gemini 未返回描述')
  return text
}

async function callWorkersAI(config: AIConfig, prompt: string, maxTokens = 120): Promise<string> {
  const url = config.baseUrl
  if (!url)
    throw new Error('请配置 Workers AI 的 BaseURL (格式: https://api.cloudflare.com/client/v4/accounts/{account_id}/ai/run/{model})')
  // Gemma 4 是推理模型，默认开启思考（thinking），首 call 很容易超过 30 秒
  // 超时（2026-12-10 实测：The operation was aborted due to timeout）。
  // 按 Cloudflare 文档关掉思考，只让它直接给答案；描述只要 25 字以内，
  // max_tokens 120 给足完整句空间，超长由 normalizeDescription 按标点收尾。只对 gemma-4 加这个参数，
  // 其他模型不受影响。
  const requestBody: Record<string, unknown> = {
    messages: [{ role: 'user', content: prompt }],
    max_tokens: maxTokens,
  }
  if (url.includes('gemma-4'))
    requestBody.chat_template_kwargs = { enable_thinking: false }
  let resp: Response
  try {
    resp = await fetch(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${config.apiKey}` },
      body: JSON.stringify(requestBody),
      signal: AbortSignal.timeout(AI_TIMEOUT_MS),
    })
  }
  catch (error) {
    throw new Error(`调用 Workers AI 失败: ${error instanceof Error ? error.message : String(error)}`)
  }
  if (!resp.ok)
    throw new Error(`Workers AI 返回错误: ${resp.status}`)
  const data = await resp.json() as {
    result?: { response?: string, choices?: Array<{ message?: { content?: string } }> } | string
    choices?: Array<{ message?: { content?: string } }>
  }
  // Workers AI 的返回形状因模型而异，实测三种都要取（2026-12-11 调试 Worker 原样回显）：
  // - Llama 等：result.response
  // - Gemma 4 走 REST /ai/run/：result.choices[0].message.content（result 里包着
  //   OpenAI 式 chat.completion，含 choices/usage；不是顶层 choices，也不是 response）
  // - 绑定 env.AI.run 式：顶层 choices[0].message.content
  // 只读其中一种都会误报“Workers AI 未返回描述”。
  const result = data.result
  const text = (typeof result === 'string' ? result.trim() : '')
    || (typeof result === 'object' && result
      ? (result.choices?.[0]?.message?.content?.trim() || result.response?.trim() || '')
      : '')
    || data.choices?.[0]?.message?.content?.trim()
    || ''
  if (!text)
    throw new Error('Workers AI 未返回描述')
  return text
}

// normalizeDescription 把 AI 返回规范化到 25 字以内：跳过开场白行（“以下是…”、
// 以冒号结尾的引导行），取第一行有效内容，去首尾引号与空白，超长按字符截断。
function normalizeDescription(s: string): string {
  for (const raw of s.split('\n')) {
    let line = raw.trim()
    if (!line || line.endsWith('：') || line.endsWith(':') || line.includes('以下是'))
      continue
    line = line.replace(/^["'“”‘’]+|["'“”‘’]+$/g, '').trim()
    if (!line)
      continue
    const colon = line.indexOf('：')
    if (colon > 0 && (line.startsWith('描述') || line.startsWith('网站描述')))
      line = line.slice(colon + 1).trim()
    const chars = Array.from(line)
    if (chars.length > 25) {
      // 超长按标点收尾，不硬截半截话
      let cut = -1
      for (let i = 24; i >= 10; i--) {
        if ('。！？；'.includes(chars[i])) { cut = i; break }
      }
      if (cut < 0) {
        for (let i = 24; i >= 10; i--) {
          if ('，、'.includes(chars[i])) { cut = i; break }
        }
      }
      line = cut >= 0
        ? chars.slice(0, cut).join('')
        : chars.slice(0, 25).join('').replace(/[的了和与及让把被在为、，：；]+$/, '')
    }
    return line.trim().replace(/[。！？；，、]+$/, '')
  }
  return ''
}

export async function callAI(config: AIConfig, prompt: string, maxTokens = 120): Promise<string> {
  switch (config.provider) {
    case 'gemini':
      return callGemini(config, prompt, maxTokens)
    case 'workers-ai':
      return callWorkersAI(config, prompt, maxTokens)
    default:
      return callOpenAI(config, prompt, maxTokens)
  }
}

// 图标默认大小：读用户面板配置 iconDefaultScale（-20..20），新建站点未单独调大小时套用
async function defaultIconScale(env: Env, userId: number): Promise<number> {
  const row = await env.DB.prepare('SELECT panel_json FROM user_config WHERE user_id = ?').bind(userId).first<{ panel_json: string }>()
  if (!row?.panel_json)
    return 0
  try {
    const panel = JSON.parse(row.panel_json) as Record<string, unknown>
    const raw = Number(panel.iconDefaultScale)
    if (!Number.isFinite(raw))
      return 0
    return Math.max(-20, Math.min(20, Math.round(raw)))
  }
  catch {
    return 0
  }
}

async function applyDefaultIconScale(env: Env, userId: number, body: Record<string, unknown>) {
  const icon = (body.icon && typeof body.icon === 'object' ? body.icon : {}) as Record<string, unknown>
  if (asNumber(icon.scale) !== 0)
    return
  const def = await defaultIconScale(env, userId)
  if (def !== 0)
    body.icon = { ...icon, scale: def }
}

// AI 归类：抓页面标题/描述给 AI 参考，抓不到不报错
async function fetchPageHints(rawUrl: string): Promise<{ title: string, desc: string }> {
  try {
    const parsed = new URL(rawUrl)
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:')
      return { title: '', desc: '' }
    const resp = await fetch(rawUrl, {
      headers: { 'User-Agent': 'Mozilla/5.0 (compatible; Pi-Panel/2.5)' },
      signal: AbortSignal.timeout(8000),
      redirect: 'follow',
    })
    const html = (await resp.text()).slice(0, 256 * 1024)
    const titleMatch = html.match(/<title[^>]*>([\s\S]*?)<\/title>/i)
    const descMatch = html.match(/<meta[^>]+(?:name|property)=["'](?:description|og:description)["'][^>]+content=["']([^"']*)["']/i)
      || html.match(/<meta[^>]+content=["']([^"']*)["'][^>]+(?:name|property)=["'](?:description|og:description)["']/i)
    return {
      title: clip((titleMatch?.[1] ?? '').replace(/<[^>]+>/g, '').trim(), 80),
      desc: clip((descMatch?.[1] ?? '').trim(), 200),
    }
  }
  catch {
    return { title: '', desc: '' }
  }
}

export function parseClassifyResult(raw: string, groups: Array<{ id: number, title: string }>) {
  const start = raw.indexOf('{')
  const end = raw.lastIndexOf('}')
  if (start < 0 || end <= start) {
    if (!raw.trim())
      return null
    // 无大括号走正则兜底
    const grab = (key: string) => raw.match(new RegExp(`"${key}"\\s*:\\s*"([^"]*)"`))?.[1] ?? ''
    const gid = Number(raw.match(/"groupId"\s*:\s*(\d+)/)?.[1] ?? 0)
    if (!grab('groupTitle') && !gid && !grab('title'))
      return null
    const result = { groupId: 0, groupTitle: '', title: grab('title').trim(), description: normalizeDescription(grab('description')) }
    for (const g of groups) {
      if (g.id === gid || (grab('groupTitle') && g.title === grab('groupTitle').trim())) {
        result.groupId = g.id
        result.groupTitle = g.title
        break
      }
    }
    return result
  }
  let parsed: Record<string, unknown> | null = null
  const candidate = raw.slice(start, end + 1)
  const attempts = [candidate, candidate.replace(/,\s*}/g, '}')]
  let fixed = attempts[1]
  if ((fixed.match(/"/g) ?? []).length % 2 === 1)
    fixed += '"'
  while ((fixed.match(/\{/g) ?? []).length > (fixed.match(/\}/g) ?? []).length)
    fixed += '}'
  attempts.push(fixed)
  for (const a of attempts) {
    try {
      parsed = JSON.parse(a) as Record<string, unknown>
      break
    }
    catch { /* 下一级修复 */ }
  }
  if (!parsed) {
    const grab = (key: string) => raw.match(new RegExp(`"${key}"\\s*:\\s*"([^"]*)"`))?.[1] ?? ''
    const gid = Number(raw.match(/"groupId"\s*:\s*(\d+)/)?.[1] ?? 0)
    parsed = { groupTitle: grab('groupTitle'), groupId: gid, title: grab('title'), description: grab('description') }
    if (!parsed.groupTitle && !gid && !parsed.title)
      return null
  }
  const result = {
    groupId: 0,
    groupTitle: '',
    title: String(parsed.title ?? '').trim(),
    description: normalizeDescription(String(parsed.description ?? '')),
  }
  const wantedId = asNumber(parsed.groupId)
  const wantedTitle = String(parsed.groupTitle ?? '').trim()
  for (const g of groups) {
    if (g.id === wantedId || (wantedTitle && g.title === wantedTitle)) {
      result.groupId = g.id
      result.groupTitle = g.title
      break
    }
  }
  return result
}

export function registerPanelRoutes(app: AppHono) {
  app.post('/api/panel/itemIconGroup/edit', requireLogin, async (c) => {
    const body = await readJson(c)
    if (!body)
      return errorParam(c, 'invalid JSON')
    const title = String(body.title ?? '').trim()
    if (!title)
      return errorParam(c, 'Title is mandatory')
    const userId = c.get('user').id
    const id = asNumber(body.id)
    if (id) {
      const existing = await c.env.DB.prepare(
        'SELECT * FROM item_icon_group WHERE id = ? AND user_id = ? AND deleted_at IS NULL',
      ).bind(id, userId).first<Record<string, unknown>>()
      if (!existing)
        return errorByCode(c, -1)
      const groupType = String(body.groupType ?? '').trim()
      await c.env.DB.prepare(
        `UPDATE item_icon_group SET icon = ?, title = ?, description = ?, updated_at = ?
         ${groupType ? ', group_type = ?' : ''} ${asNumber(body.sort) ? ', sort = ?' : ''} ${body.isPrivate !== undefined ? ', is_private = ?' : ''}
         WHERE id = ? AND user_id = ?`,
      ).bind(
        String(body.icon ?? ''),
        clip(title, 50),
        clip(String(body.description ?? ''), 1000),
        nowIso(),
        ...(groupType ? [groupType.toLowerCase() === 'webpage' ? 'webpage' : 'website'] : []),
        ...(asNumber(body.sort) ? [asNumber(body.sort)] : []),
        ...(body.isPrivate !== undefined ? [body.isPrivate ? 1 : 0] : []),
        id,
        userId,
      ).run()
      const updated = await c.env.DB.prepare('SELECT * FROM item_icon_group WHERE id = ?').bind(id).first<Record<string, unknown>>()
      return ok(c, updated ? mapGroup(updated) : {})
    }
    const stamp = nowIso()
    const groupType = String(body.groupType ?? '').trim().toLowerCase() === 'webpage' ? 'webpage' : 'website'
    const sort = asNumber(body.sort) || 9999
    const inserted = await c.env.DB.prepare(
      `INSERT INTO item_icon_group (created_at, updated_at, icon, title, description, sort, group_type, is_private, user_id)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
    ).bind(stamp, stamp, String(body.icon ?? ''), clip(title, 50), clip(String(body.description ?? ''), 1000), sort, groupType, body.isPrivate ? 1 : 0, userId).run()
    const created = await c.env.DB.prepare('SELECT * FROM item_icon_group WHERE id = ?').bind(inserted.meta?.last_row_id ?? 0).first<Record<string, unknown>>()
    return ok(c, created ? mapGroup(created) : {})
  })

  app.post('/api/panel/itemIconGroup/getList', publicMode, async (c) => {
    const body = await readJson(c) ?? {}
    const readOnly = c.get('visitMode') === 1
    const groups = await ensureGroups(c.env, c.get('user').id, String(body.groupType ?? ''), readOnly)
    return okList(c, groups, 0)
  })

  app.post('/api/panel/itemIconGroup/deletes', requireLogin, async (c) => {
    const body = await readJson(c)
    if (!body)
      return errorParam(c, 'invalid JSON')
    const ids = [...new Set((Array.isArray(body.ids) ? body.ids : []).map(asNumber).filter(id => id > 0))]
    if (ids.length === 0)
      return ok(c)
    const userId = c.get('user').id
    const total = await c.env.DB.prepare('SELECT COUNT(*) AS n FROM item_icon_group WHERE user_id = ? AND deleted_at IS NULL').bind(userId).first<{ n: number }>()
    const marks = ids.map(() => '?').join(', ')
    const match = await c.env.DB.prepare(
      `SELECT COUNT(*) AS n FROM item_icon_group WHERE user_id = ? AND deleted_at IS NULL AND id IN (${marks})`,
    ).bind(userId, ...ids).first<{ n: number }>()
    if (asNumber(total?.n) - asNumber(match?.n) < 1)
      return errorCode(c, 1201, 'At least one must be retained')
    const stamp = nowIso()
    await c.env.DB.prepare(`UPDATE item_icon_group SET deleted_at = ? WHERE user_id = ? AND id IN (${marks})`).bind(stamp, userId, ...ids).run()
    await c.env.DB.prepare(`UPDATE item_icon SET deleted_at = ? WHERE user_id = ? AND item_icon_group_id IN (${marks}) AND deleted_at IS NULL`).bind(stamp, userId, ...ids).run()
    return ok(c)
  })

  app.post('/api/panel/itemIconGroup/saveSort', requireLogin, async (c) => {
    const body = await readJson(c)
    if (!body)
      return errorParam(c, 'invalid JSON')
    const items = Array.isArray(body.sortItems) ? body.sortItems as Array<{ id?: number, sort?: number }> : []
    if (items.length > 500)
      return errorParam(c, 'Too many sort items (max 500)')
    const now = nowIso()
    const userId = c.get('user').id
    await runBatch(c.env, items.map(item => c.env.DB.prepare(
      'UPDATE item_icon_group SET sort = ?, updated_at = ? WHERE user_id = ? AND id = ?',
    ).bind(asNumber(item.sort), now, userId, asNumber(item.id))))
    return ok(c)
  })

  app.post('/api/panel/itemIcon/edit', requireLogin, async (c) => {
    const body = await readJson(c)
    if (!body)
      return errorParam(c, 'invalid JSON')
    const groupId = asNumber(body.itemIconGroupId)
    if (!groupId)
      return errorParam(c, 'Group is mandatory')
    const userId = c.get('user').id
    if (!await ownedGroup(c.env, userId, groupId))
      return errorCode(c, 1005, '')
    const url = sanitizeUrl(body.url)
    if (!url.ok)
      return errorParam(c, 'URL scheme must be http or https')
    if (url.url) {
      const rows = await c.env.DB.prepare(
        `SELECT id, title, url FROM item_icon WHERE user_id = ? AND deleted_at IS NULL ${asNumber(body.id) ? 'AND id != ?' : ''}`,
      ).bind(...(asNumber(body.id) ? [userId, asNumber(body.id)] : [userId])).all<{ id: number, title: string, url: string }>()
      const want = normalizeUrlForDup(url.url)
      const dup = (rows.results ?? []).find(r => normalizeUrlForDup(String(r.url ?? '')) === want)
      if (dup)
        return errorMsg(c, `已有重复链接：[${dup.title}]，请修改！`)
    }
    if (asNumber(body.id)) {
      const owned = await c.env.DB.prepare('SELECT id FROM item_icon WHERE id = ? AND user_id = ? AND deleted_at IS NULL').bind(asNumber(body.id), userId).first()
      if (!owned)
        return errorByCode(c, -1)
      const links = prepareLinks(body, '')
      if (!links.ok)
        return errorParam(c, links.message)
      const icon = normalizeIcon(body.icon)
      if (!safeIconSrc(icon.src || ''))
        return errorParam(c, 'Invalid icon src URL')
      await c.env.DB.prepare(
        `UPDATE item_icon SET icon_json = ?, title = ?, url = ?, url_title = ?, lan_url = ?, extra_links_json = ?, description = ?, note = ?, open_method = ?, item_icon_group_id = ?, pinned = ?, updated_at = ? WHERE id = ? AND user_id = ?`,
      ).bind(JSON.stringify(icon), clip(String(body.title ?? '').trim(), 200), url.url, clip(String(body.urlTitle ?? '').trim(), 30), links.lanUrl, JSON.stringify(links.links), clip(String(body.description ?? '').trim(), 1000), clip(String(body.note ?? ''), 4000), asNumber(body.openMethod), groupId, body.pinned ? 1 : 0, nowIso(), asNumber(body.id), userId).run()
      const row = await c.env.DB.prepare('SELECT * FROM item_icon WHERE id = ?').bind(asNumber(body.id)).first<Record<string, unknown>>()
      return ok(c, row ? mapItem(row) : {})
    }
    await applyDefaultIconScale(c.env, userId, body)
    const saved = await insertItem(c.env, userId, groupId, body, 9999)
    if (!saved.ok)
      return errorParam(c, saved.message)
    return ok(c, saved.item)
  })

  app.post('/api/panel/itemIcon/addMultiple', requireLogin, async (c) => {
    let body: unknown
    try {
      body = await c.req.json()
    }
    catch {
      return errorParam(c, 'invalid JSON')
    }
    if (!Array.isArray(body))
      return errorParam(c, 'invalid JSON')
    if (body.length > 100)
      return errorParam(c, 'Too many items in one batch (max 100)')
    const userId = c.get('user').id
    for (const raw of body) {
      if (raw && typeof raw === 'object')
        await applyDefaultIconScale(c.env, userId, raw as Record<string, unknown>)
    }
    const pending: unknown[][] = []
    const groupIds: number[] = []
    let index = 0
    for (const raw of body) {
      index++
      const item = raw as Record<string, unknown>
      const groupId = asNumber(item.itemIconGroupId)
      if (!groupId)
        return errorParam(c, `Item #${index}: group is mandatory`)
      const prepared = itemInsertParams(userId, groupId, item, index)
      if (!prepared.ok)
        return errorParam(c, `Item #${index}: ${prepared.message}`)
      pending.push(prepared.params)
      groupIds.push(groupId)
    }
    const uniqueGroups = [...new Set(groupIds)]
    const allowed = new Set<number>()
    for (let offset = 0; offset < uniqueGroups.length; offset += 80) {
      const slice = uniqueGroups.slice(offset, offset + 80)
      const marks = slice.map(() => '?').join(', ')
      const rows = await c.env.DB.prepare(
        `SELECT id FROM item_icon_group WHERE user_id = ? AND deleted_at IS NULL AND id IN (${marks})`,
      ).bind(userId, ...slice).all<{ id: number }>()
      for (const row of rows.results ?? [])
        allowed.add(asNumber(row.id))
    }
    if (groupIds.some(id => !allowed.has(id)))
      return errorCode(c, 1005, '')
    const inserted = await runBatch(c.env, pending.map(params => c.env.DB.prepare(ITEM_INSERT_SQL).bind(...params)))
    const ids = inserted.map(row => asNumber(row.meta?.last_row_id)).filter(id => id > 0)
    if (ids.length === 0)
      return ok(c, [])
    const marks = ids.map(() => '?').join(', ')
    const rows = await c.env.DB.prepare(`SELECT * FROM item_icon WHERE id IN (${marks})`).bind(...ids).all<Record<string, unknown>>()
    const byId = new Map((rows.results ?? []).map(row => [asNumber(row.id), mapItem(row)]))
    return ok(c, ids.map(id => byId.get(id) ?? null))
  })

  app.post('/api/panel/itemIcon/getListByGroupId', publicMode, async (c) => {
    const body = await readJson(c)
    if (!body)
      return errorParam(c, 'invalid JSON')
    const groupId = asNumber(body.itemIconGroupId)
    const userId = c.get('user').id
    if (c.get('visitMode') === 1) {
      const visible = await c.env.DB.prepare(
        'SELECT id FROM item_icon_group WHERE id = ? AND user_id = ? AND deleted_at IS NULL AND (is_private = 0 OR is_private IS NULL)',
      ).bind(groupId, userId).first()
      if (!visible)
        return okList(c, [], 0)
    }
    const rows = await c.env.DB.prepare(
      'SELECT * FROM item_icon WHERE item_icon_group_id = ? AND user_id = ? AND deleted_at IS NULL ORDER BY pinned DESC, sort ASC, created_at DESC',
    ).bind(groupId, userId).all<Record<string, unknown>>()
    return okList(c, (rows.results ?? []).map(mapItem), 0)
  })

  app.post('/api/panel/itemIcon/getListWithGroups', publicMode, async (c) => {
    const body = await readJson(c) ?? {}
    const readOnly = c.get('visitMode') === 1
    const groups = await ensureGroups(c.env, c.get('user').id, String(body.groupType ?? ''), readOnly)
    const result = []
    for (const group of groups) {
      const rows = await c.env.DB.prepare(
        'SELECT * FROM item_icon WHERE item_icon_group_id = ? AND user_id = ? AND deleted_at IS NULL ORDER BY pinned DESC, sort ASC, created_at DESC',
      ).bind(group.id, c.get('user').id).all<Record<string, unknown>>()
      result.push({ ...group, items: (rows.results ?? []).map(mapItem) })
    }
    return okList(c, result, result.length)
  })

  app.post('/api/panel/itemIcon/deletes', requireLogin, async (c) => {
    const body = await readJson(c)
    if (!body)
      return errorParam(c, 'invalid JSON')
    const ids = (Array.isArray(body.ids) ? body.ids : []).map(asNumber).filter(id => id > 0)
    if (ids.length === 0)
      return ok(c)
    const marks = ids.map(() => '?').join(', ')
    await c.env.DB.prepare(
      `UPDATE item_icon SET deleted_at = ? WHERE user_id = ? AND id IN (${marks})`,
    ).bind(nowIso(), c.get('user').id, ...ids).run()
    return ok(c)
  })

  app.post('/api/panel/itemIcon/saveSort', requireLogin, async (c) => {
    const body = await readJson(c)
    if (!body)
      return errorParam(c, 'invalid JSON')
    const groupId = asNumber(body.itemIconGroupId)
    if (!groupId)
      return errorParam(c, 'Group is mandatory')
    const items = Array.isArray(body.sortItems) ? body.sortItems as Array<{ id?: number, sort?: number }> : []
    if (items.length > 500)
      return errorParam(c, 'Too many sort items (max 500)')
    if (!await ownedGroup(c.env, c.get('user').id, groupId))
      return errorCode(c, 1005, '')
    const now = nowIso()
    const userId = c.get('user').id
    await runBatch(c.env, items.map(item => c.env.DB.prepare(
      'UPDATE item_icon SET item_icon_group_id = ?, sort = ?, updated_at = ? WHERE user_id = ? AND id = ?',
    ).bind(groupId, asNumber(item.sort), now, userId, asNumber(item.id))))
    return ok(c)
  })

  app.post('/api/panel/itemIcon/saveSortBatch', requireLogin, async (c) => {
    const body = await readJson(c)
    if (!body)
      return errorParam(c, 'invalid JSON')
    const groups = Array.isArray(body.groups) ? body.groups as Array<Record<string, unknown>> : []
    if (groups.length === 0)
      return ok(c)
    if (groups.length > 20)
      return errorParam(c, 'Too many groups in one batch')
    const now = nowIso()
    const userId = c.get('user').id
    const statements = []
    let itemCount = 0
    for (const group of groups) {
      const groupId = asNumber(group.itemIconGroupId)
      if (!groupId || !await ownedGroup(c.env, userId, groupId))
        return errorCode(c, 1005, '')
      const items = Array.isArray(group.sortItems) ? group.sortItems as Array<{ id?: number, sort?: number }> : []
      itemCount += items.length
      if (itemCount > 500)
        return errorParam(c, 'Too many sort items (max 500)')
      for (const item of items) {
        statements.push(c.env.DB.prepare(
          'UPDATE item_icon SET item_icon_group_id = ?, sort = ?, updated_at = ? WHERE user_id = ? AND id = ?',
        ).bind(groupId, asNumber(item.sort), now, userId, asNumber(item.id)))
      }
    }
    await runBatch(c.env, statements)
    return ok(c)
  })

  // AI 生成网站描述（与 Go 版 /panel/item/generateDescription 一致）：
  // 前端调 POST /panel/item/generateDescription {url, title}，返回 {description}。
  // 配置从 module_config name="aiConfig" 读（provider/apiKey/baseUrl/model）。
  app.post('/api/panel/item/generateDescription', requireLogin, async (c) => {
    const body = await readJson(c)
    if (!body)
      return errorParam(c, 'invalid JSON')
    const url = String(body.url ?? '').trim()
    const title = String(body.title ?? '').trim()
    if (!url && !title)
      return errorParam(c, '网址和标题不能都为空')
    const prompt = `请为以下网站生成一句简短的中文描述（15到20字，必须是完整的一句话，不要半截话，只输出描述本身，不要解释、不要加引号、不要加多余文字）：\n网址：${url}\n标题：${title}`
    const config = await getAIConfig(c.env, c.get('user').id)
    try {
      const raw = await callAI(config, prompt)
      // 硬上限：模型常不遵守字数要求，返回后统一规范化到 25 字以内
      const description = normalizeDescription(raw)
      if (!description)
        return errorMsg(c, 'AI 返回的描述为空')
      return ok(c, { description })
    }
    catch (error) {
      return errorMsg(c, error instanceof Error ? error.message : 'AI 生成失败')
    }
  })

  // 批量补描述：一次最多 20 个，返回进度，前端可连点续跑
  app.post('/api/panel/item/batchGenerateDescriptions', requireLogin, async (c) => {
    const userId = c.get('user').id
    const rows = await c.env.DB.prepare(
      "SELECT id, title, url FROM item_icon WHERE user_id = ? AND deleted_at IS NULL AND (description IS NULL OR TRIM(description) = '') LIMIT 20",
    ).bind(userId).all<any>()
    const items = rows.results ?? []
    const config = await getAIConfig(c.env, userId)
    let success = 0
    let failed = 0
    for (const it of items) {
      try {
        const prompt = `请为以下网站生成一句简短的中文描述（15到20字，必须是完整的一句话，不要半截话，只输出描述本身，不要解释、不要加引号、不要加多余文字）：\n网址：${it.url}\n标题：${it.title}`
        const description = normalizeDescription(await callAI(config, prompt))
        if (!description)
          throw new Error('empty')
        await c.env.DB.prepare('UPDATE item_icon SET description = ? WHERE id = ? AND user_id = ?').bind(description, it.id, userId).run()
        success++
      }
      catch {
        failed++
      }
    }
    const remain = await c.env.DB.prepare(
      "SELECT COUNT(*) AS n FROM item_icon WHERE user_id = ? AND deleted_at IS NULL AND (description IS NULL OR TRIM(description) = '')",
    ).bind(userId).first<any>()
    return ok(c, { total: items.length, success, failed, remaining: Number(remain?.n ?? 0) })
  })

  app.post('/api/panel/itemIcon/importAppend', requireLogin, async (c) => {
    const body = await readJson(c)
    if (!body)
      return errorParam(c, 'invalid JSON')
    const groups = Array.isArray(body.groups) ? body.groups as Record<string, unknown>[] : []
    const imported = await replaceGroups(c.env, c.get('user').id, groups, 'append')
    if (imported.error)
      return errorMsg(c, imported.error)
    return ok(c, imported)
  })

  app.post('/api/panel/itemIcon/importOverwrite', requireLogin, async (c) => {
    const body = await readJson(c)
    if (!body)
      return errorParam(c, 'invalid JSON')
    const groups = Array.isArray(body.groups) ? body.groups as Record<string, unknown>[] : []
    const imported = await replaceGroups(c.env, c.get('user').id, groups, 'overwrite')
    if (imported.error)
      return errorMsg(c, imported.error)
    return ok(c, imported)
  })

  app.post('/api/panel/userConfig/set', requireLogin, async (c) => {
    const body = await readJson(c)
    if (!body)
      return errorParam(c, 'invalid JSON')
    const hasPanel = Object.prototype.hasOwnProperty.call(body, 'panel') && body.panel != null
    const hasSearch = Object.prototype.hasOwnProperty.call(body, 'searchEngine') && body.searchEngine != null
    if (!hasPanel && !hasSearch)
      return ok(c)
    const userId = c.get('user').id
    const current = await c.env.DB.prepare('SELECT panel_json, search_engine_json FROM user_config WHERE user_id = ?').bind(userId).first<{ panel_json: string, search_engine_json: string }>()
    const panelJson = hasPanel ? JSON.stringify(body.panel) : (current?.panel_json || '{}')
    const searchJson = hasSearch ? JSON.stringify(body.searchEngine) : (current?.search_engine_json || '{}')
    if (!current)
      await c.env.DB.prepare('INSERT INTO user_config (user_id, panel_json, search_engine_json) VALUES (?, ?, ?)').bind(userId, panelJson, searchJson).run()
    else
      await c.env.DB.prepare('UPDATE user_config SET panel_json = ?, search_engine_json = ? WHERE user_id = ?').bind(panelJson, searchJson, userId).run()
    return ok(c)
  })

  app.post('/api/panel/userConfig/get', publicMode, async (c) => {
    const row = await c.env.DB.prepare('SELECT user_id, panel_json, search_engine_json FROM user_config WHERE user_id = ?').bind(c.get('user').id).first<{ user_id: number, panel_json: string, search_engine_json: string }>()
    if (!row)
      return errorByCode(c, -1)
    const panel = row.panel_json && row.panel_json !== 'null' ? JSON.parse(row.panel_json) : null
    const searchEngine = row.search_engine_json && row.search_engine_json !== 'null' ? JSON.parse(row.search_engine_json) : null
    return ok(c, { userId: row.user_id, panel, searchEngine })
  })

  app.post('/api/system/moduleConfig/save', requireLogin, async (c) => {
    const body = await readJson(c)
    if (!body)
      return errorParam(c, 'invalid JSON')
    const name = String(body.name ?? '').trim()
    if (!name)
      return errorParam(c, 'name is required')
    const valueJson = JSON.stringify(body.value ?? {})
    const userId = c.get('user').id
    const existing = await c.env.DB.prepare(
      'SELECT id FROM module_config WHERE user_id = ? AND name = ? AND deleted_at IS NULL',
    ).bind(userId, name).first<{ id: number }>()
    if (!existing) {
      const stamp = nowIso()
      await c.env.DB.prepare(
        'INSERT INTO module_config (created_at, updated_at, user_id, name, value_json) VALUES (?, ?, ?, ?, ?)',
      ).bind(stamp, stamp, userId, name, valueJson).run()
    }
    else {
      await c.env.DB.prepare('UPDATE module_config SET value_json = ?, updated_at = ? WHERE id = ?').bind(valueJson, nowIso(), existing.id).run()
    }
    return ok(c)
  })

  app.post('/api/system/moduleConfig/getByName', publicMode, async (c) => {
    const body = await readJson(c)
    if (!body)
      return errorParam(c, 'invalid JSON')
    const row = await c.env.DB.prepare(
      'SELECT value_json FROM module_config WHERE user_id = ? AND name = ? AND deleted_at IS NULL LIMIT 1',
    ).bind(c.get('user').id, String(body.name ?? '')).first<{ value_json: string }>()
    if (!row?.value_json)
      return ok(c, null)
    return ok(c, JSON.parse(row.value_json))
  })

  app.post('/api/panel/backup/export', requireLogin, async (c) => {
    const { manifest, files } = await loadUserBundle(c.env, c.get('user').id)
    if ((c.req.query('format') || '').toLowerCase() === 'json')
      return ok(c, manifest)
    const entries: Record<string, Uint8Array> = { 'backup.json': strToU8(JSON.stringify(manifest, null, 2)) }
    for (const file of files)
      entries[file.key] = file.bytes
    const zipped = zipSync(entries)
    return c.body(new Blob([zipped]), 200, {
      'content-type': 'application/zip',
      'content-disposition': 'attachment; filename="XPanel-Backup.zip"',
      'cache-control': 'no-store',
    })
  })

  app.post('/api/panel/backup/import', requireLogin, async (c) => {
    const form = await c.req.parseBody()
    const mode = String(form.mode ?? '').toLowerCase() === 'overwrite' ? 'overwrite' : 'append'
    const importIcons = String(form.importIcons ?? 'true') !== 'false'
    const importStyle = String(form.importStyle ?? 'true') !== 'false'
    if (!importIcons && !importStyle)
      return errorParam(c, 'Nothing selected to import')
    const file = form.file
    if (!(file instanceof Blob))
      return errorParam(c, 'Backup archive file is required')
    if (file.size > 32 * 1024 * 1024)
      return errorMsg(c, '备份文件超过 32MB，请缩小后再导入')
    let manifest: Record<string, unknown>
    let backupFiles: BackupFileEntry[] = []
    try {
      const name = file instanceof File ? file.name : 'backup.zip'
      const parsed = parseBackupBytes(new Uint8Array(await file.arrayBuffer()), name)
      manifest = parsed.manifest
      backupFiles = parsed.files
    }
    catch (error) {
      return errorParam(c, error instanceof Error ? error.message : 'Invalid ZIP backup archive')
    }
    if (String(manifest.format ?? '') !== 'x-panel-backup' && !String(manifest.appName ?? ''))
      return errorParam(c, 'Unrecognized backup format')
    let waitUntil: ((promise: Promise<unknown>) => void) | undefined
    try {
      const ctx = c.executionCtx
      waitUntil = promise => ctx.waitUntil(promise)
    }
    catch { /* no execution context (tests): cleanup runs inline */ }
    const result = await applyManifest(c.env, c.get('user').id, manifest, mode, importIcons, importStyle, backupFiles, waitUntil)
    if (result.error)
      return errorMsg(c, result.error)
    return ok(c, result)
  })
  // 个人 API Key 管理（仅登录会话；API Key 本身不在白名单内，不能管理钥匙）
  app.post('/api/panel/apiKeys/list', requireLogin, async (c) => {
    await ensureApiKeyTable(c.env)
    const rows = await c.env.DB.prepare(
      'SELECT id, name, key_prefix, scope, last_used_at, created_at FROM api_key WHERE user_id = ? AND deleted_at IS NULL ORDER BY id DESC',
    ).bind(c.get('user').id).all<Record<string, unknown>>()
    const list = (rows.results ?? []).map(r => ({
      id: asNumber(r.id),
      name: String(r.name ?? ''),
      keyPrefix: String(r.key_prefix ?? ''),
      scope: String(r.scope ?? 'read'),
      lastUsedAt: r.last_used_at ?? null,
      createTime: r.created_at,
    }))
    return okList(c, list, list.length)
  })

  app.post('/api/panel/apiKeys/create', requireLogin, async (c) => {
    const body = await readJson(c)
    if (!body)
      return errorParam(c, 'invalid JSON')
    const name = String(body.name ?? '').trim()
    const scope = String(body.scope ?? '')
    if (!name || Array.from(name).length > 64)
      return errorMsg(c, '名称必填且不超过 64 字')
    if (scope !== 'read' && scope !== 'write')
      return errorMsg(c, 'scope 只能是 read 或 write')
    await ensureApiKeyTable(c.env)
    const userId = c.get('user').id
    const countRow = await c.env.DB.prepare(
      'SELECT COUNT(*) AS n FROM api_key WHERE user_id = ? AND deleted_at IS NULL',
    ).bind(userId).first<{ n: number }>()
    if (asNumber(countRow?.n) >= 20)
      return errorMsg(c, 'API Key 数量已达上限，请先吊销不用的')
    const plain = generateApiKey()
    const stamp = nowIso()
    const inserted = await c.env.DB.prepare(
      'INSERT INTO api_key (created_at, updated_at, user_id, name, key_hash, key_prefix, scope) VALUES (?, ?, ?, ?, ?, ?, ?)',
    ).bind(stamp, stamp, userId, name, await hashApiKey(plain), plain.slice(0, 12), scope).run()
    return ok(c, {
      id: asNumber(inserted.meta?.last_row_id),
      name,
      scope,
      keyPrefix: plain.slice(0, 12),
      apiKey: plain,
    })
  })

  app.post('/api/panel/apiKeys/delete', requireLogin, async (c) => {
    const body = await readJson(c)
    if (!body || !asNumber(body.id))
      return errorParam(c, 'id required')
    await ensureApiKeyTable(c.env)
    const res = await c.env.DB.prepare(
      'UPDATE api_key SET deleted_at = ? WHERE id = ? AND user_id = ? AND deleted_at IS NULL',
    ).bind(nowIso(), asNumber(body.id), c.get('user').id).run()
    if ((res.meta?.changes ?? 0) === 0)
      return errorCode(c, 1202, 'not found')
    return ok(c)
  })

  app.get('/api/open/manifest', requireLogin, async (c) => {
    return ok(c, {
      name: 'Pi-Panel Open API',
      version: 1,
      auth: {
        header: 'X-Api-Key: xpk_...',
        alternative: 'Authorization: Bearer xpk_...',
        scopes: ['read', 'write'],
      },
      endpoints: [
        { method: 'POST', path: '/api/panel/itemIconGroup/getList', scope: 'read', desc: '分组列表' },
        { method: 'POST', path: '/api/panel/itemIcon/getListWithGroups', scope: 'read', desc: '全部分组与站点' },
        { method: 'POST', path: '/api/panel/itemIcon/getListByGroupId', scope: 'read', desc: '按分组查站点' },
        { method: 'POST', path: '/api/panel/itemIcon/edit', scope: 'write', desc: '新增/修改站点（id 为 0 新增）' },
        { method: 'POST', path: '/api/panel/itemIcon/deletes', scope: 'write', desc: '批量删除站点' },
        { method: 'POST', path: '/api/panel/itemIcon/moveBatch', scope: 'write', desc: '批量移动站点到分组' },
        { method: 'POST', path: '/api/panel/itemIcon/batchScale', scope: 'write', desc: '全站图标大小统一设置' },
        { method: 'POST', path: '/api/panel/itemIcon/addMultiple', scope: 'write', desc: '批量新增站点' },
        { method: 'POST', path: '/api/panel/itemIconGroup/edit', scope: 'write', desc: '新增/修改分组' },
        { method: 'POST', path: '/api/panel/itemIconGroup/deletes', scope: 'write', desc: '删除分组' },
        { method: 'POST', path: '/api/panel/item/classify', scope: 'write', desc: 'AI 归类：网址 -> 分组/站名/描述' },
        { method: 'POST', path: '/api/panel/item/generateDescription', scope: 'write', desc: 'AI 生成站点描述' },
      ],
    })
  })

  // 多选批量移动
  app.post('/api/panel/itemIcon/moveBatch', requireLogin, async (c) => {
    const body = await readJson(c)
    if (!body)
      return errorParam(c, 'invalid JSON')
    const ids = (Array.isArray(body.ids) ? body.ids : []).map(asNumber).filter(id => id > 0)
    const groupId = asNumber(body.itemIconGroupId)
    if (ids.length === 0 || !groupId)
      return errorParam(c, 'ids and itemIconGroupId required')
    const userId = c.get('user').id
    if (!await ownedGroup(c.env, userId, groupId))
      return errorCode(c, 1202, 'not found')
    const marks = ids.map(() => '?').join(', ')
    const res = await c.env.DB.prepare(
      `UPDATE item_icon SET item_icon_group_id = ?, updated_at = ? WHERE user_id = ? AND deleted_at IS NULL AND id IN (${marks})`,
    ).bind(groupId, nowIso(), userId, ...ids).run()
    return ok(c, { moved: res.meta?.changes ?? 0 })
  })

  // 图标大小全站统一：全部现有图标一起改（新建站点由 defaultIconScale 套用同一值）
  app.post('/api/panel/itemIcon/batchScale', requireLogin, async (c) => {
    const body = await readJson(c)
    if (!body)
      return errorParam(c, 'invalid JSON')
    let scale = Math.round(asNumber(body.scale))
    if (!Number.isFinite(scale))
      scale = 0
    scale = Math.max(-20, Math.min(20, scale))
    const userId = c.get('user').id
    const rows = await c.env.DB.prepare(
      'SELECT id, icon_json FROM item_icon WHERE user_id = ? AND deleted_at IS NULL',
    ).bind(userId).all<{ id: number, icon_json: string }>()
    let updated = 0
    const stmts = []
    for (const row of rows.results ?? []) {
      let icon: Record<string, unknown> = {}
      try {
        icon = row.icon_json ? JSON.parse(String(row.icon_json)) : {}
      }
      catch {
        icon = {}
      }
      if (asNumber(icon.scale) === scale)
        continue
      icon.scale = scale
      stmts.push(c.env.DB.prepare(
        'UPDATE item_icon SET icon_json = ?, updated_at = ? WHERE id = ? AND user_id = ?',
      ).bind(JSON.stringify(icon), nowIso(), row.id, userId))
      updated++
    }
    if (stmts.length > 0)
      await c.env.DB.batch(stmts)
    return ok(c, { updated, scale })
  })

  // AI 归类：网址 -> 建议分组/站名/描述（复用面板 AI 配置）
  app.post('/api/panel/item/classify', requireLogin, async (c) => {
    const body = await readJson(c)
    if (!body)
      return errorParam(c, 'invalid JSON')
    let url = String(body.url ?? '').trim()
    if (!url)
      return errorParam(c, '网址不能为空')
    if (!url.startsWith('http://') && !url.startsWith('https://'))
      url = `https://${url}`
    const userId = c.get('user').id
    const groupRows = await c.env.DB.prepare(
      'SELECT id, title FROM item_icon_group WHERE user_id = ? AND deleted_at IS NULL ORDER BY sort ASC, id ASC',
    ).bind(userId).all<{ id: number, title: string }>()
    const groups = (groupRows.results ?? []).map(r => ({ id: asNumber(r.id), title: String(r.title ?? '') }))
    const hints = await fetchPageHints(url)
    if (!hints.title)
      hints.title = String(body.title ?? '').trim()
    if (!hints.desc)
      hints.desc = String(body.description ?? '').trim()
    // 每组带已有站点名作样本，按功能接近程度判断，避免塞进通用组
    const sampleRows = await c.env.DB.prepare(
      'SELECT item_icon_group_id AS gid, title FROM item_icon WHERE user_id = ? AND deleted_at IS NULL ORDER BY sort ASC, id ASC',
    ).bind(userId).all<{ gid: number, title: string }>()
    const samples = new Map<number, string[]>()
    for (const r of sampleRows.results ?? []) {
      const arr = samples.get(asNumber(r.gid)) ?? []
      if (arr.length < 10)
        arr.push(String(r.title ?? ''))
      samples.set(asNumber(r.gid), arr)
    }
    const groupLines = groups.map((g) => {
      const arr = samples.get(g.id) ?? []
      return `- id=${g.id} 名称=${g.title}` + (arr.length ? `（已有站点：${arr.join('、')}）` : '')
    }).join('\n')
    const prompt = `你是导航站的归类助手。根据网址信息，从现有分组里选最合适的一个，并给出站名和一句描述。
判断规则：
1. 先看这个站点的核心功能，再对照每组已有站点样本，选功能最接近的一组。
2. 「网络工具」「常用工具」这类通用组是最后选择：只有当没有任何功能明确的分组适合时才选它。AI 对话、AI 绘图等人工智能站点应进人工智能相关分组，不要进网络工具。
3. 站名和页面标题是最强信号，网址域名次之。
只输出一个 JSON 对象，不要解释、不要代码块，格式：
{"groupId": 数字, "groupTitle": "分组名", "title": "站名", "description": "15到20字的完整中文描述，不要半截话"}
网址：${url}
页面标题：${hints.title}
页面描述：${hints.desc}
现有分组：
${groupLines}`
    const config = await getAIConfig(c.env, userId)
    try {
      let result = null
      for (let attempt = 0; attempt < 2 && !result; attempt++) {
        const p = attempt === 0 ? prompt : prompt + '\n注意：上次输出无法解析。这次只输出一行 JSON，不要任何解释、不要代码块、不要换行。'
        const raw = await callAI(config, p, 800)
        result = parseClassifyResult(raw, groups)
      }
      if (!result)
        return errorMsg(c, 'AI 归类结果无法解析，请重试')
      if (!result.title)
        result.title = hints.title
      if (!result.description && hints.desc)
        result.description = normalizeDescription(hints.desc)
      return ok(c, result)
    }
    catch (error) {
      return errorMsg(c, error instanceof Error ? error.message : 'AI 归类失败')
    }
  })
}
