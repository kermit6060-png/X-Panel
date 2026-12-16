import { describe, expect, test } from 'vitest'
import { parseClassifyResult } from '../src/panel'
import { callApi, createTestApp, createTestEnv } from './helpers'

async function adminToken(app: ReturnType<typeof createTestApp>, env: ReturnType<typeof createTestEnv>) {
  const login = await callApi(app, env, '/api/login', { body: { username: 'admin', password: 'admin' } })
  expect(login.json.code).toBe(0)
  return login.json.data.token as string
}

describe('personal api keys', () => {
  test('create, use with scope limits, allowlist, revoke', async () => {
    const env = createTestEnv()
    const app = createTestApp()
    const token = await adminToken(app, env)

    const group = await callApi(app, env, '/api/panel/itemIconGroup/edit', {
      token,
      body: { title: '开发工具' },
    })
    expect(group.json.code).toBe(0)
    const groupId = group.json.data.id as number

    const writeKey = await callApi(app, env, '/api/panel/apiKeys/create', {
      token,
      body: { name: 'joe', scope: 'write' },
    })
    expect(writeKey.json.code).toBe(0)
    const writePlain = writeKey.json.data.apiKey as string
    expect(writePlain.startsWith('xpk_')).toBe(true)

    const readKey = await callApi(app, env, '/api/panel/apiKeys/create', {
      token,
      body: { name: 'reader', scope: 'read' },
    })
    const readPlain = readKey.json.data.apiKey as string

    // 列表不回明文
    const list = await callApi(app, env, '/api/panel/apiKeys/list', { token, body: {} })
    expect(list.json.code).toBe(0)
    expect(JSON.stringify(list.json)).not.toContain(writePlain)

    // write 钥匙新增站点
    const added = await callApi(app, env, '/api/panel/itemIcon/edit', {
      headers: { 'X-Api-Key': writePlain },
      body: { title: 'GitHub', url: 'https://github.com', itemIconGroupId: groupId, icon: { itemType: 2, src: '' } },
    })
    expect(added.json.code).toBe(0)

    // read 钥匙能查不能写
    const read = await callApi(app, env, '/api/panel/itemIcon/getListWithGroups', {
      headers: { Authorization: `Bearer ${readPlain}` },
      body: {},
    })
    expect(read.json.code).toBe(0)
    const denied = await callApi(app, env, '/api/panel/itemIcon/edit', {
      headers: { 'X-Api-Key': readPlain },
      body: { title: 'X', url: 'https://example.com', itemIconGroupId: groupId, icon: { itemType: 2, src: '' } },
    })
    expect(denied.json.code).toBe(1005)

    // 白名单外：钥匙管理与备份都不给
    const manage = await callApi(app, env, '/api/panel/apiKeys/create', {
      headers: { 'X-Api-Key': writePlain },
      body: { name: 'evil', scope: 'write' },
    })
    expect(manage.json.code).toBe(1005)

    // manifest 可读
    const manifest = await callApi(app, env, '/api/open/manifest', {
      headers: { 'X-Api-Key': readPlain },
    })
    expect(manifest.json.code).toBe(0)
    expect(manifest.json.data.name).toContain('Pi-Panel')

    // 批量移动
    const group2 = await callApi(app, env, '/api/panel/itemIconGroup/edit', {
      token,
      body: { title: 'AI 工具' },
    })
    const itemId = added.json.data.id as number
    const moved = await callApi(app, env, '/api/panel/itemIcon/moveBatch', {
      headers: { 'X-Api-Key': writePlain },
      body: { ids: [itemId], itemIconGroupId: group2.json.data.id },
    })
    expect(moved.json.code).toBe(0)
    expect(moved.json.data.moved).toBe(1)

    // 吊销后失效
    const del = await callApi(app, env, '/api/panel/apiKeys/delete', {
      token,
      body: { id: writeKey.json.data.id },
    })
    expect(del.json.code).toBe(0)
    const afterRevoke = await callApi(app, env, '/api/panel/itemIcon/getListWithGroups', {
      headers: { 'X-Api-Key': writePlain },
      body: {},
    })
    expect(afterRevoke.json.code).toBe(1001)
  })

  test('classify result parsing validates group', () => {
    const groups = [{ id: 3, title: '开发工具' }, { id: 7, title: 'AI 工具' }]
    const ok = parseClassifyResult('{"groupId":3,"groupTitle":"开发工具","title":"GitHub","description":"全球最大的代码托管与协作平台"}', groups)
    expect(ok?.groupId).toBe(3)
    const fallback = parseClassifyResult('{"groupId":99,"groupTitle":"AI 工具","title":"X","description":"一句话描述在这里"}', groups)
    expect(fallback?.groupId).toBe(7)
    const empty = parseClassifyResult('{"groupId":99,"groupTitle":"不存在","title":"X","description":"一句话描述在这里"}', groups)
    expect(empty?.groupId).toBe(0)
    expect(parseClassifyResult('无法归类', groups)).toBeNull()
  })
})
