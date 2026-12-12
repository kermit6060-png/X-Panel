import { strFromU8, unzipSync, zipSync, strToU8 } from 'fflate'
import { describe, expect, test } from 'vitest'
import { callApi, createTestApp, createTestEnv } from './helpers'

describe('panel backup', () => {
  test('zip export and import round-trip, and a JSON file import appends', async () => {
    const env = createTestEnv()
    const app = createTestApp()
    const login = await callApi(app, env, '/api/login', { body: { username: 'admin', password: 'admin' } })
    const token = login.json.data.token as string
    await callApi(app, env, '/api/panel/itemIcon/importOverwrite', {
      token,
      body: {
        groups: [{
          title: 'Saved',
          groupType: 'website',
          isPrivate: false,
          items: [{ title: 'One', url: 'https://one.example', icon: { itemType: 2, src: 'https://one.example/a.png' } }],
        }],
      },
    })
    await callApi(app, env, '/api/panel/userConfig/set', {
      token,
      body: { panel: { cleanCanvasMode: true }, searchEngine: { name: 'google' } },
    })

    const exported = await app.request('/api/panel/backup/export', { method: 'POST', headers: { token } }, env)
    expect(exported.status).toBe(200)
    expect(exported.headers.get('content-type')).toContain('application/zip')
    expect(exported.headers.get('content-disposition')).toContain('XPanel-Backup')
    const zipBytes = new Uint8Array(await exported.arrayBuffer())
    const files = unzipSync(zipBytes)
    const manifest = JSON.parse(strFromU8(files['backup.json']))
    expect(manifest.format).toBe('x-panel-backup')
    expect(manifest.icons[0].title).toBe('Saved')
    expect(manifest.icons[0].children[0].url).toBe('https://one.example')
    expect(manifest.userConfig.panel.cleanCanvasMode).toBe(true)

    const jsonExport = await callApi(app, env, '/api/panel/backup/export?format=json', { token, body: {} })
    expect(jsonExport.json.code).toBe(0)
    expect(jsonExport.json.data.format).toBe('x-panel-backup')
    expect(jsonExport.json.data.icons[0].title).toBe('Saved')

    await callApi(app, env, '/api/panel/itemIcon/importOverwrite', {
      token,
      body: { groups: [{ title: 'Temp', groupType: 'website', items: [] }] },
    })

    const form = new FormData()
    form.append('file', new Blob([zipBytes], { type: 'application/zip' }), 'backup.zip')
    form.append('mode', 'overwrite')
    form.append('importIcons', 'true')
    form.append('importStyle', 'true')
    const imported = await app.request('/api/panel/backup/import', { method: 'POST', headers: { token }, body: form }, env)
    const importedJson = await imported.json() as { code: number, data: { groups: number, items: number, styleRestored: boolean } }
    expect(imported.status).toBe(200)
    expect(importedJson.code).toBe(0)
    expect(importedJson.data.groups).toBe(1)
    expect(importedJson.data.items).toBe(1)
    expect(importedJson.data.styleRestored).toBe(true)
    const restored = await callApi(app, env, '/api/panel/itemIconGroup/getList', { token, body: {} })
    expect(restored.json.data.list.map((group: { title: string }) => group.title)).toEqual(['Saved'])
    const style = await callApi(app, env, '/api/panel/userConfig/get', { token, body: {} })
    expect(style.json.data.panel.cleanCanvasMode).toBe(true)

    const extra = {
      format: 'x-panel-backup',
      version: 2,
      icons: [{ title: 'JsonGroup', groupType: 'webpage', children: [{ title: 'Page', url: 'https://page.example', icon: { itemType: 2, src: '' } }] }],
    }
    const jsonZip = zipSync({ 'backup.json': strToU8(JSON.stringify(extra)) })
    const appendForm = new FormData()
    appendForm.append('file', new Blob([jsonZip], { type: 'application/json' }), 'extra.json')
    appendForm.append('mode', 'append')
    appendForm.append('importIcons', 'true')
    appendForm.append('importStyle', 'false')
    const appended = await app.request('/api/panel/backup/import', { method: 'POST', headers: { token }, body: appendForm }, env)
    const appendedJson = await appended.json() as { code: number, data: { groups: number } }
    expect(appendedJson.code).toBe(0)
    expect(appendedJson.data.groups).toBe(1)
    const both = await callApi(app, env, '/api/panel/itemIconGroup/getList', { token, body: {} })
    const names = both.json.data.list.map((group: { title: string }) => group.title)
    expect(names).toContain('Saved')
    expect(names).toContain('JsonGroup')
  })

  test('import uploads zip icon files to R2, append dedupes, export carries files', async () => {
    const env = createTestEnv()
    const app = createTestApp()
    const login = await callApi(app, env, '/api/login', { body: { username: 'admin', password: 'admin' } })
    const token = login.json.data.token as string
    const png = new Uint8Array([0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 1, 2, 3])
    const manifest = {
      format: 'x-panel-backup',
      version: 2,
      icons: [{
        title: 'Homelab',
        groupType: 'website',
        children: [
          { title: 'Tailscale', url: 'https://ts.example', icon: { itemType: 2, src: '/uploads/2026/12/12/abc.png' } },
          { title: 'Plain', url: 'https://plain.example', icon: { itemType: 1, text: 'P' } },
        ],
      }],
      files: [{ zipPath: 'uploads/2026/12/12/abc.png', publicUrl: '/uploads/2026/12/12/abc.png', fileName: 'abc.png', ext: '.png', fileType: 'icon' }],
    }
    const zipBytes = zipSync({
      'backup.json': strToU8(JSON.stringify(manifest)),
      'uploads/2026/12/12/abc.png': png,
      'uploads/2026/12/12/evil.exe': png,
      '../uploads/escape.png': png,
    })
    const importOnce = async (mode: string) => {
      const form = new FormData()
      form.append('file', new Blob([zipBytes], { type: 'application/zip' }), 'backup.zip')
      form.append('mode', mode)
      form.append('importIcons', 'true')
      form.append('importStyle', 'false')
      const res = await app.request('/api/panel/backup/import', { method: 'POST', headers: { token }, body: form }, env)
      return await res.json() as { code: number, data: { groups: number, items: number, skippedItems: number, files: number } }
    }

    const first = await importOnce('overwrite')
    expect(first.code).toBe(0)
    expect(first.data.items).toBe(2)
    expect(first.data.files).toBe(1)
    expect(env.bucket.objects.has('uploads/2026/12/12/abc.png')).toBe(true)
    expect(env.bucket.objects.has('uploads/2026/12/12/evil.exe')).toBe(false)
    const served = await app.request('/uploads/2026/12/12/abc.png', {}, env)
    expect(served.status).toBe(200)

    const second = await importOnce('append')
    expect(second.code).toBe(0)
    expect(second.data.items).toBe(0)
    expect(second.data.skippedItems).toBe(2)
    const groups = await callApi(app, env, '/api/panel/itemIconGroup/getList', { token, body: {} })
    expect(groups.json.data.list.map((group: { title: string }) => group.title)).toEqual(['Homelab'])

    const exported = await app.request('/api/panel/backup/export', { method: 'POST', headers: { token } }, env)
    const outFiles = unzipSync(new Uint8Array(await exported.arrayBuffer()))
    expect(outFiles['uploads/2026/12/12/abc.png']).toBeDefined()
    const outManifest = JSON.parse(strFromU8(outFiles['backup.json']))
    expect(outManifest.files).toHaveLength(1)
    expect(outManifest.files[0].zipPath).toBe('uploads/2026/12/12/abc.png')
  })

  test('overwrite import auto-cleans old rows and orphan R2 files', async () => {
    const env = createTestEnv()
    const app = createTestApp()
    const login = await callApi(app, env, '/api/login', { body: { username: 'admin', password: 'admin' } })
    const token = login.json.data.token as string
    const png = new Uint8Array([0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 1])
    const makeZip = (group: string, file: string) => zipSync({
      'backup.json': strToU8(JSON.stringify({
        format: 'x-panel-backup',
        version: 2,
        icons: [{
          title: group,
          groupType: 'website',
          children: [{ title: 'X', url: 'https://x.example', icon: { itemType: 2, src: `/uploads/2026/12/12/${file}` } }],
        }],
      })),
      [`uploads/2026/12/12/${file}`]: png,
    })
    const importZip = async (zipBytes: Uint8Array) => {
      const form = new FormData()
      form.append('file', new Blob([zipBytes], { type: 'application/zip' }), 'backup.zip')
      form.append('mode', 'overwrite')
      form.append('importIcons', 'true')
      form.append('importStyle', 'false')
      const res = await app.request('/api/panel/backup/import', { method: 'POST', headers: { token }, body: form }, env)
      return await res.json() as { code: number }
    }
    expect((await importZip(makeZip('Old', 'old.png'))).code).toBe(0)
    expect(env.bucket.objects.has('uploads/2026/12/12/old.png')).toBe(true)
    expect((await importZip(makeZip('New', 'new.png'))).code).toBe(0)
    // cleanup runs inline without executionCtx in tests; give it a tick anyway
    await new Promise(resolve => setTimeout(resolve, 50))
    expect(env.bucket.objects.has('uploads/2026/12/12/old.png')).toBe(false)
    expect(env.bucket.objects.has('uploads/2026/12/12/new.png')).toBe(true)
    const groups = await callApi(app, env, '/api/panel/itemIconGroup/getList', { token, body: {} })
    expect(groups.json.data.list.map((group: { title: string }) => group.title)).toEqual(['New'])
    const counts = env.sqlite.prepare(
      'SELECT (SELECT COUNT(*) FROM item_icon) AS items, (SELECT COUNT(*) FROM item_icon_group) AS groups',
    ).get() as { items: number, groups: number }
    expect(counts).toEqual({ items: 1, groups: 1 })
  })
})
