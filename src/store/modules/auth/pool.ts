export interface AuthAccountUserInfo {
  id?: number
  name?: string
  createTime?: string
  username?: string
  password?: string
  headImage?: string
  status?: number
  role?: number
  mail?: string
  token?: string
  isAdmin?: number
}

export interface SavedAuthAccount {
  key: string
  token: string
  userInfo: AuthAccountUserInfo
  updatedAt: number
}

export type RemoveAccountNextAction = 'stay' | 'switched' | 'public' | 'login'

export interface RemoveAccountResult {
  removed: SavedAuthAccount | null
  wasActive: boolean
  nextAction: RemoveAccountNextAction
  nextAccount: SavedAuthAccount | null
}

export interface RemoveAccountTransition {
  accounts: SavedAuthAccount[]
  nextToken: string | null
  nextUserInfo: AuthAccountUserInfo | null
  result: RemoveAccountResult
}

export interface UpsertAccountTransition {
  accounts: SavedAuthAccount[]
  token: string
  userInfo: AuthAccountUserInfo
  replacedToken: string | null
}

export interface AuthErrorDecisionInput {
  code: number
  url?: string
  requestToken: string | null
  activeToken: string | null
  hasExplicitToken: boolean
  multiAccountSwitch: boolean
}

export type AuthErrorDecision
  = | { kind: 'stale-cleanup'; removeToken: string | null; silent: true }
    | { kind: 'handle-active-expired'; code: 1001 | 1004; silent: false }
    | { kind: 'redirect-login'; silent: false }
    | { kind: 'ignore'; silent: true }
    | { kind: 'passthrough'; silent: false }

export function sanitizeAccountUserInfo(userInfo?: AuthAccountUserInfo | null): AuthAccountUserInfo {
  if (!userInfo || typeof userInfo !== 'object')
    return {}
  const clean: AuthAccountUserInfo = { ...userInfo }
  delete clean.token
  delete clean.password
  return clean
}

export function buildAccountKey(userInfo?: AuthAccountUserInfo | null, fallbackToken?: string): string {
  const id = Number(userInfo?.id ?? 0)
  if (Number.isFinite(id) && id > 0)
    return `id:${id}`
  const username = (userInfo?.username || '').trim().toLowerCase()
  if (username)
    return `u:${username}`
  const tok = (fallbackToken || '').trim()
  if (tok)
    return `t:${tok.slice(0, 16)}`
  return ''
}

export function isSameAccountIdentity(a?: AuthAccountUserInfo | null, b?: AuthAccountUserInfo | null): boolean {
  if (!a || !b)
    return false
  const idA = Number(a.id ?? 0)
  const idB = Number(b.id ?? 0)
  if (idA > 0 && idB > 0)
    return idA === idB
  const uA = (a.username || '').trim().toLowerCase()
  const uB = (b.username || '').trim().toLowerCase()
  if (uA && uB)
    return uA === uB
  return false
}

export function sanitizeAccountPool(raw: unknown, now = Date.now()): SavedAuthAccount[] {
  if (!Array.isArray(raw))
    return []
  const cleaned: SavedAuthAccount[] = []
  const seenTokens = new Set<string>()
  for (const item of raw) {
    if (!item || typeof item !== 'object')
      continue
    const rec = item as Partial<SavedAuthAccount>
    const token = typeof rec.token === 'string' ? rec.token.trim() : ''
    if (!token || seenTokens.has(token))
      continue
    const userInfo = sanitizeAccountUserInfo(rec.userInfo)
    const key = typeof rec.key === 'string' && rec.key.trim()
      ? rec.key.trim()
      : buildAccountKey(userInfo, token)
    if (!key)
      continue
    if (cleaned.some(existing => existing.key === key || isSameAccountIdentity(existing.userInfo, userInfo)))
      continue
    seenTokens.add(token)
    cleaned.push({
      key,
      token,
      userInfo,
      updatedAt: typeof rec.updatedAt === 'number' && Number.isFinite(rec.updatedAt) ? rec.updatedAt : now,
    })
  }
  return cleaned
}

export function migrateActiveIntoPool(
  pool: SavedAuthAccount[],
  activeToken: string | null,
  activeUserInfo: AuthAccountUserInfo | null,
  now = Date.now(),
): { accounts: SavedAuthAccount[]; changed: boolean } {
  const cleanToken = (activeToken || '').trim()
  if (!cleanToken || !activeUserInfo)
    return { accounts: pool, changed: false }

  const cleanUser = sanitizeAccountUserInfo(activeUserInfo)
  if (pool.some(acc => acc.token === cleanToken))
    return { accounts: pool, changed: false }

  const key = buildAccountKey(cleanUser, cleanToken)
  if (!key)
    return { accounts: pool, changed: false }

  // 若池内残留同身份旧 token，原地刷新为当前激活 token 并去重自愈
  const sameIdentityIdx = pool.findIndex(acc => acc.key === key || isSameAccountIdentity(acc.userInfo, cleanUser))
  const nextEntry: SavedAuthAccount = {
    key,
    token: cleanToken,
    userInfo: cleanUser,
    updatedAt: now,
  }
  if (sameIdentityIdx >= 0) {
    const nextAccounts: SavedAuthAccount[] = []
    for (let i = 0; i < pool.length; i++) {
      if (i === sameIdentityIdx)
        nextAccounts.push(nextEntry)
      else if (pool[i].key !== key && !isSameAccountIdentity(pool[i].userInfo, cleanUser))
        nextAccounts.push(pool[i])
    }
    return { accounts: nextAccounts, changed: true }
  }

  return {
    accounts: [nextEntry, ...pool],
    changed: true,
  }
}

export function resolveCurrentAccount(
  accounts: SavedAuthAccount[],
  token: string | null,
  userInfo: AuthAccountUserInfo | null,
  fallbackUpdatedAt = 0,
): SavedAuthAccount | null {
  const cleanToken = (token || '').trim()
  if (!cleanToken)
    return null
  const matched = accounts.find(acc => acc.token === cleanToken)
  if (matched)
    return matched
  const cleanUser = sanitizeAccountUserInfo(userInfo)
  const key = buildAccountKey(cleanUser, cleanToken)
  if (!key)
    return null
  return {
    key,
    token: cleanToken,
    userInfo: cleanUser,
    updatedAt: fallbackUpdatedAt,
  }
}

export function upsertAccountInPool(params: {
  pool: SavedAuthAccount[]
  currentToken: string | null
  currentUserInfo: AuthAccountUserInfo | null
  token: string
  userInfo: AuthAccountUserInfo
  multiAccountSwitch: boolean
  now?: number
}): UpsertAccountTransition {
  const now = params.now ?? Date.now()
  const cleanToken = (params.token || '').trim()
  const cleanUser = sanitizeAccountUserInfo(params.userInfo)
  const key = buildAccountKey(cleanUser, cleanToken)
  let replacedToken: string | null = null
  let nextAccounts: SavedAuthAccount[]

  if (!params.multiAccountSwitch) {
    const prevToken = params.currentToken && params.currentToken !== cleanToken ? params.currentToken : null
    if (prevToken && isSameAccountIdentity(params.currentUserInfo, cleanUser))
      replacedToken = prevToken
    nextAccounts = key && cleanToken
      ? [{ key, token: cleanToken, userInfo: cleanUser, updatedAt: now }]
      : []
  }
  else if (key && cleanToken) {
    const isMatch = (acc: SavedAuthAccount) =>
      acc.key === key || acc.token === cleanToken || isSameAccountIdentity(acc.userInfo, cleanUser)
    const idx = params.pool.findIndex(isMatch)
    const nextEntry: SavedAuthAccount = {
      key,
      token: cleanToken,
      userInfo: cleanUser,
      updatedAt: now,
    }
    if (idx >= 0) {
      const prev = params.pool[idx]
      if (prev.token && prev.token !== cleanToken)
        replacedToken = prev.token
      nextAccounts = []
      for (let i = 0; i < params.pool.length; i++) {
        if (i === idx) {
          nextAccounts.push(nextEntry)
        }
        else if (!isMatch(params.pool[i])) {
          nextAccounts.push(params.pool[i])
        }
        else if (!replacedToken && params.pool[i].token && params.pool[i].token !== cleanToken) {
          replacedToken = params.pool[i].token
        }
      }
    }
    else {
      nextAccounts = [...params.pool, nextEntry]
    }
  }
  else {
    nextAccounts = [...params.pool]
  }

  return {
    accounts: nextAccounts,
    token: cleanToken,
    userInfo: cleanUser,
    replacedToken,
  }
}

export function syncUserInPool(params: {
  pool: SavedAuthAccount[]
  token: string | null
  userInfo: AuthAccountUserInfo
  now?: number
}): SavedAuthAccount[] {
  const now = params.now ?? Date.now()
  const cleanToken = (params.token || '').trim()
  if (!cleanToken)
    return params.pool
  const cleanUser = sanitizeAccountUserInfo(params.userInfo)
  const nextKey = buildAccountKey(cleanUser, cleanToken)
  const isMatch = (acc: SavedAuthAccount) =>
    acc.token === cleanToken || (nextKey !== '' && acc.key === nextKey) || isSameAccountIdentity(acc.userInfo, cleanUser)

  const idx = params.pool.findIndex(isMatch)
  const entry: SavedAuthAccount = {
    key: nextKey || params.pool[idx]?.key || `t:${cleanToken.slice(0, 16)}`,
    token: cleanToken,
    userInfo: cleanUser,
    updatedAt: now,
  }

  if (idx >= 0) {
    const nextAccounts: SavedAuthAccount[] = []
    for (let i = 0; i < params.pool.length; i++) {
      if (i === idx)
        nextAccounts.push(entry)
      else if (!isMatch(params.pool[i]))
        nextAccounts.push(params.pool[i])
    }
    return nextAccounts
  }

  if (entry.key)
    return [...params.pool, entry]

  return params.pool
}

/** 仅原地更新池中已存在的指定 token 对应账号资料，绝不复活已被移除的账号 */
export function updateExistingAccountUserInPool(params: {
  pool: SavedAuthAccount[]
  token: string
  userInfo: AuthAccountUserInfo
  now?: number
}): { accounts: SavedAuthAccount[]; changed: boolean } {
  const cleanToken = (params.token || '').trim()
  if (!cleanToken)
    return { accounts: params.pool, changed: false }
  const idx = params.pool.findIndex(acc => acc.token === cleanToken)
  if (idx < 0)
    return { accounts: params.pool, changed: false }

  const prev = params.pool[idx]
  const cleanUser = sanitizeAccountUserInfo(params.userInfo)
  const nextKey = buildAccountKey(cleanUser, cleanToken) || prev.key
  const sameData = prev.key === nextKey
    && prev.userInfo?.id === cleanUser.id
    && prev.userInfo?.username === cleanUser.username
    && prev.userInfo?.name === cleanUser.name
    && prev.userInfo?.role === cleanUser.role
    && prev.userInfo?.headImage === cleanUser.headImage
    && prev.userInfo?.status === cleanUser.status
  if (sameData)
    return { accounts: params.pool, changed: false }

  const updatedEntry: SavedAuthAccount = {
    key: nextKey,
    token: cleanToken,
    userInfo: cleanUser,
    updatedAt: params.now ?? Date.now(),
  }
  const nextAccounts: SavedAuthAccount[] = []
  for (let i = 0; i < params.pool.length; i++) {
    if (i === idx)
      nextAccounts.push(updatedEntry)
    else if (params.pool[i].key !== nextKey && !isSameAccountIdentity(params.pool[i].userInfo, cleanUser))
      nextAccounts.push(params.pool[i])
  }
  return { accounts: nextAccounts, changed: true }
}

export function removeAccountFromPool(params: {
  pool: SavedAuthAccount[]
  activeToken: string | null
  activeUserInfo: AuthAccountUserInfo | null
  accountKey: string
  multiAccountSwitch: boolean
  publicVisitEnabled: boolean
  now?: number
}): RemoveAccountTransition {
  const now = params.now ?? Date.now()
  const cleanKey = (params.accountKey || '').trim()
  const cleanActiveToken = (params.activeToken || '').trim() || null

  const idx = cleanKey ? params.pool.findIndex(acc => acc.key === cleanKey) : -1
  const target = idx >= 0 ? params.pool[idx] : null
  const activeKey = cleanActiveToken ? buildAccountKey(params.activeUserInfo, cleanActiveToken) : ''
  const activeTokenKey = cleanActiveToken ? buildAccountKey(null, cleanActiveToken) : ''

  const wasActive = Boolean(
    (target && cleanActiveToken && target.token === cleanActiveToken)
    || (!target && cleanActiveToken && cleanKey && (activeKey === cleanKey || activeTokenKey === cleanKey)),
  )

  // 未命中任何账号且非当前激活账号：严格无副作用早退，禁止误删当前激活账号
  if (!target && !wasActive) {
    return {
      accounts: params.pool,
      nextToken: cleanActiveToken,
      nextUserInfo: params.activeUserInfo,
      result: {
        removed: null,
        wasActive: false,
        nextAction: 'stay',
        nextAccount: null,
      },
    }
  }

  const removed: SavedAuthAccount | null = target || (
    wasActive && cleanActiveToken
      ? {
        key: cleanKey,
        token: cleanActiveToken,
        userInfo: sanitizeAccountUserInfo(params.activeUserInfo),
        updatedAt: now,
      }
      : null
  )

  const remaining = idx >= 0
    ? params.pool.filter((_, i) => i !== idx)
    : params.pool.filter(acc => acc.token !== cleanActiveToken)

  if (!wasActive) {
    return {
      accounts: remaining,
      nextToken: cleanActiveToken,
      nextUserInfo: params.activeUserInfo,
      result: {
        removed,
        wasActive: false,
        nextAction: 'stay',
        nextAccount: null,
      },
    }
  }

  if (params.multiAccountSwitch && remaining.length > 0) {
    const nextIdx = idx >= 0 && idx < remaining.length ? idx : 0
    const nextAccount = remaining[nextIdx]
    return {
      accounts: remaining,
      nextToken: nextAccount.token,
      nextUserInfo: { ...nextAccount.userInfo },
      result: {
        removed,
        wasActive: true,
        nextAction: 'switched',
        nextAccount,
      },
    }
  }

  return {
    accounts: remaining,
    nextToken: null,
    nextUserInfo: null,
    result: {
      removed,
      wasActive: true,
      nextAction: params.publicVisitEnabled ? 'public' : 'login',
      nextAccount: null,
    },
  }
}

export function removeAccountByTokenFromPool(params: {
  pool: SavedAuthAccount[]
  activeToken: string | null
  activeUserInfo: AuthAccountUserInfo | null
  token: string
  multiAccountSwitch: boolean
  publicVisitEnabled: boolean
  now?: number
}): RemoveAccountTransition {
  const now = params.now ?? Date.now()
  const cleanToken = (params.token || '').trim()
  const cleanActiveToken = (params.activeToken || '').trim() || null
  if (!cleanToken) {
    return {
      accounts: params.pool,
      nextToken: cleanActiveToken,
      nextUserInfo: params.activeUserInfo,
      result: {
        removed: null,
        wasActive: false,
        nextAction: 'stay',
        nextAccount: null,
      },
    }
  }

  // 直接按 token 精准定位，不绕道 accountKey，避免池内存在同身份旧 token 时误判 wasActive
  const idx = params.pool.findIndex(acc => acc.token === cleanToken)
  const target = idx >= 0 ? params.pool[idx] : null
  const wasActive = Boolean(cleanActiveToken && cleanToken === cleanActiveToken)

  if (!target && !wasActive) {
    return {
      accounts: params.pool,
      nextToken: cleanActiveToken,
      nextUserInfo: params.activeUserInfo,
      result: {
        removed: null,
        wasActive: false,
        nextAction: 'stay',
        nextAccount: null,
      },
    }
  }

  const removed: SavedAuthAccount = target || {
    key: buildAccountKey(params.activeUserInfo, cleanToken),
    token: cleanToken,
    userInfo: sanitizeAccountUserInfo(params.activeUserInfo),
    updatedAt: now,
  }

  const remaining = idx >= 0
    ? params.pool.filter((_, i) => i !== idx)
    : [...params.pool]

  if (!wasActive) {
    return {
      accounts: remaining,
      nextToken: cleanActiveToken,
      nextUserInfo: params.activeUserInfo,
      result: {
        removed,
        wasActive: false,
        nextAction: 'stay',
        nextAccount: null,
      },
    }
  }

  if (params.multiAccountSwitch && remaining.length > 0) {
    const nextIdx = idx >= 0 && idx < remaining.length ? idx : 0
    const nextAccount = remaining[nextIdx]
    return {
      accounts: remaining,
      nextToken: nextAccount.token,
      nextUserInfo: { ...nextAccount.userInfo },
      result: {
        removed,
        wasActive: true,
        nextAction: 'switched',
        nextAccount,
      },
    }
  }

  return {
    accounts: remaining,
    nextToken: null,
    nextUserInfo: null,
    result: {
      removed,
      wasActive: true,
      nextAction: params.publicVisitEnabled ? 'public' : 'login',
      nextAccount: null,
    },
  }
}

/** 按服务端账号身份（优先 id，缺失 id 时兜底 username）从本地账号池移除已删除账号 */
export function removeAccountByIdentityFromPool(params: {
  pool: SavedAuthAccount[]
  activeToken: string | null
  activeUserInfo: AuthAccountUserInfo | null
  identity: { id?: number; username?: string }
  multiAccountSwitch: boolean
  publicVisitEnabled: boolean
  now?: number
}): RemoveAccountTransition {
  const now = params.now ?? Date.now()
  const targetId = Number(params.identity?.id ?? 0)
  const hasValidId = Number.isFinite(targetId) && targetId > 0
  const targetUsername = (params.identity?.username || '').trim().toLowerCase()
  const cleanActiveToken = (params.activeToken || '').trim() || null

  if (!hasValidId && !targetUsername) {
    return {
      accounts: params.pool,
      nextToken: cleanActiveToken,
      nextUserInfo: params.activeUserInfo,
      result: {
        removed: null,
        wasActive: false,
        nextAction: 'stay',
        nextAccount: null,
      },
    }
  }

  const matchesIdentity = (key: string, userInfo?: AuthAccountUserInfo | null): boolean => {
    const accId = Number(userInfo?.id ?? 0)
    const hasAccId = Number.isFinite(accId) && accId > 0
    if (hasValidId) {
      if (key === `id:${targetId}` || (hasAccId && accId === targetId))
        return true
      // 若池中条目缺失 id（早期/占位记录），再用 username 兜底匹配，避免误删同名新建账号
      if (!hasAccId && targetUsername) {
        const accUser = (userInfo?.username || '').trim().toLowerCase()
        if (key === `u:${targetUsername}` || (accUser !== '' && accUser === targetUsername))
          return true
      }
      return false
    }
    const accUser = (userInfo?.username || '').trim().toLowerCase()
    return key === `u:${targetUsername}` || (accUser !== '' && accUser === targetUsername)
  }

  const matchedIndices: number[] = []
  for (let i = 0; i < params.pool.length; i++) {
    if (matchesIdentity(params.pool[i].key, params.pool[i].userInfo))
      matchedIndices.push(i)
  }

  const firstIdx = matchedIndices.length > 0 ? matchedIndices[0] : -1
  const activeKey = cleanActiveToken ? buildAccountKey(params.activeUserInfo, cleanActiveToken) : ''
  const matchedActiveEntry = matchedIndices.some(i => Boolean(cleanActiveToken && params.pool[i].token === cleanActiveToken))
  const wasActive = Boolean(
    matchedActiveEntry
    || (cleanActiveToken && matchesIdentity(activeKey, params.activeUserInfo)),
  )

  if (matchedIndices.length === 0 && !wasActive) {
    return {
      accounts: params.pool,
      nextToken: cleanActiveToken,
      nextUserInfo: params.activeUserInfo,
      result: {
        removed: null,
        wasActive: false,
        nextAction: 'stay',
        nextAccount: null,
      },
    }
  }

  const removedIndexSet = new Set(matchedIndices)
  const removed: SavedAuthAccount | null = (firstIdx >= 0 ? params.pool[firstIdx] : null) || (
    wasActive && cleanActiveToken
      ? {
        key: activeKey || (hasValidId ? `id:${targetId}` : `u:${targetUsername}`),
        token: cleanActiveToken,
        userInfo: sanitizeAccountUserInfo(params.activeUserInfo),
        updatedAt: now,
      }
      : null
  )

  const remaining = params.pool.filter((acc, i) =>
    !removedIndexSet.has(i) && !(wasActive && cleanActiveToken && acc.token === cleanActiveToken),
  )

  if (!wasActive) {
    return {
      accounts: remaining,
      nextToken: cleanActiveToken,
      nextUserInfo: params.activeUserInfo,
      result: {
        removed,
        wasActive: false,
        nextAction: 'stay',
        nextAccount: null,
      },
    }
  }

  if (params.multiAccountSwitch && remaining.length > 0) {
    const nextIdx = firstIdx >= 0 && firstIdx < remaining.length ? firstIdx : 0
    const nextAccount = remaining[nextIdx]
    return {
      accounts: remaining,
      nextToken: nextAccount.token,
      nextUserInfo: { ...nextAccount.userInfo },
      result: {
        removed,
        wasActive: true,
        nextAction: 'switched',
        nextAccount,
      },
    }
  }

  return {
    accounts: remaining,
    nextToken: null,
    nextUserInfo: null,
    result: {
      removed,
      wasActive: true,
      nextAction: params.publicVisitEnabled ? 'public' : 'login',
      nextAccount: null,
    },
  }
}

export interface PoolMutationWritePlan {
  writePool: boolean
  writeActive: boolean
  shouldSyncFromDisk: boolean
}

export function resolvePoolMutationWritePlan(params: {
  memoryActiveToken: string | null
  diskActiveToken: string | null
  wasActive: boolean
  hasRemoved: boolean
}): PoolMutationWritePlan {
  const memTok = (params.memoryActiveToken || '').trim() || null
  const diskTok = (params.diskActiveToken || '').trim() || null
  const diskChanged = memTok !== diskTok

  if (!params.hasRemoved && !params.wasActive) {
    return {
      writePool: false,
      writeActive: false,
      shouldSyncFromDisk: diskChanged,
    }
  }

  if (!params.wasActive) {
    // 仅移除非当前账号时只写账号池，严禁覆写或清除全局 AUTH_TOKEN
    return {
      writePool: true,
      writeActive: false,
      shouldSyncFromDisk: diskChanged,
    }
  }

  return {
    writePool: true,
    writeActive: true,
    shouldSyncFromDisk: false,
  }
}

export function shouldClearDiskActiveToken(
  memoryActiveToken: string | null,
  diskActiveToken: string | null,
): boolean {
  const memTok = (memoryActiveToken || '').trim()
  const diskTok = (diskActiveToken || '').trim()
  return Boolean(diskTok && memTok === diskTok)
}

export function isLoginEndpointUrl(url?: string): boolean {
  if (!url)
    return false
  const pathOnly = url.split('?')[0].split('#')[0].trim().replace(/\/+$/, '')
  return pathOnly === '/login' || pathOnly === 'login' || pathOnly === '/api/login'
}

export function isLogoutEndpointUrl(url?: string): boolean {
  if (!url)
    return false
  const pathOnly = url.split('?')[0].split('#')[0].trim().replace(/\/+$/, '')
  return pathOnly === '/logout' || pathOnly === 'logout' || pathOnly === '/api/logout'
}

export function evaluateAuthErrorAction(input: AuthErrorDecisionInput): AuthErrorDecision {
  const reqTok = (input.requestToken || '').trim()
  const actTok = (input.activeToken || '').trim()
  const isTokenMismatch = reqTok !== actTok
  const isForeignExplicitRequest = Boolean(input.hasExplicitToken && isTokenMismatch)

  // 主动退出端点 /logout 在遇到会话已失效、被停用或未登录时一律静默交由退出流程自行收尾
  if (isLogoutEndpointUrl(input.url) && (input.code === 1000 || input.code === 1001 || input.code === 1004))
    return { kind: 'ignore', silent: true }

  if (input.code === 1001 || input.code === 1004) {
    // 登录接口本身返回 1004（尝试登录被停用账号）或匿名请求收到 1004 时，不可误踢当前已登录会话
    if (input.code === 1004 && (!reqTok || isLoginEndpointUrl(input.url)))
      return { kind: 'passthrough', silent: false }

    if (isTokenMismatch) {
      if (reqTok) {
        return {
          kind: 'stale-cleanup',
          removeToken: input.multiAccountSwitch ? reqTok : null,
          silent: true,
        }
      }
      // 匿名/公开态旧请求在用户已完成登录后返回：直接忽略，绝不误踢新登录账号
      return { kind: 'ignore', silent: true }
    }

    return {
      kind: 'handle-active-expired',
      code: input.code,
      silent: false,
    }
  }

  if (input.code === 1000) {
    if (isTokenMismatch)
      return { kind: 'ignore', silent: true }
    return { kind: 'redirect-login', silent: false }
  }

  if (isForeignExplicitRequest)
    return { kind: 'ignore', silent: true }

  return { kind: 'passthrough', silent: false }
}
