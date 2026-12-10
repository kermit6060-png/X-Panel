import { defineStore } from 'pinia'
import type { RemoveAccountResult, RemoveAccountTransition, SavedAuthAccount } from './pool'
import {
  migrateActiveIntoPool,
  removeAccountByIdentityFromPool,
  removeAccountByTokenFromPool,
  removeAccountFromPool,
  resolveCurrentAccount,
  resolvePoolMutationWritePlan,
  sanitizeAccountUserInfo,
  shouldClearDiskActiveToken,
  syncUserInPool,
  updateExistingAccountUserInPool,
  upsertAccountInPool,
} from './pool'
import {
  AUTH_ACTIVE_SESSION_CHANGED_EVENT,
  AUTH_STORAGE_KEYS,
  getAccountPool,
  getAuthFeatureMeta,
  getStorage,
  removeToken as hRemoveToken,
  setAccountPool,
  setAuthFeatureMeta,
  setStorage,
} from './helper'
import { useUserStore } from '../user'
import { defaultSetting as defaultUserSetting } from '../user/helper'
import { VisitMode } from '@/enums/auth'

export type { RemoveAccountResult, SavedAuthAccount }

export interface AuthState {
  token: string | null
  userInfo: User.Info | null
  visitMode: VisitMode
  accounts: SavedAuthAccount[]
  multiAccountSwitch: boolean
  publicVisitEnabled: boolean
}

function readHydratedState(allowMigrate: boolean): AuthState {
  const stored = getStorage()
  const pool = getAccountPool()
  const meta = getAuthFeatureMeta()

  const activeToken = stored?.token ? String(stored.token).trim() : null
  const activeUserInfo = stored?.userInfo ? { ...stored.userInfo } : null
  const activeVisitMode = activeToken
    ? (stored?.visitMode ?? VisitMode.VISIT_MODE_LOGIN)
    : VisitMode.VISIT_MODE_PUBLIC

  let finalAccounts = pool
  if (allowMigrate) {
    const migrated = migrateActiveIntoPool(pool, activeToken, activeUserInfo)
    finalAccounts = migrated.accounts
    if (migrated.changed)
      setAccountPool(finalAccounts)
  }

  return {
    token: activeToken,
    userInfo: activeUserInfo,
    visitMode: activeVisitMode,
    accounts: finalAccounts,
    multiAccountSwitch: meta.multiAccountSwitch,
    publicVisitEnabled: meta.publicVisitEnabled,
  }
}

const _useAuthStore = defineStore('auth-store', {
  state: (): AuthState => readHydratedState(true),

  getters: {
    currentAccount(state): SavedAuthAccount | null {
      return resolveCurrentAccount(state.accounts, state.token, state.userInfo)
    },
  },

  actions: {
    setToken(token: string) {
      this.token = token
      this.visitMode = token ? VisitMode.VISIT_MODE_LOGIN : VisitMode.VISIT_MODE_PUBLIC
      this.saveActiveStorage()
    },

    setUserInfo(userInfo: User.Info) {
      this.userInfo = userInfo
      if (this.token)
        this.saveActiveStorage()
    },

    setVisitMode(visitMode: VisitMode) {
      this.visitMode = visitMode
      if (this.token)
        this.saveActiveStorage()
    },

    setMultiAccountSwitch(enabled: boolean) {
      this.multiAccountSwitch = Boolean(enabled)
      this.saveFeatureMeta()
    },

    setPublicVisitEnabled(enabled: boolean) {
      this.publicVisitEnabled = Boolean(enabled)
      this.saveFeatureMeta()
    },

    saveActiveStorage() {
      if (this.token) {
        setStorage({
          token: this.token,
          userInfo: this.userInfo,
          visitMode: this.visitMode,
        })
      }
      else {
        hRemoveToken()
      }
    },

    saveStorage() {
      this.saveActiveStorage()
      setAccountPool(this.accounts)
    },

    saveFeatureMeta() {
      setAuthFeatureMeta({
        multiAccountSwitch: this.multiAccountSwitch,
        publicVisitEnabled: this.publicVisitEnabled,
      })
    },

    /** 从 localStorage 同步其他标签页产生的账号池、激活会话与功能开关变更；当激活 token 变化时同步隔离本页内存状态 */
    syncFromStorage() {
      const prevToken = (this.token || '').trim() || null
      const next = readHydratedState(false)
      const nextToken = (next.token || '').trim() || null
      this.token = next.token
      this.userInfo = next.userInfo
      this.visitMode = next.visitMode
      this.accounts = next.accounts
      this.multiAccountSwitch = next.multiAccountSwitch
      this.publicVisitEnabled = next.publicVisitEnabled

      if (prevToken !== nextToken) {
        // 仅复位当前页内存用户态与面板内存态，避免误删新标签页写入的 localStorage
        const userStore = useUserStore()
        userStore.userInfo = { ...defaultUserSetting().userInfo }

        if (typeof window !== 'undefined') {
          window.dispatchEvent(new CustomEvent(AUTH_ACTIVE_SESSION_CHANGED_EVENT, {
            detail: { prevToken, nextToken, publicVisitEnabled: next.publicVisitEnabled },
          }))

          const hashPath = (window.location.hash || '').replace(/^#/, '').split('?')[0] || '/'
          if (hashPath !== '/login') {
            if (!nextToken && !next.publicVisitEnabled)
              window.location.hash = '#/login'
            else
              window.location.reload()
          }
        }
      }
    },

    /**
     * 登录新账号或重新登录已有账号：写前重读最新账号池按身份去重入池并设为当前激活账号，
     * 返回被覆盖的旧 cToken（若有），便于调用方异步注销服务端旧缓存。
     */
    upsertAndActivateAccount(token: string, userInfo: User.Info): { replacedToken: string | null } {
      const latestPool = getAccountPool()
      const transition = upsertAccountInPool({
        pool: latestPool,
        currentToken: this.token,
        currentUserInfo: this.userInfo,
        token,
        userInfo,
        multiAccountSwitch: this.multiAccountSwitch,
      })

      this.accounts = transition.accounts
      this.token = transition.token || null
      this.userInfo = transition.userInfo
      this.visitMode = this.token ? VisitMode.VISIT_MODE_LOGIN : VisitMode.VISIT_MODE_PUBLIC
      this.saveStorage()
      return { replacedToken: transition.replacedToken }
    },

    /** 同步当前已登录账号最新服务端资料（昵称、角色、头像）到当前态与账号池 */
    syncCurrentUserInfo(userInfo: User.Info): boolean {
      const cleanUser = sanitizeAccountUserInfo(userInfo)
      const latestPool = getAccountPool()
      const storedActive = getStorage()
      const currentTok = (this.token || '').trim()
      const storedActiveTok = (storedActive?.token || '').trim()

      // 若其他标签页已切号、新登录或注销当前 token，严禁覆写或误删全局 AUTH_TOKEN
      if (storedActiveTok !== currentTok) {
        if (currentTok && latestPool.some(acc => acc.token === currentTok)) {
          const updatedPool = syncUserInPool({
            pool: latestPool,
            token: currentTok,
            userInfo: cleanUser,
          })
          setAccountPool(updatedPool)
        }
        this.syncFromStorage()
        return false
      }

      this.userInfo = cleanUser
      if (currentTok) {
        this.visitMode = VisitMode.VISIT_MODE_LOGIN
        this.accounts = syncUserInPool({
          pool: latestPool,
          token: currentTok,
          userInfo: cleanUser,
        })
        this.saveStorage()
      }
      else {
        this.accounts = latestPool
      }
      return true
    },

    /** 切换到账号池中的指定已登录账号 */
    switchAccount(accountKey: string): SavedAuthAccount | null {
      const latestPool = getAccountPool()
      this.accounts = latestPool
      const target = latestPool.find(acc => acc.key === accountKey)
      if (!target || !target.token)
        return null
      this.token = target.token
      this.userInfo = { ...target.userInfo }
      this.visitMode = VisitMode.VISIT_MODE_LOGIN
      this.saveActiveStorage()
      return target
    },

    /** 统一落地池移除结果：仅移除非当前账号时严禁触碰全局 AUTH_TOKEN，并在发现他页变更时对齐内存 */
    applyPoolRemovalTransition(
      transition: RemoveAccountTransition,
      latestPool: SavedAuthAccount[],
      memoryActiveToken: string | null,
      diskActiveToken: string | null,
      latestMeta: { multiAccountSwitch: boolean; publicVisitEnabled: boolean },
    ): RemoveAccountResult {
      const plan = resolvePoolMutationWritePlan({
        memoryActiveToken,
        diskActiveToken,
        wasActive: transition.result.wasActive,
        hasRemoved: Boolean(transition.result.removed),
      })

      if (plan.writePool) {
        this.accounts = transition.accounts
        setAccountPool(this.accounts)
      }
      else {
        this.accounts = latestPool
      }

      if (plan.writeActive) {
        this.token = transition.nextToken
        this.userInfo = transition.nextUserInfo
        this.visitMode = transition.nextToken ? VisitMode.VISIT_MODE_LOGIN : VisitMode.VISIT_MODE_PUBLIC
        this.multiAccountSwitch = latestMeta.multiAccountSwitch
        this.publicVisitEnabled = latestMeta.publicVisitEnabled
        this.saveActiveStorage()
      }
      else if (plan.shouldSyncFromDisk) {
        this.syncFromStorage()
      }

      return transition.result
    },

    /** 按 key 移除指定账号，若为当前激活账号则按「下一账号 -> 公开空间 -> 登录页」规则接力 */
    removeAccountByKey(accountKey: string): RemoveAccountResult {
      const latestPool = getAccountPool()
      const storedActive = getStorage()
      const latestMeta = getAuthFeatureMeta()
      const diskActiveToken = storedActive?.token ? String(storedActive.token).trim() : null
      const diskActiveUserInfo = storedActive?.userInfo ? { ...storedActive.userInfo } : null
      const memoryActiveToken = (this.token || '').trim() || null

      const transition = removeAccountFromPool({
        pool: latestPool,
        activeToken: diskActiveToken,
        activeUserInfo: diskActiveUserInfo,
        accountKey,
        multiAccountSwitch: latestMeta.multiAccountSwitch,
        publicVisitEnabled: latestMeta.publicVisitEnabled,
      })

      return this.applyPoolRemovalTransition(
        transition,
        latestPool,
        memoryActiveToken,
        diskActiveToken,
        latestMeta,
      )
    },

    /** 按 token 移除账号（用于 1001/1004 失效或服务端降级公开态的精准清理） */
    removeAccountByToken(token: string): RemoveAccountResult {
      const latestPool = getAccountPool()
      const storedActive = getStorage()
      const latestMeta = getAuthFeatureMeta()
      const diskActiveToken = storedActive?.token ? String(storedActive.token).trim() : null
      const diskActiveUserInfo = storedActive?.userInfo ? { ...storedActive.userInfo } : null
      const memoryActiveToken = (this.token || '').trim() || null

      const transition = removeAccountByTokenFromPool({
        pool: latestPool,
        activeToken: diskActiveToken,
        activeUserInfo: diskActiveUserInfo,
        token,
        multiAccountSwitch: latestMeta.multiAccountSwitch,
        publicVisitEnabled: latestMeta.publicVisitEnabled,
      })

      return this.applyPoolRemovalTransition(
        transition,
        latestPool,
        memoryActiveToken,
        diskActiveToken,
        latestMeta,
      )
    },

    /** 按服务端账号身份（id / username）移除本地已保存账号（如管理员删除用户后即时同步本地账号池） */
    removeAccountByIdentity(identity: { id?: number; username?: string }): RemoveAccountResult {
      const latestPool = getAccountPool()
      const storedActive = getStorage()
      const latestMeta = getAuthFeatureMeta()
      const diskActiveToken = storedActive?.token ? String(storedActive.token).trim() : null
      const diskActiveUserInfo = storedActive?.userInfo ? { ...storedActive.userInfo } : null
      const memoryActiveToken = (this.token || '').trim() || null

      const transition = removeAccountByIdentityFromPool({
        pool: latestPool,
        activeToken: diskActiveToken,
        activeUserInfo: diskActiveUserInfo,
        identity,
        multiAccountSwitch: latestMeta.multiAccountSwitch,
        publicVisitEnabled: latestMeta.publicVisitEnabled,
      })

      return this.applyPoolRemovalTransition(
        transition,
        latestPool,
        memoryActiveToken,
        diskActiveToken,
        latestMeta,
      )
    },

    /** 静默刷新池内已存在的非当前账号最新服务端资料（绝不触碰当前激活会话 AUTH_TOKEN） */
    updatePoolAccountUserInfo(token: string, userInfo: User.Info): boolean {
      const cleanTok = (token || '').trim()
      if (!cleanTok)
        return false
      const latestPool = getAccountPool()
      const updated = updateExistingAccountUserInPool({
        pool: latestPool,
        token: cleanTok,
        userInfo,
      })
      if (!updated.changed)
        return false
      this.accounts = updated.accounts
      setAccountPool(this.accounts)
      return true
    },

    /** 清空本地全部已登录账号会话与账号池，并依据公开模式开关决定后续落点 */
    clearAllAccounts(): { nextAction: 'public' | 'login' } {
      const latestMeta = getAuthFeatureMeta()
      this.accounts = []
      this.token = null
      this.userInfo = null
      this.visitMode = VisitMode.VISIT_MODE_PUBLIC
      this.multiAccountSwitch = latestMeta.multiAccountSwitch
      this.publicVisitEnabled = latestMeta.publicVisitEnabled
      setAccountPool([])
      hRemoveToken()
      return {
        nextAction: latestMeta.publicVisitEnabled ? 'public' : 'login',
      }
    },

    removeToken() {
      const latestPool = getAccountPool()
      const storedActive = getStorage()
      const diskActiveToken = storedActive?.token ? String(storedActive.token).trim() : null
      const currentTok = (this.token || '').trim() || null

      this.accounts = currentTok
        ? latestPool.filter(acc => acc.token !== currentTok)
        : latestPool
      if (currentTok && this.accounts.length !== latestPool.length)
        setAccountPool(this.accounts)

      if (shouldClearDiskActiveToken(currentTok, diskActiveToken)) {
        this.token = null
        this.userInfo = null
        this.visitMode = VisitMode.VISIT_MODE_PUBLIC
        hRemoveToken()
      }
      else if (diskActiveToken && diskActiveToken !== currentTok) {
        // 磁盘已被其他标签页写入新会话，严禁误删他页 AUTH_TOKEN，改为同步对齐
        this.syncFromStorage()
      }
      else {
        this.token = null
        this.userInfo = null
        this.visitMode = VisitMode.VISIT_MODE_PUBLIC
      }
    },
  },
})

let storageSyncBound = false

function ensureStorageSyncListener(store: ReturnType<typeof _useAuthStore>) {
  if (storageSyncBound || typeof window === 'undefined')
    return
  storageSyncBound = true
  window.addEventListener('storage', (event: StorageEvent) => {
    if (
      event.key === null
      || event.key === AUTH_STORAGE_KEYS.token
      || event.key === AUTH_STORAGE_KEYS.pool
      || event.key === AUTH_STORAGE_KEYS.meta
    ) {
      store.syncFromStorage()
    }
  })
}

export function useAuthStore(pinia?: Parameters<typeof _useAuthStore>[0]) {
  const store = _useAuthStore(pinia)
  ensureStorageSyncListener(store)
  return store
}
