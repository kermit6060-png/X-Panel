import axios, { type AxiosResponse } from 'axios'
import { useAuthStore } from '@/store'

/**
 * v3.5 #9/#27/#28：所有接口请求默认 20 秒超时。原来没有超时：服务器慢的时候首页一直转圈、账号列表一直 No Data + 转圈、
 * 分组保存一直 loading（用户连点又建出重复分组）。导入/上传/批量补描述/图标下载这类本来就慢的接口放宽到 3 分钟。
 */
export const DEFAULT_TIMEOUT_MS = 20000
export const LONG_TIMEOUT_MS = 180000
const LONG_URL = /\/(?:panel\/backup\/|panel\/itemIcon\/import|panel\/itemIcon\/addMultiple|file\/upload|panel\/item\/(?:batchGenerateDescriptions|generateDescription|classify)|panel\/smart\/housekeeper\/run|panel\/icon\/)/

export function timeoutFor(url?: string): number {
  return LONG_URL.test(url || '') ? LONG_TIMEOUT_MS : DEFAULT_TIMEOUT_MS
}

const service = axios.create({
  baseURL: import.meta.env.VITE_GLOB_API_URL,
  timeout: DEFAULT_TIMEOUT_MS,
})

service.interceptors.request.use(
  (config) => {
    if (!config.timeout || config.timeout === DEFAULT_TIMEOUT_MS)
      config.timeout = timeoutFor(config.url)
    const explicitToken = config.headers?.token
    const token = explicitToken !== undefined ? String(explicitToken || '') : useAuthStore().token
    if (token)
      config.headers.Authorization = `Bearer ${token}`
    return config
  },
  (error) => {
    return Promise.reject(error.response)
  },
)

service.interceptors.response.use(
  (response: AxiosResponse): AxiosResponse => {
    if (response.status === 200)
      return response

    throw new Error(response.status.toString())
  },
  (error) => {
    return Promise.reject(error)
  },
)

export default service
