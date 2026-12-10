import test from 'node:test'
import assert from 'node:assert/strict'
import {
  buildAccountKey,
  evaluateAuthErrorAction,
  isLoginEndpointUrl,
  isLogoutEndpointUrl,
  isSameAccountIdentity,
  migrateActiveIntoPool,
  removeAccountByIdentityFromPool,
  removeAccountByTokenFromPool,
  removeAccountFromPool,
  resolveCurrentAccount,
  resolvePoolMutationWritePlan,
  sanitizeAccountPool,
  shouldClearDiskActiveToken,
  syncUserInPool,
  updateExistingAccountUserInPool,
  upsertAccountInPool,
} from './pool.ts'

test('buildAccountKey 与 isSameAccountIdentity 按 id/username/token 优先级稳定生成与匹配', () => {
  assert.equal(buildAccountKey({ id: 7, username: 'Admin' }, 'tok-1'), 'id:7')
  assert.equal(buildAccountKey({ username: '  Alice ' }, 'tok-1'), 'u:alice')
  assert.equal(buildAccountKey(null, 'abcdef1234567890zzzz'), 't:abcdef1234567890')
  assert.equal(buildAccountKey(null, ''), '')

  assert.equal(isSameAccountIdentity({ id: 1, username: 'a' }, { id: 1, username: 'b' }), true)
  assert.equal(isSameAccountIdentity({ id: 1, username: 'a' }, { id: 2, username: 'a' }), false)
  assert.equal(isSameAccountIdentity({ username: 'Admin' }, { username: ' admin ' }), true)
  assert.equal(isSameAccountIdentity(null, { id: 1 }), false)
})

test('sanitizeAccountPool 去重、清理非法项并剥离敏感字段', () => {
  const cleaned = sanitizeAccountPool([
    null,
    { token: '' },
    {
      key: 'id:1',
      token: 'tok-a',
      userInfo: { id: 1, username: 'admin', name: '管理员', token: 'leak', password: 'secret' },
      updatedAt: 100,
    },
    // 同 token 重复项应被过滤
    {
      key: 'id:2',
      token: 'tok-a',
      userInfo: { id: 2, username: 'dup-token' },
      updatedAt: 200,
    },
    // 同身份重复项应被过滤
    {
      key: 'u:admin',
      token: 'tok-a-2',
      userInfo: { id: 1, username: 'admin' },
      updatedAt: 300,
    },
    {
      token: 'tok-b',
      userInfo: { id: 2, username: 'lihong', name: '李红' },
    },
  ], 999)

  assert.equal(cleaned.length, 2)
  assert.equal(cleaned[0].key, 'id:1')
  assert.equal('token' in cleaned[0].userInfo, false)
  assert.equal('password' in cleaned[0].userInfo, false)
  assert.equal(cleaned[1].key, 'id:2')
  assert.equal(cleaned[1].updatedAt, 999)
})

test('migrateActiveIntoPool 平滑迁移老单账号会话且幂等', () => {
  const first = migrateActiveIntoPool([], 'tok-old', { id: 1, username: 'admin', token: 'leak' }, 1234)
  assert.equal(first.changed, true)
  assert.equal(first.accounts.length, 1)
  assert.equal(first.accounts[0].key, 'id:1')
  assert.equal('token' in first.accounts[0].userInfo, false)

  const second = migrateActiveIntoPool(first.accounts, 'tok-old', { id: 1, username: 'admin' }, 5678)
  assert.equal(second.changed, false)
  assert.equal(second.accounts.length, 1)

  // 同身份残留旧 token 时应原地刷新为当前激活新 token 并自愈（Round 3 #2）
  const healed = migrateActiveIntoPool(
    [
      { key: 'id:1', token: 'tok-stale', userInfo: { id: 1, username: 'admin', name: '旧名' }, updatedAt: 10 },
      { key: 'id:2', token: 'tok-b', userInfo: { id: 2, username: 'bob' }, updatedAt: 20 },
    ],
    'tok-fresh',
    { id: 1, username: 'admin', name: '新名' },
    9000,
  )
  assert.equal(healed.changed, true)
  assert.equal(healed.accounts.length, 2)
  assert.equal(healed.accounts[0].token, 'tok-fresh')
  assert.equal(healed.accounts[0].userInfo.name, '新名')
  assert.equal(healed.accounts[1].token, 'tok-b')
})

test('resolveCurrentAccount 在有 token 但 userInfo 为 null 时返回有效兜底对象（回归 #7）', () => {
  assert.equal(resolveCurrentAccount([], null, null), null)
  assert.equal(resolveCurrentAccount([], '   ', null), null)

  const fallback = resolveCurrentAccount([], 'token_without_userinfo_123456', null)
  assert.ok(fallback)
  assert.equal(fallback.key, 't:token_without_us')
  assert.equal(fallback.token, 'token_without_userinfo_123456')
  assert.deepEqual(fallback.userInfo, {})
})

test('upsertAccountInPool 在多账号与单账号模式下正确去重与回收旧 token', () => {
  const pool = [
    { key: 'id:1', token: 'tok-1', userInfo: { id: 1, username: 'admin', role: 1 }, updatedAt: 10 },
  ]

  // 多账号开启：登录新账号保留原账号
  const added = upsertAccountInPool({
    pool,
    currentToken: 'tok-1',
    currentUserInfo: pool[0].userInfo,
    token: 'tok-2',
    userInfo: { id: 2, username: 'bob', role: 2, token: 'tok-2', password: 'pw' },
    multiAccountSwitch: true,
    now: 20,
  })
  assert.equal(added.accounts.length, 2)
  assert.equal(added.replacedToken, null)
  assert.equal(added.token, 'tok-2')
  assert.equal('password' in added.userInfo, false)

  // 多账号开启：重登同账号原地替换并回收旧 token
  const relogin = upsertAccountInPool({
    pool: added.accounts,
    currentToken: 'tok-2',
    currentUserInfo: added.userInfo,
    token: 'tok-1-new',
    userInfo: { id: 1, username: 'admin', name: '管理员新名', role: 1 },
    multiAccountSwitch: true,
    now: 30,
  })
  assert.equal(relogin.accounts.length, 2)
  assert.equal(relogin.accounts[0].token, 'tok-1-new')
  assert.equal(relogin.replacedToken, 'tok-1')

  // 多账号关闭：仅保留单账号
  const single = upsertAccountInPool({
    pool: relogin.accounts,
    currentToken: 'tok-1-new',
    currentUserInfo: relogin.userInfo,
    token: 'tok-1-single',
    userInfo: { id: 1, username: 'admin', role: 1 },
    multiAccountSwitch: false,
    now: 40,
  })
  assert.equal(single.accounts.length, 1)
  assert.equal(single.replacedToken, 'tok-1-new')
})

test('syncUserInPool 同步资料并将占位键平滑升级为 id 键', () => {
  const pool = [
    { key: 't:tok-1', token: 'tok-1', userInfo: {}, updatedAt: 1 },
  ]
  const synced = syncUserInPool({
    pool,
    token: 'tok-1',
    userInfo: { id: 5, username: 'carol', name: 'Carol', role: 2 },
    now: 100,
  })
  assert.equal(synced.length, 1)
  assert.equal(synced[0].key, 'id:5')
  assert.equal(synced[0].userInfo.name, 'Carol')
})

test('removeAccountFromPool 对不存在 key 与空 key 无副作用早退，绝不误删当前激活账号（回归 #1）', () => {
  const pool = [
    { key: 'id:1', token: 'tok-1', userInfo: { id: 1, username: 'admin' }, updatedAt: 1 },
    { key: 'id:2', token: 'tok-2', userInfo: { id: 2, username: 'bob' }, updatedAt: 2 },
  ]

  for (const missingKey of ['id:999', '', '   ']) {
    const res = removeAccountFromPool({
      pool,
      activeToken: 'tok-1',
      activeUserInfo: pool[0].userInfo,
      accountKey: missingKey,
      multiAccountSwitch: true,
      publicVisitEnabled: true,
    })
    assert.equal(res.accounts.length, 2)
    assert.equal(res.nextToken, 'tok-1')
    assert.equal(res.result.removed, null)
    assert.equal(res.result.wasActive, false)
    assert.equal(res.result.nextAction, 'stay')
  }
})

test('removeAccountFromPool 覆盖退出非当前、切下一账号、末尾回绕、公开态、登录页与无 userInfo 兜底', () => {
  const acc1 = { key: 'id:1', token: 'tok-1', userInfo: { id: 1, username: 'admin' }, updatedAt: 1 }
  const acc2 = { key: 'id:2', token: 'tok-2', userInfo: { id: 2, username: 'bob' }, updatedAt: 2 }
  const acc3 = { key: 'id:3', token: 'tok-3', userInfo: { id: 3, username: 'cindy' }, updatedAt: 3 }

  // 1. 退出非当前账号 -> stay
  const stayRes = removeAccountFromPool({
    pool: [acc1, acc2],
    activeToken: 'tok-1',
    activeUserInfo: acc1.userInfo,
    accountKey: 'id:2',
    multiAccountSwitch: true,
    publicVisitEnabled: true,
  })
  assert.equal(stayRes.result.nextAction, 'stay')
  assert.equal(stayRes.result.wasActive, false)
  assert.equal(stayRes.nextToken, 'tok-1')
  assert.deepEqual(stayRes.accounts.map(a => a.key), ['id:1'])

  // 2. 退出当前账号（中间/首位）-> 切下一个账号
  const sw1 = removeAccountFromPool({
    pool: [acc1, acc2, acc3],
    activeToken: 'tok-1',
    activeUserInfo: acc1.userInfo,
    accountKey: 'id:1',
    multiAccountSwitch: true,
    publicVisitEnabled: false,
  })
  assert.equal(sw1.result.nextAction, 'switched')
  assert.equal(sw1.nextToken, 'tok-2')
  assert.equal(sw1.result.nextAccount?.key, 'id:2')

  // 3. 退出末尾当前账号 -> 回绕到索引 0
  const swWrap = removeAccountFromPool({
    pool: [acc1, acc2],
    activeToken: 'tok-2',
    activeUserInfo: acc2.userInfo,
    accountKey: 'id:2',
    multiAccountSwitch: true,
    publicVisitEnabled: false,
  })
  assert.equal(swWrap.result.nextAction, 'switched')
  assert.equal(swWrap.nextToken, 'tok-1')

  // 4. 退出最后账号且有公开空间 -> public
  const pubRes = removeAccountFromPool({
    pool: [acc1],
    activeToken: 'tok-1',
    activeUserInfo: acc1.userInfo,
    accountKey: 'id:1',
    multiAccountSwitch: true,
    publicVisitEnabled: true,
  })
  assert.equal(pubRes.result.nextAction, 'public')
  assert.equal(pubRes.nextToken, null)
  assert.equal(pubRes.accounts.length, 0)

  // 5. 退出最后账号且无公开空间 -> login
  const loginRes = removeAccountFromPool({
    pool: [acc1],
    activeToken: 'tok-1',
    activeUserInfo: acc1.userInfo,
    accountKey: 'id:1',
    multiAccountSwitch: true,
    publicVisitEnabled: false,
  })
  assert.equal(loginRes.result.nextAction, 'login')
  assert.equal(loginRes.nextToken, null)

  // 6. 关闭多账号开关后退出当前账号 -> 不自动切其他缓存账号，直接回退公开/登录
  const offRes = removeAccountFromPool({
    pool: [acc1, acc2],
    activeToken: 'tok-1',
    activeUserInfo: acc1.userInfo,
    accountKey: 'id:1',
    multiAccountSwitch: false,
    publicVisitEnabled: false,
  })
  assert.equal(offRes.result.nextAction, 'login')
  assert.equal(offRes.nextToken, null)

  // 7. 仅有 token、userInfo 为 null 且未入池 -> 通过兜底 key 与 removeAccountByTokenFromPool 都能正常退出（回归 #7）
  const fallbackAcc = resolveCurrentAccount([], 'raw-tok-no-profile-001', null)
  assert.ok(fallbackAcc)
  const fallbackExit = removeAccountByTokenFromPool({
    pool: [],
    activeToken: 'raw-tok-no-profile-001',
    activeUserInfo: null,
    token: 'raw-tok-no-profile-001',
    multiAccountSwitch: true,
    publicVisitEnabled: false,
  })
  assert.equal(fallbackExit.result.wasActive, true)
  assert.equal(fallbackExit.result.nextAction, 'login')
  assert.equal(fallbackExit.nextToken, null)
})

test('evaluateAuthErrorAction 正确拦截过时响应、处理 1004 停用接力与后台请求静默（回归 #2 & #5）', () => {
  assert.equal(isLoginEndpointUrl('/login'), true)
  assert.equal(isLoginEndpointUrl('/api/login?foo=1'), true)
  assert.equal(isLoginEndpointUrl('/user/getAuthInfo'), false)

  // 过时非显式请求（切号/重登前发出）返回 1001：只静默清理旧 token，绝不踢新登录账号
  assert.deepEqual(
    evaluateAuthErrorAction({
      code: 1001,
      url: '/panel/itemIcon/getListByGroupId',
      requestToken: 'tok-old',
      activeToken: 'tok-new',
      hasExplicitToken: false,
      multiAccountSwitch: true,
    }),
    { kind: 'stale-cleanup', removeToken: 'tok-old', silent: true },
  )

  // 过时非显式请求返回 1000：忽略，不踢新账号回登录页
  assert.deepEqual(
    evaluateAuthErrorAction({
      code: 1000,
      url: '/panel/users/getList',
      requestToken: 'tok-old',
      activeToken: 'tok-new',
      hasExplicitToken: false,
      multiAccountSwitch: true,
    }),
    { kind: 'ignore', silent: true },
  )

  // 当前激活账号被管理员停用（1004）：走失效接力
  assert.deepEqual(
    evaluateAuthErrorAction({
      code: 1004,
      url: '/user/getAuthInfo',
      requestToken: 'tok-cur',
      activeToken: 'tok-cur',
      hasExplicitToken: false,
      multiAccountSwitch: true,
    }),
    { kind: 'handle-active-expired', code: 1004, silent: false },
  )

  // 多账号已登录 A 时在 /login 尝试登录被停用账号 C（1004）：必须 passthrough，严禁误踢账号 A
  assert.deepEqual(
    evaluateAuthErrorAction({
      code: 1004,
      url: '/login',
      requestToken: 'tok-A',
      activeToken: 'tok-A',
      hasExplicitToken: false,
      multiAccountSwitch: true,
    }),
    { kind: 'passthrough', silent: false },
  )

  // 显式指定非当前账号 token 的后台注销/清理请求遇 1005 或其他错误码：完全静默
  assert.deepEqual(
    evaluateAuthErrorAction({
      code: 1005,
      url: '/logout',
      requestToken: 'tok-other',
      activeToken: 'tok-cur',
      hasExplicitToken: true,
      multiAccountSwitch: true,
    }),
    { kind: 'ignore', silent: true },
  )

  // 当前激活账号遇 1005：正常 passthrough 给权限提示
  assert.deepEqual(
    evaluateAuthErrorAction({
      code: 1005,
      url: '/panel/users/setMultiAccountSwitch',
      requestToken: 'tok-cur',
      activeToken: 'tok-cur',
      hasExplicitToken: false,
      multiAccountSwitch: true,
    }),
    { kind: 'passthrough', silent: false },
  )
})

test('evaluateAuthErrorAction 覆盖 /logout 豁免、匿名过时请求、单账号过时请求与双空未登录态（Round 2 回归）', () => {
  assert.equal(isLogoutEndpointUrl('/logout'), true)
  assert.equal(isLogoutEndpointUrl('/api/logout?t=1'), true)
  assert.equal(isLogoutEndpointUrl('/user/getAuthInfo'), false)

  // 1. 主动退出端点 /logout 遇 1000/1001/1004 一律静默交由退出流程自行收尾
  for (const code of [1000, 1001, 1004]) {
    assert.deepEqual(
      evaluateAuthErrorAction({
        code,
        url: '/logout',
        requestToken: 'tok-cur',
        activeToken: 'tok-cur',
        hasExplicitToken: true,
        multiAccountSwitch: true,
      }),
      { kind: 'ignore', silent: true },
    )
  }

  // 2. 匿名/公开态旧请求（requestToken 为空）在用户已登录新账号后晚到遇 1001/1000：绝不误踢新账号
  assert.deepEqual(
    evaluateAuthErrorAction({
      code: 1001,
      url: '/panel/itemIcon/getListByGroupId',
      requestToken: null,
      activeToken: 'tok-A',
      hasExplicitToken: false,
      multiAccountSwitch: true,
    }),
    { kind: 'ignore', silent: true },
  )
  assert.deepEqual(
    evaluateAuthErrorAction({
      code: 1000,
      url: '/panel/users/getList',
      requestToken: null,
      activeToken: 'tok-A',
      hasExplicitToken: false,
      multiAccountSwitch: false,
    }),
    { kind: 'ignore', silent: true },
  )

  // 3. 单账号模式（multiAccountSwitch: false）过时带 token 请求遇 1001：静默清理且 removeToken 为 null
  assert.deepEqual(
    evaluateAuthErrorAction({
      code: 1001,
      url: '/user/getAuthInfo',
      requestToken: 'tok-old',
      activeToken: 'tok-new',
      hasExplicitToken: false,
      multiAccountSwitch: false,
    }),
    { kind: 'stale-cleanup', removeToken: null, silent: true },
  )

  // 4. 双空未登录态遇 1001 / 1000：保持原有引导登录行为
  assert.deepEqual(
    evaluateAuthErrorAction({
      code: 1001,
      url: '/panel/itemIcon/getListByGroupId',
      requestToken: null,
      activeToken: null,
      hasExplicitToken: false,
      multiAccountSwitch: true,
    }),
    { kind: 'handle-active-expired', code: 1001, silent: false },
  )
  assert.deepEqual(
    evaluateAuthErrorAction({
      code: 1000,
      url: '/panel/users/getList',
      requestToken: null,
      activeToken: null,
      hasExplicitToken: false,
      multiAccountSwitch: false,
    }),
    { kind: 'redirect-login', silent: false },
  )
})

test('removeAccountByTokenFromPool 覆盖空/未知 token、非当前 token 及同身份旧 token 冲突场景（Round 3 #2 & #6）', () => {
  const acc1Old = { key: 'id:1', token: 'tok-1-old', userInfo: { id: 1, username: 'admin' }, updatedAt: 1 }
  const acc2 = { key: 'id:2', token: 'tok-2', userInfo: { id: 2, username: 'bob' }, updatedAt: 2 }

  // 1. 空 token 与未知 token 严格无副作用早退
  for (const unknownTok of ['', '   ', 'tok-unknown']) {
    const noop = removeAccountByTokenFromPool({
      pool: [acc1Old, acc2],
      activeToken: 'tok-1-old',
      activeUserInfo: acc1Old.userInfo,
      token: unknownTok,
      multiAccountSwitch: true,
      publicVisitEnabled: true,
    })
    assert.equal(noop.accounts.length, 2)
    assert.equal(noop.nextToken, 'tok-1-old')
    assert.equal(noop.result.removed, null)
    assert.equal(noop.result.wasActive, false)
    assert.equal(noop.result.nextAction, 'stay')
  }

  // 2. 移除池中的非当前账号 token -> 仅删目标、当前激活态不变
  const removeInactive = removeAccountByTokenFromPool({
    pool: [acc1Old, acc2],
    activeToken: 'tok-1-old',
    activeUserInfo: acc1Old.userInfo,
    token: 'tok-2',
    multiAccountSwitch: true,
    publicVisitEnabled: true,
  })
  assert.equal(removeInactive.result.wasActive, false)
  assert.equal(removeInactive.result.nextAction, 'stay')
  assert.equal(removeInactive.result.removed?.token, 'tok-2')
  assert.equal(removeInactive.nextToken, 'tok-1-old')
  assert.deepEqual(removeInactive.accounts.map(a => a.token), ['tok-1-old'])

  // 3. 池中残留同身份旧 token (id:1, tok-1-old)，但活跃态为新 token (id:1, tok-1-new)：
  // 直接按 token 判定必须正确退出 tok-1-new 并接力切号，绝不误判 wasActive=false 卡死
  const conflictRes = removeAccountByTokenFromPool({
    pool: [acc1Old, acc2],
    activeToken: 'tok-1-new',
    activeUserInfo: { id: 1, username: 'admin' },
    token: 'tok-1-new',
    multiAccountSwitch: true,
    publicVisitEnabled: false,
  })
  assert.equal(conflictRes.result.wasActive, true)
  assert.equal(conflictRes.result.removed?.token, 'tok-1-new')
  assert.equal(conflictRes.result.nextAction, 'switched')
  assert.equal(conflictRes.nextToken, 'tok-1-old')
  assert.equal(conflictRes.accounts.length, 2)

  // 同冲突场景在关闭多账号开关时应直接回退登录页
  const conflictOff = removeAccountByTokenFromPool({
    pool: [acc1Old],
    activeToken: 'tok-1-new',
    activeUserInfo: { id: 1, username: 'admin' },
    token: 'tok-1-new',
    multiAccountSwitch: false,
    publicVisitEnabled: false,
  })
  assert.equal(conflictOff.result.wasActive, true)
  assert.equal(conflictOff.result.nextAction, 'login')
  assert.equal(conflictOff.nextToken, null)
})

test('resolvePoolMutationWritePlan 与 shouldClearDiskActiveToken 保障跨标签不覆写不误删 AUTH_TOKEN（Round 3 #1 & #6）', () => {
  // 移除非当前账号：仅写账号池，严禁写 AUTH_TOKEN
  assert.deepEqual(
    resolvePoolMutationWritePlan({
      memoryActiveToken: 'tok-1',
      diskActiveToken: 'tok-1',
      wasActive: false,
      hasRemoved: true,
    }),
    { writePool: true, writeActive: false, shouldSyncFromDisk: false },
  )

  // 他页已切换为 tok-2，本页内存落后为 tok-1 时移除池中非当前账号：只写池并触发从磁盘同步对齐，不覆写 AUTH_TOKEN
  assert.deepEqual(
    resolvePoolMutationWritePlan({
      memoryActiveToken: 'tok-1',
      diskActiveToken: 'tok-2',
      wasActive: false,
      hasRemoved: true,
    }),
    { writePool: true, writeActive: false, shouldSyncFromDisk: true },
  )

  // 他页已全量退出（磁盘为 null），本页内存仍为 tok-1 且未命中池条目：不写盘，但触发同步对齐
  assert.deepEqual(
    resolvePoolMutationWritePlan({
      memoryActiveToken: 'tok-1',
      diskActiveToken: null,
      wasActive: false,
      hasRemoved: false,
    }),
    { writePool: false, writeActive: false, shouldSyncFromDisk: true },
  )

  // 移除磁盘当前激活账号：写池且写 AUTH_TOKEN
  assert.deepEqual(
    resolvePoolMutationWritePlan({
      memoryActiveToken: 'tok-1',
      diskActiveToken: 'tok-1',
      wasActive: true,
      hasRemoved: true,
    }),
    { writePool: true, writeActive: true, shouldSyncFromDisk: false },
  )

  // shouldClearDiskActiveToken：仅当本页与磁盘一致且非空时才允许删 AUTH_TOKEN，绝不误删他页刚登录的新会话
  assert.equal(shouldClearDiskActiveToken('tok-1', 'tok-1'), true)
  assert.equal(shouldClearDiskActiveToken('tok-1', 'tok-2'), false)
  assert.equal(shouldClearDiskActiveToken(null, 'tok-new'), false)
  assert.equal(shouldClearDiskActiveToken(null, null), false)
})

test('removeAccountByIdentityFromPool 覆盖删除池中非当前账号、占位无 id 账号与避免误删同名新号', () => {
  const admin = { key: 'id:1', token: 'tok-admin', userInfo: { id: 1, username: 'admin', name: '管理员', role: 1 }, updatedAt: 1 }
  const lian = { key: 'id:2', token: 'tok-lian', userInfo: { id: 2, username: 'lian', name: 'lian', role: 2 }, updatedAt: 2 }
  const legacyNoId = { key: 'u:olduser', token: 'tok-old', userInfo: { username: 'olduser', name: '旧账号' }, updatedAt: 3 }

  // 1. 删除非当前账号 lian（按 id:2 精准命中），保持当前管理员会话不变
  const delLian = removeAccountByIdentityFromPool({
    pool: [admin, lian],
    activeToken: 'tok-admin',
    activeUserInfo: admin.userInfo,
    identity: { id: 2, username: 'lian' },
    multiAccountSwitch: true,
    publicVisitEnabled: true,
  })
  assert.equal(delLian.result.wasActive, false)
  assert.equal(delLian.result.nextAction, 'stay')
  assert.equal(delLian.result.removed?.token, 'tok-lian')
  assert.deepEqual(delLian.accounts.map(a => a.key), ['id:1'])
  assert.equal(delLian.nextToken, 'tok-admin')

  // 2. 删除旧占位无 id 账号时，兜底按 username 移除
  const delLegacy = removeAccountByIdentityFromPool({
    pool: [admin, legacyNoId],
    activeToken: 'tok-admin',
    activeUserInfo: admin.userInfo,
    identity: { id: 9, username: 'olduser' },
    multiAccountSwitch: true,
    publicVisitEnabled: false,
  })
  assert.equal(delLegacy.result.removed?.token, 'tok-old')
  assert.deepEqual(delLegacy.accounts.map(a => a.key), ['id:1'])

  // 3. 当池中已存在同名但不同 id 的新账号时，删除旧 id 绝不误删新账号
  const newLian = { key: 'id:8', token: 'tok-lian-new', userInfo: { id: 8, username: 'lian', name: '新lian' }, updatedAt: 4 }
  const noWrongDelete = removeAccountByIdentityFromPool({
    pool: [admin, newLian],
    activeToken: 'tok-admin',
    activeUserInfo: admin.userInfo,
    identity: { id: 2, username: 'lian' },
    multiAccountSwitch: true,
    publicVisitEnabled: true,
  })
  assert.equal(noWrongDelete.result.removed, null)
  assert.deepEqual(noWrongDelete.accounts.map(a => a.key), ['id:1', 'id:8'])

  // 4. 删除当前激活账号且池中仍有其他账号时，自动接力切换
  const delSelf = removeAccountByIdentityFromPool({
    pool: [admin, lian],
    activeToken: 'tok-admin',
    activeUserInfo: admin.userInfo,
    identity: { id: 1, username: 'admin' },
    multiAccountSwitch: true,
    publicVisitEnabled: true,
  })
  assert.equal(delSelf.result.wasActive, true)
  assert.equal(delSelf.result.nextAction, 'switched')
  assert.equal(delSelf.nextToken, 'tok-lian')
})

test('updateExistingAccountUserInPool 仅更新池中仍存在的账号资料，绝不复活已移除账号', () => {
  const admin = { key: 'id:1', token: 'tok-admin', userInfo: { id: 1, username: 'admin', name: '管理员', role: 1 }, updatedAt: 1 }
  const testAcc = { key: 'u:test', token: 'tok-test', userInfo: { username: 'test', name: 'test', role: 2 }, updatedAt: 2 }

  // 原地刷新 test 的服务端最新资料与 id 键
  const updated = updateExistingAccountUserInPool({
    pool: [admin, testAcc],
    token: 'tok-test',
    userInfo: { id: 5, username: 'test', name: '测试管理员', role: 1 },
    now: 99,
  })
  assert.equal(updated.changed, true)
  assert.equal(updated.accounts[1].key, 'id:5')
  assert.equal(updated.accounts[1].userInfo.name, '测试管理员')
  assert.equal(updated.accounts[1].userInfo.role, 1)

  // 数据无变化时返回 changed: false
  const noopSame = updateExistingAccountUserInPool({
    pool: updated.accounts,
    token: 'tok-test',
    userInfo: { id: 5, username: 'test', name: '测试管理员', role: 1 },
    now: 100,
  })
  assert.equal(noopSame.changed, false)

  // 已不在池中的旧 token 绝不插回复活
  const noRevive = updateExistingAccountUserInPool({
    pool: [admin],
    token: 'tok-lian-removed',
    userInfo: { id: 2, username: 'lian', name: 'lian', role: 2 },
    now: 101,
  })
  assert.equal(noRevive.changed, false)
  assert.deepEqual(noRevive.accounts.map(a => a.key), ['id:1'])
})
