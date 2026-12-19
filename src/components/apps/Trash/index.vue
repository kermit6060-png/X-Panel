<script setup lang="ts">
// v3.5 #35：系统设置里的「回收站」入口（原来只能从 AI 对话 / Ctrl+K 命令面板进入，找不到）。
// 列出最近 30 天删除的站，可以恢复；彻底删除仍在完整的「待整理 / 回收站」窗口里（仅管理员，二次确认）。
import { onMounted, ref } from 'vue'
import { NButton, useMessage } from 'naive-ui'
import type { TrashEntry } from '@/components/smart/api-smart'
import { smartRestore, smartTrash } from '@/components/smart/api-smart'
import { emitItemsChanged } from '@/utils/panelSync'

const ms = useMessage()
const list = ref<TrashEntry[]>([])
const loading = ref(false)
const failed = ref(false)
const restoring = ref<number | null>(null)

async function load() {
  loading.value = true
  failed.value = false
  try {
    const r: any = await smartTrash()
    list.value = r?.code === 0 ? (r.data ?? []) : []
    failed.value = r?.code !== 0
  }
  catch {
    failed.value = true
  }
  finally {
    loading.value = false
  }
}

async function restore(id: number) {
  if (restoring.value !== null)
    return
  restoring.value = id
  try {
    const r: any = await smartRestore([id])
    if (r?.code === 0 && r.data?.restored) {
      ms.success('已恢复')
      list.value = list.value.filter(x => x.itemId !== id)
      emitItemsChanged({ reason: 'trash-restore' })
    }
    else {
      ms.warning(r?.msg || '恢复失败')
    }
  }
  catch {}
  finally {
    restoring.value = null
  }
}

function openFull() {
  window.dispatchEvent(new CustomEvent('xpanel:tidy-open', { detail: { tab: 'trash' } }))
}

function timeOf(ms: number) {
  const d = new Date(ms)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getMonth() + 1}/${d.getDate()} ${p(d.getHours())}:${p(d.getMinutes())}`
}

onMounted(load)
</script>

<template>
  <div class="sp-trash-app">
    <p class="sp-trash-tip">
      删除的站会在这里保留 30 天，可以随时恢复。也可以在 AI 对话里说「打开回收站」，或按 Ctrl+K 输入「回收站」。
    </p>
    <div class="sp-trash-actions">
      <NButton size="small" :loading="loading" @click="load">
        刷新
      </NButton>
      <NButton size="small" secondary @click="openFull">
        打开完整的待整理 / 回收站
      </NButton>
    </div>
    <div v-if="loading && !list.length" class="sp-trash-empty">
      加载中…
    </div>
    <div v-else-if="failed" class="sp-trash-empty">
      回收站暂时读不出来（可能服务器较慢），点「刷新」再试。
    </div>
    <div v-else-if="!list.length" class="sp-trash-empty">
      回收站是空的。
    </div>
    <div v-for="x in list" v-else :key="x.itemId" class="sp-trash-row">
      <div class="sp-trash-main">
        <div class="sp-trash-title">
          {{ x.title || x.url }}
        </div>
        <div class="sp-trash-sub">
          {{ x.url }} · {{ x.reason }} · {{ timeOf(x.deletedAt) }}
        </div>
      </div>
      <NButton size="tiny" :loading="restoring === x.itemId" :disabled="restoring !== null && restoring !== x.itemId" @click="restore(x.itemId)">
        恢复
      </NButton>
    </div>
  </div>
</template>

<style scoped>
.sp-trash-app { display: flex; flex-direction: column; gap: 10px; }
.sp-trash-tip { font-size: 13px; opacity: .8; margin: 0; }
.sp-trash-actions { display: flex; gap: 8px; }
.sp-trash-empty { padding: 24px 0; text-align: center; opacity: .7; font-size: 13px; }
.sp-trash-row { display: flex; align-items: center; gap: 10px; padding: 8px 0; border-bottom: 1px solid rgba(127, 127, 127, .15); }
.sp-trash-main { flex: 1; min-width: 0; }
.sp-trash-title { font-size: 14px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.sp-trash-sub { font-size: 12px; opacity: .65; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
</style>
