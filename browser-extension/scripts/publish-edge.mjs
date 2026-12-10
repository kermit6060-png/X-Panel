import { existsSync, readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = dirname(fileURLToPath(import.meta.url))
const defaultZipPath = resolve(__dirname, '..', '..', 'public', 'ange-panel-extension.zip')

const API_BASE = 'https://api.addons.microsoftedge.microsoft.com/v1'
const POLL_INTERVAL_MS = 3000
const POLL_MAX_ATTEMPTS = 60

const productId = (process.env.EDGE_PRODUCT_ID || '').trim()
const clientId = (process.env.EDGE_CLIENT_ID || '').trim()
const apiKey = (process.env.EDGE_API_KEY || '').trim()
const zipPath = (process.env.EDGE_ZIP_PATH || defaultZipPath).trim()
const releaseTag = (process.env.EDGE_RELEASE_TAG || '').trim()
const defaultNotes = releaseTag
  ? `Automated release ${releaseTag} via GitHub Actions. No new permissions added.`
  : 'Automated release via GitHub Actions. No new permissions added.'
const notes = (process.env.EDGE_NOTES || defaultNotes).trim()

if (!productId || !clientId || !apiKey) {
  console.log('[Edge Publish] Skipped: EDGE_PRODUCT_ID / EDGE_CLIENT_ID / EDGE_API_KEY not configured.')
  process.exit(0)
}

if (!existsSync(zipPath)) {
  console.error(`[Edge Publish] Zip package not found: ${zipPath}`)
  process.exit(1)
}

function authHeaders(extra = {}) {
  return {
    'Authorization': `ApiKey ${apiKey}`,
    'X-ClientID': clientId,
    ...extra,
  }
}

function extractOperationId(locationHeader) {
  const raw = (locationHeader || '').trim()
  if (!raw)
    return ''
  const withoutQuery = raw.split('?')[0].replace(/\/+$/, '')
  const segments = withoutQuery.split('/')
  return (segments[segments.length - 1] || '').trim()
}

function sleep(ms) {
  return new Promise(resolve => setTimeout(resolve, ms))
}

async function readResponsePayload(res) {
  const text = await res.text().catch(() => '')
  if (!text)
    return { text: '', json: null }
  try {
    return { text, json: JSON.parse(text) }
  }
  catch {
    return { text, json: null }
  }
}

function buildAuthHint(status) {
  if (status === 401 || status === 403)
    return ' (Hint: Edge Publish API v1.1 keys expire every 72 days; regenerate EDGE_API_KEY in Partner Center if expired.)'
  return ''
}

async function uploadPackage() {
  const zipBuffer = readFileSync(zipPath)
  const url = `${API_BASE}/products/${encodeURIComponent(productId)}/submissions/draft/package`
  const res = await fetch(url, {
    method: 'POST',
    headers: authHeaders({
      'Content-Type': 'application/zip',
    }),
    body: zipBuffer,
  })
  const { text, json } = await readResponsePayload(res)
  if (!res.ok) {
    throw new Error(`Package upload failed (${res.status}): ${text || res.statusText}${buildAuthHint(res.status)}`)
  }
  const operationId = extractOperationId(res.headers.get('location') || json?.id || '')
  console.log(`[Edge Publish] Package upload accepted (${res.status}), operationId=${operationId || '(none)'}`)
  return operationId
}

async function pollOperation(kind, operationId) {
  if (!operationId)
    return null
  const path = kind === 'upload'
    ? `/products/${encodeURIComponent(productId)}/submissions/draft/package/operations/${encodeURIComponent(operationId)}`
    : `/products/${encodeURIComponent(productId)}/submissions/operations/${encodeURIComponent(operationId)}`
  const url = `${API_BASE}${path}`

  for (let attempt = 1; attempt <= POLL_MAX_ATTEMPTS; attempt++) {
    const res = await fetch(url, {
      method: 'GET',
      headers: authHeaders(),
    })
    const { text, json } = await readResponsePayload(res)
    if (!res.ok) {
      throw new Error(`Check ${kind} status failed (${res.status}): ${text || res.statusText}${buildAuthHint(res.status)}`)
    }
    const status = String(json?.status || '').trim()
    const normalized = status.toLowerCase()
    if (normalized === 'succeeded') {
      console.log(`[Edge Publish] ${kind} operation succeeded (attempt ${attempt}): ${text}`)
      return json
    }
    if (normalized === 'failed') {
      throw new Error(`${kind} operation failed: ${text}`)
    }
    console.log(`[Edge Publish] Waiting for ${kind} operation (${attempt}/${POLL_MAX_ATTEMPTS}), status=${status || 'unknown'}...`)
    if (attempt < POLL_MAX_ATTEMPTS)
      await sleep(POLL_INTERVAL_MS)
  }

  throw new Error(`Timed out waiting for ${kind} operation ${operationId} after ${POLL_MAX_ATTEMPTS} attempts`)
}

async function publishSubmission() {
  const url = `${API_BASE}/products/${encodeURIComponent(productId)}/submissions`
  const res = await fetch(url, {
    method: 'POST',
    headers: authHeaders({
      'Content-Type': 'application/json',
    }),
    body: JSON.stringify({ notes }),
  })
  const { text, json } = await readResponsePayload(res)
  if (!res.ok) {
    throw new Error(`Publish submission failed (${res.status}): ${text || res.statusText}${buildAuthHint(res.status)}`)
  }
  const operationId = extractOperationId(res.headers.get('location') || json?.id || '')
  console.log(`[Edge Publish] Submission accepted (${res.status}), operationId=${operationId || '(none)'}`)
  return operationId
}

async function main() {
  console.log(`[Edge Publish] Starting automated upload & publish for product ${productId}...`)
  const uploadOpId = await uploadPackage()
  await pollOperation('upload', uploadOpId)
  const publishOpId = await publishSubmission()
  await pollOperation('publish', publishOpId)
  console.log(`[Edge Publish] Submitted to Microsoft Edge Add-ons review successfully (product ${productId}).`)
}

main().catch((err) => {
  console.error('[Edge Publish] Error:', err)
  process.exit(1)
})
