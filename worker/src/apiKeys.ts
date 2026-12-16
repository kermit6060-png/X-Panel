import type { Context } from 'hono'
import type { AppVariables, Env } from './env'
import { errorCode } from './http'
import { findUserById } from './users'

// 个人 API Key（π-Panel）：外部智能体/脚本用 X-Api-Key 或 Authorization: Bearer xpk_... 调用。
// 白名单权限：只放行书签与分组读写，账号/系统/备份/钥匙管理一律不给。明文只显示一次，库里只存哈希。

export const API_KEY_PREFIX = 'xpk_'

const READ_PATHS = new Set([
  '/api/panel/itemIcon/getListWithGroups',
  '/api/panel/itemIcon/getListByGroupId',
  '/api/panel/itemIconGroup/getList',
  '/api/open/manifest',
])

const WRITE_PATHS = new Set([
  '/api/panel/itemIcon/edit',
  '/api/panel/itemIcon/deletes',
  '/api/panel/itemIcon/moveBatch',
  '/api/panel/itemIcon/batchScale',
  '/api/panel/itemIcon/addMultiple',
  '/api/panel/itemIcon/saveSort',
  '/api/panel/itemIcon/saveSortBatch',
  '/api/panel/itemIconGroup/edit',
  '/api/panel/itemIconGroup/deletes',
  '/api/panel/itemIconGroup/saveSort',
  '/api/panel/item/generateDescription',
  '/api/panel/item/classify',
])

export interface ApiKeyRow {
  id: number
  user_id: number
  name: string
  key_hash: string
  key_prefix: string
  scope: string
  last_used_at: string | null
  created_at: string
  updated_at: string
}

let tableReady: Promise<void> | null = null

export function ensureApiKeyTable(env: Env): Promise<void> {
  if (!tableReady) {
    tableReady = env.DB.prepare(
      `CREATE TABLE IF NOT EXISTS api_key (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        created_at TEXT,
        updated_at TEXT,
        deleted_at TEXT,
        user_id INTEGER NOT NULL,
        name TEXT,
        key_hash TEXT UNIQUE,
        key_prefix TEXT,
        scope TEXT,
        last_used_at TEXT
      )`,
    ).run().then(() => undefined).catch((err) => {
      tableReady = null
      throw err
    })
  }
  return tableReady
}

export async function hashApiKey(plain: string): Promise<string> {
  const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(plain.trim()))
  return [...new Uint8Array(digest)].map(b => b.toString(16).padStart(2, '0')).join('')
}

export function generateApiKey(): string {
  const bytes = new Uint8Array(32)
  crypto.getRandomValues(bytes)
  let binary = ''
  for (const b of bytes)
    binary += String.fromCharCode(b)
  const b64 = btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
  return API_KEY_PREFIX + b64
}

export function isApiKeyFormat(plain: string): boolean {
  const v = plain.trim()
  return v.startsWith(API_KEY_PREFIX) && v.length >= API_KEY_PREFIX.length + 32
}

function extractApiKey(c: Context<{ Bindings: Env, Variables: AppVariables }>): string {
  const header = c.req.header('X-Api-Key')?.trim() ?? ''
  if (header)
    return header
  const auth = c.req.header('Authorization')?.trim() ?? ''
  if (/^bearer\s+/i.test(auth)) {
    const v = auth.replace(/^bearer\s+/i, '').trim()
    if (isApiKeyFormat(v))
      return v
  }
  return ''
}

// 带钥匙时处理并返回 'ok'（已设置 user）或错误 Response；没带钥匙返回 null 交回登录流程。
export async function tryApiKeyAuth(
  c: Context<{ Bindings: Env, Variables: AppVariables }>,
): Promise<'ok' | Response | null> {
  const plain = extractApiKey(c)
  if (!plain)
    return null
  if (!isApiKeyFormat(plain))
    return errorCode(c, 1001, 'invalid api key')
  await ensureApiKeyTable(c.env)
  const key = await c.env.DB.prepare(
    'SELECT * FROM api_key WHERE key_hash = ? AND deleted_at IS NULL LIMIT 1',
  ).bind(await hashApiKey(plain)).first<ApiKeyRow>()
  if (!key)
    return errorCode(c, 1001, 'invalid api key')

  const path = new URL(c.req.url).pathname
  const isRead = READ_PATHS.has(path)
  const isWrite = WRITE_PATHS.has(path)
  if (!isRead && !isWrite)
    return errorCode(c, 1005, 'api key not allowed for this endpoint')
  if (isWrite && key.scope !== 'write')
    return errorCode(c, 1005, 'api key scope is read-only')

  const user = await findUserById(c.env.DB, key.user_id)
  if (!user || user.status !== 1)
    return errorCode(c, 1004, 'api key owner disabled')
  c.set('user', { ...user, password: '', token: '' })
  c.set('visitMode', 0)
  c.set('apiKeyId', key.id)
  c.set('apiKeyScope', key.scope)

  const now = Date.now()
  if (!key.last_used_at || now - Date.parse(key.last_used_at) > 60_000) {
    await c.env.DB.prepare('UPDATE api_key SET last_used_at = ? WHERE id = ?')
      .bind(new Date(now).toISOString(), key.id).run()
  }
  return 'ok'
}
