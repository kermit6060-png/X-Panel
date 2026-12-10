import type { SavedAuthAccount } from './pool'
import { sanitizeAccountPool } from './pool'
import type { VisitMode } from '@/enums/auth'
import { ss } from '@/utils/storage'

const LOCAL_NAME = 'AUTH_TOKEN'
const ACCOUNT_POOL_NAME = 'AUTH_ACCOUNT_POOL'
const ACCOUNT_META_NAME = 'AUTH_ACCOUNT_META'

export const AUTH_STORAGE_KEYS = {
  token: LOCAL_NAME,
  pool: ACCOUNT_POOL_NAME,
  meta: ACCOUNT_META_NAME,
} as const

export const AUTH_ACTIVE_SESSION_CHANGED_EVENT = 'sp-auth-active-session-changed'

export type { SavedAuthAccount }

export interface ActiveAuthStorage {
  token: string | null
  userInfo: User.Info | null
  visitMode: VisitMode
}

export interface AuthFeatureMeta {
  multiAccountSwitch: boolean
  publicVisitEnabled: boolean
}

export function setStorage(state: ActiveAuthStorage) {
  return ss.set(LOCAL_NAME, {
    token: state.token,
    userInfo: state.userInfo,
    visitMode: state.visitMode,
  })
}

export function getStorage(): ActiveAuthStorage | null {
  return ss.get(LOCAL_NAME)
}

export function removeToken() {
  return ss.remove(LOCAL_NAME)
}

export function getAccountPool(): SavedAuthAccount[] {
  return sanitizeAccountPool(ss.get(ACCOUNT_POOL_NAME))
}

export function setAccountPool(accounts: SavedAuthAccount[]) {
  if (!accounts || accounts.length === 0) {
    ss.remove(ACCOUNT_POOL_NAME)
    return
  }
  ss.set(ACCOUNT_POOL_NAME, accounts)
}

export function getAuthFeatureMeta(): AuthFeatureMeta {
  const raw = ss.get(ACCOUNT_META_NAME)
  if (!raw || typeof raw !== 'object') {
    return {
      multiAccountSwitch: false,
      publicVisitEnabled: false,
    }
  }
  return {
    multiAccountSwitch: Boolean(raw.multiAccountSwitch),
    publicVisitEnabled: Boolean(raw.publicVisitEnabled),
  }
}

export function setAuthFeatureMeta(meta: AuthFeatureMeta) {
  ss.set(ACCOUNT_META_NAME, {
    multiAccountSwitch: Boolean(meta.multiAccountSwitch),
    publicVisitEnabled: Boolean(meta.publicVisitEnabled),
  })
}
