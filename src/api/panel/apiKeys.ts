import { post } from '@/utils/request'

export interface ApiKeyItem {
  id: number
  name: string
  keyPrefix: string
  scope: 'read' | 'write'
  lastUsedAt: string | null
  createTime: string
}

export function listApiKeys<T>() {
  return post<T>({
    url: '/panel/apiKeys/list',
    data: {},
  })
}

export function createApiKey<T>(name: string, scope: 'read' | 'write') {
  return post<T>({
    url: '/panel/apiKeys/create',
    data: { name, scope },
  })
}

export function deleteApiKey<T>(id: number) {
  return post<T>({
    url: '/panel/apiKeys/delete',
    data: { id },
  })
}
