import type { AxiosError, AxiosProgressEvent, AxiosResponse, GenericAbortSignal } from 'axios'
import axios from 'axios'
import request from './axios'
import { apiRespErrMsg, markApiErrorNotified, message, normalizeApiResponseMessage, syncDiscreteTheme } from './apiMessage'
import { t } from '@/locales'
import { useAppStore, useAuthStore, usePanelState, useUserStore } from '@/store'
import { evaluateAuthErrorAction } from '@/store/modules/auth/pool'
import { resolveEffectiveLanguage } from '@/store/modules/app/helper'
import { clearHomeAccountLocalCache } from '@/utils/authCache'
import { router } from '@/router'

let loginMessageShow = false
let handlingAuthFailure = false

export interface HttpOption {
  url: string
  data?: any
  method?: string
  headers?: any
  onDownloadProgress?: (progressEvent: AxiosProgressEvent) => void
  signal?: GenericAbortSignal
  beforeRequest?: () => void
  afterRequest?: () => void
}

export interface Response<T = any> {
  data: T
  msg: string
  code: number
}

function isCanceledRequest(error: unknown): boolean {
  if (axios.isCancel(error))
    return true
  const err = error as Partial<AxiosError> & { name?: string; code?: string }
  return err?.code === 'ERR_CANCELED' || err?.name === 'CanceledError' || err?.name === 'AbortError'
}

function http<T = any>(
  { url, data, method, headers, onDownloadProgress, signal, beforeRequest, afterRequest }: HttpOption,
) {
  const authStore = useAuthStore()
  const appStore = useAppStore()
  const userStore = useUserStore()
  const panelState = usePanelState()
  const explicitHeaders = headers ? { ...headers } : {}
  const hasExplicitToken = Object.prototype.hasOwnProperty.call(explicitHeaders, 'token')
  const requestToken = hasExplicitToken ? (explicitHeaders.token || null) : authStore.token

  const isForeignExplicitRequest = () => {
    const reqTok = requestToken ? String(requestToken).trim() : ''
    const actTok = authStore.token ? String(authStore.token).trim() : ''
    return Boolean(hasExplicitToken && reqTok !== actTok)
  }

  const clearActiveSessionCaches = () => {
    userStore.resetUserInfo()
    panelState.removeState()
    clearHomeAccountLocalCache()
  }

  const redirectToLogin = () => {
    authStore.removeToken()
    clearActiveSessionCaches()
    if (router.currentRoute.value.path !== '/login')
      router.push({ path: '/login' })
  }

  const handleTokenExpired = () => {
    const reqTok = requestToken ? String(requestToken).trim() : ''
    const actTok = authStore.token ? String(authStore.token).trim() : ''
    // 任何与当前激活会话 token 不一致的请求（含匿名慢请求与定向他号请求），绝不影响当前激活会话
    if (reqTok !== actTok)
      return
    if (handlingAuthFailure)
      return
    handlingAuthFailure = true
    try {
      if (reqTok && authStore.multiAccountSwitch) {
        const res = authStore.removeAccountByToken(reqTok)
        if (res.nextAction === 'stay')
          return
        if (res.nextAction === 'switched') {
          clearActiveSessionCaches()
          window.location.reload()
          return
        }
        if (res.nextAction === 'public') {
          clearActiveSessionCaches()
          if (router.currentRoute.value.path !== '/')
            router.push({ path: '/' })
          else
            window.location.reload()
          return
        }
        clearActiveSessionCaches()
        if (router.currentRoute.value.path !== '/login')
          router.push({ path: '/login' })
        return
      }
      redirectToLogin()
    }
    finally {
      window.setTimeout(() => {
        handlingAuthFailure = false
      }, 600)
    }
  }

  const successHandler = (res: AxiosResponse<Response<T>>) => {
    afterRequest?.()
    if (res.data.code === 0)
      return res.data

    // 统一将已知错误码及固定后端错误消息转为当前界面语种，避免弹出英文原文或跨语种提示
    normalizeApiResponseMessage(res.data)

    const decision = evaluateAuthErrorAction({
      code: res.data.code,
      url,
      requestToken: requestToken ? String(requestToken) : null,
      activeToken: authStore.token,
      hasExplicitToken,
      multiAccountSwitch: authStore.multiAccountSwitch,
    })

    if (decision.kind === 'stale-cleanup') {
      if (decision.removeToken)
        authStore.removeAccountByToken(decision.removeToken)
      markApiErrorNotified(res.data)
      return res.data
    }

    if (decision.kind === 'handle-active-expired') {
      if (loginMessageShow === false) {
        loginMessageShow = true
        syncDiscreteTheme()
        const tip = decision.code === 1004
          ? (res.data.msg || t('apiErrorCode.1004'))
          : t('api.loginExpires')
        message.warning(tip, {
          onLeave() {
            loginMessageShow = false
          },
        })
      }

      markApiErrorNotified(res.data)
      handleTokenExpired()
      return res.data
    }

    if (decision.kind === 'redirect-login') {
      markApiErrorNotified(res.data)
      redirectToLogin()
      return res.data
    }

    if (decision.kind === 'ignore') {
      markApiErrorNotified(res.data)
      return res.data
    }

    if (res.data.code === 1005) {
      syncDiscreteTheme()
      message.warning(res.data.msg || t('apiErrorCode.1005'))
      markApiErrorNotified(res.data)
      return res.data
    }

    if (res.data.code === -1)
      return res.data

    if (!apiRespErrMsg(res.data))
      return Promise.reject(res.data)
    else
      return res.data
  }

  const failHandler = (error: unknown) => {
    afterRequest?.()
    if (isCanceledRequest(error))
      return Promise.reject(error)

    // 显式指定其他账号 token 的后台清理请求出错时不向当前激活会话弹全局错误提示
    if (isForeignExplicitRequest())
      return Promise.reject(error)

    syncDiscreteTheme()
    // v3.5：请求超时单独提示（原来没有超时，界面会一直转圈）
    const code = (error as { code?: string })?.code
    const timedOut = code === 'ECONNABORTED' || code === 'ETIMEDOUT'
    message.error(timedOut ? `${t('common.networkError')}（服务器响应超时，请稍后重试）` : t('common.networkError'), {
      duration: 4000,
      closable: true,
    })
    const errObj = error as { msg?: string; message?: string }
    throw new Error(errObj?.msg || errObj?.message || 'Error')
  }

  beforeRequest?.()

  method = (method || 'GET').toUpperCase()

  const rawData = typeof data === 'function' ? data() : data
  const params = Array.isArray(rawData) ? rawData : Object.assign({}, rawData ?? {})

  const mergedHeaders: Record<string, any> = {
    ...explicitHeaders,
    ...(hasExplicitToken ? {} : { token: authStore.token }),
    lang: resolveEffectiveLanguage(appStore.language),
  }

  return method === 'GET'
    ? request.get(url, { params, headers: mergedHeaders, signal, onDownloadProgress }).then(successHandler, failHandler)
    : request.post(url, params, { headers: mergedHeaders, signal, onDownloadProgress }).then(successHandler, failHandler)
}

export function get<T = any>(
  { url, data, method = 'GET', headers, onDownloadProgress, signal, beforeRequest, afterRequest }: HttpOption,
): Promise<Response<T>> {
  return http<T>({
    url,
    method,
    data,
    headers,
    onDownloadProgress,
    signal,
    beforeRequest,
    afterRequest,
  })
}

export function post<T = any>(
  { url, data, method = 'POST', headers, onDownloadProgress, signal, beforeRequest, afterRequest }: HttpOption,
): Promise<Response<T>> {
  return http<T>({
    url,
    method,
    data,
    headers,
    onDownloadProgress,
    signal,
    beforeRequest,
    afterRequest,
  })
}

export default post
