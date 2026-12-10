import { afterEach, describe, expect, test, vi } from 'vitest'
import { callApi, createTestApp, createTestEnv } from './helpers'

async function adminToken(app: ReturnType<typeof createTestApp>, env: ReturnType<typeof createTestEnv>) {
  const login = await callApi(app, env, '/api/login', { body: { username: 'admin', password: 'admin' } })
  expect(login.json.code).toBe(0)
  return login.json.data.token as string
}

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('panel item generateDescription', () => {
  test('workers-ai 生成描述：读 aiConfig、调 BaseURL、返回 description', async () => {
    const env = createTestEnv()
    const app = createTestApp()
    const token = await adminToken(app, env)
    const saved = await callApi(app, env, '/api/system/moduleConfig/save', {
      token,
      body: {
        name: 'aiConfig',
        value: {
          provider: 'workers-ai',
          apiKey: 'test-token',
          baseUrl: 'https://api.cloudflare.com/client/v4/accounts/acct123/ai/run/@cf/google/gemma-4-26b-a4b-it',
          model: '@cf/google/gemma-4-26b-a4b-it',
        },
      },
    })
    expect(saved.json.code).toBe(0)

    const fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
      expect(url).toBe('https://api.cloudflare.com/client/v4/accounts/acct123/ai/run/@cf/google/gemma-4-26b-a4b-it')
      const headers = new Headers(init?.headers)
      expect(headers.get('Authorization')).toBe('Bearer test-token')
      const payload = JSON.parse(String(init?.body ?? '{}'))
      expect(payload.messages[0].role).toBe('user')
      expect(payload.messages[0].content).toContain('https://example.com')
      expect(payload.messages[0].content).toContain('Example')
      // Gemma 4 是推理模型：关掉思考，否则首 call 超过 30 秒超时（2026-12-10 实测）。
      expect(payload.chat_template_kwargs).toEqual({ enable_thinking: false })
      expect(payload.max_tokens).toBe(256)
      return jsonResponse({ result: { response: '  示例网站的中文描述  ' } })
    })
    vi.stubGlobal('fetch', fetchMock)

    const res = await callApi(app, env, '/api/panel/item/generateDescription', {
      token,
      body: { url: 'https://example.com', title: 'Example' },
    })
    expect(res.json.code).toBe(0)
    expect(res.json.data.description).toBe('示例网站的中文描述')
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  test('workers-ai Gemma 4：REST 返回是 result.choices（2026-12-11 调试 Worker 原样回显的真实形状）', async () => {
    const env = createTestEnv()
    const app = createTestApp()
    const token = await adminToken(app, env)
    await callApi(app, env, '/api/system/moduleConfig/save', {
      token,
      body: {
        name: 'aiConfig',
        value: {
          provider: 'workers-ai',
          apiKey: 'test-token',
          baseUrl: 'https://api.cloudflare.com/client/v4/accounts/acct123/ai/run/@cf/google/gemma-4-26b-a4b-it',
          model: '@cf/google/gemma-4-26b-a4b-it',
        },
      },
    })
    // Gemma 4 走 REST /ai/run/ 时，choices 包在 result 里（chat.completion），
    // 不是顶层 choices，也不是 result.response；只读后两种会误报“未返回描述”。
    const fetchMock = vi.fn(async () => jsonResponse({
      result: {
        object: 'chat.completion',
        choices: [{ message: { content: '  Gemma 生成的描述  ' }, finish_reason: 'stop' }],
      },
      success: true,
    }))
    vi.stubGlobal('fetch', fetchMock)

    const res = await callApi(app, env, '/api/panel/item/generateDescription', {
      token,
      body: { url: 'https://example.com', title: 'Example' },
    })
    expect(res.json.code).toBe(0)
    expect(res.json.data.description).toBe('Gemma 生成的描述')
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  test('workers-ai：顶层 choices 形状也要能解析', async () => {
    const env = createTestEnv()
    const app = createTestApp()
    const token = await adminToken(app, env)
    await callApi(app, env, '/api/system/moduleConfig/save', {
      token,
      body: {
        name: 'aiConfig',
        value: {
          provider: 'workers-ai',
          apiKey: 'test-token',
          baseUrl: 'https://api.cloudflare.com/client/v4/accounts/acct123/ai/run/@cf/google/gemma-4-26b-a4b-it',
          model: '@cf/google/gemma-4-26b-a4b-it',
        },
      },
    })
    const fetchMock = vi.fn(async () => jsonResponse({ choices: [{ message: { content: '  Gemma 生成的描述  ' } }] }))
    vi.stubGlobal('fetch', fetchMock)

    const res = await callApi(app, env, '/api/panel/item/generateDescription', {
      token,
      body: { url: 'https://example.com', title: 'Example' },
    })
    expect(res.json.code).toBe(0)
    expect(res.json.data.description).toBe('Gemma 生成的描述')
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  test('openai 兼容：调 baseUrl/chat/completions、解析 choices', async () => {
    const env = createTestEnv()
    const app = createTestApp()
    const token = await adminToken(app, env)
    await callApi(app, env, '/api/system/moduleConfig/save', {
      token,
      body: {
        name: 'aiConfig',
        value: { provider: 'openai', apiKey: 'sk-test', baseUrl: 'https://api.example.com/v1', model: 'auto' },
      },
    })
    const fetchMock = vi.fn(async (url: string) => {
      expect(url).toBe('https://api.example.com/v1/chat/completions')
      return jsonResponse({ choices: [{ message: { content: 'OpenAI 生成的描述' } }] })
    })
    vi.stubGlobal('fetch', fetchMock)

    const res = await callApi(app, env, '/api/panel/item/generateDescription', {
      token,
      body: { url: 'https://example.com', title: '' },
    })
    expect(res.json.code).toBe(0)
    expect(res.json.data.description).toBe('OpenAI 生成的描述')
  })

  test('网址和标题都空时报参数错误', async () => {
    const env = createTestEnv()
    const app = createTestApp()
    const token = await adminToken(app, env)
    const fetchMock = vi.fn(async () => jsonResponse({}))
    vi.stubGlobal('fetch', fetchMock)

    const res = await callApi(app, env, '/api/panel/item/generateDescription', {
      token,
      body: { url: '', title: '' },
    })
    expect(res.json.code).toBe(-1)
    expect(fetchMock).not.toHaveBeenCalled()
  })

  test('未配 AI 时默认走局域网 FREE 网关，Worker 直接给明确提示、不发起请求', async () => {
    const env = createTestEnv()
    const app = createTestApp()
    const token = await adminToken(app, env)
    const fetchMock = vi.fn(async () => jsonResponse({}))
    vi.stubGlobal('fetch', fetchMock)

    const res = await callApi(app, env, '/api/panel/item/generateDescription', {
      token,
      body: { url: 'https://example.com', title: 'Example' },
    })
    expect(res.json.code).toBe(-1)
    expect(res.json.msg).toContain('局域网')
    expect(fetchMock).not.toHaveBeenCalled()
  })

  test('未登录时拒绝', async () => {
    const env = createTestEnv()
    const app = createTestApp()
    const res = await callApi(app, env, '/api/panel/item/generateDescription', {
      body: { url: 'https://example.com', title: 'Example' },
    })
    expect(res.json.code).toBe(1000)
  })
})
