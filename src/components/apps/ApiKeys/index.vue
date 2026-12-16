<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { NAlert, NButton, NForm, NFormItem, NInput, NRadioButton, NRadioGroup, NTag, useDialog, useMessage } from 'naive-ui'
import { useI18n } from 'vue-i18n'
import type { ApiKeyItem } from '@/api/panel/apiKeys'
import { createApiKey, deleteApiKey, listApiKeys } from '@/api/panel/apiKeys'

const { t } = useI18n()
const ms = useMessage()
const dialog = useDialog()

const list = ref<ApiKeyItem[]>([])
const loading = ref(false)
const creating = ref(false)
const newName = ref('')
const newScope = ref<'read' | 'write'>('write')
const createdKey = ref('')


async function load() {
  loading.value = true
  try {
    const res = await listApiKeys<{ list: ApiKeyItem[], count: number }>()
    list.value = res?.data?.list || []
  }
  catch {
    ms.error(t('apps.apiKeys.loadFailed'))
  }
  finally {
    loading.value = false
  }
}

async function create() {
  if (!newName.value.trim()) {
    ms.warning(t('apps.apiKeys.nameRequired'))
    return
  }
  creating.value = true
  try {
    const res = await createApiKey<{ apiKey: string }>(newName.value.trim(), newScope.value)
    createdKey.value = res?.data?.apiKey || ''
    newName.value = ''
    await load()
  }
  catch {
    ms.error(t('apps.apiKeys.createFailed'))
  }
  finally {
    creating.value = false
  }
}

async function copyCreated() {
  try {
    await navigator.clipboard.writeText(createdKey.value)
    ms.success(t('apps.apiKeys.copied'))
  }
  catch {
    ms.warning(t('apps.apiKeys.copyManually'))
  }
}

function confirmDelete(item: ApiKeyItem) {
  dialog.warning({
    title: t('apps.apiKeys.revokeTitle'),
    content: t('apps.apiKeys.revokeContent', { name: item.name }),
    positiveText: t('apps.apiKeys.revoke'),
    negativeText: t('common.cancel'),
    onPositiveClick: async () => {
      try {
        await deleteApiKey(item.id)
        ms.success(t('apps.apiKeys.revoked'))
        await load()
      }
      catch {
        ms.error(t('apps.apiKeys.revokeFailed'))
      }
    },
  })
}

function formatTime(v: string | null) {
  if (!v)
    return t('apps.apiKeys.neverUsed')
  return new Date(v).toLocaleString()
}

onMounted(load)
</script>

<template>
  <div class="sp-api-keys">
    <p class="sp-api-keys-desc">
      {{ $t('apps.apiKeys.desc') }}
    </p>

    <NAlert v-if="createdKey" type="warning" class="sp-api-keys-created">
      <div>{{ $t('apps.apiKeys.createdHint') }}</div>
      <div class="sp-api-keys-created-row">
        <code>{{ createdKey }}</code>
        <NButton size="small" @click="copyCreated">
          {{ $t('apps.apiKeys.copy') }}
        </NButton>
        <NButton size="small" quaternary @click="createdKey = ''">
          {{ $t('apps.apiKeys.close') }}
        </NButton>
      </div>
    </NAlert>

    <NForm label-placement="top" class="sp-api-keys-form">
      <NFormItem :label="$t('apps.apiKeys.name')">
        <NInput v-model:value="newName" :placeholder="$t('apps.apiKeys.namePlaceholder')" maxlength="64" />
      </NFormItem>
      <NFormItem :label="$t('apps.apiKeys.scope')">
        <NRadioGroup v-model:value="newScope">
          <NRadioButton value="write">{{ $t('apps.apiKeys.scopeWriteShort') }}</NRadioButton>
          <NRadioButton value="read">{{ $t('apps.apiKeys.scopeReadShort') }}</NRadioButton>
        </NRadioGroup>
        <div class="scope-hint">
          {{ newScope === 'write' ? $t('apps.apiKeys.scopeWrite') : $t('apps.apiKeys.scopeRead') }}
        </div>
      </NFormItem>
      <NButton type="primary" :loading="creating" @click="create">
        {{ $t('apps.apiKeys.create') }}
      </NButton>
    </NForm>

    <div v-if="!loading && list.length === 0" class="sp-api-keys-empty">
      {{ $t('apps.apiKeys.empty') }}
    </div>
    <div v-for="item in list" :key="item.id" class="sp-api-keys-item">
      <div class="sp-api-keys-item-main">
        <span class="sp-api-keys-item-name">{{ item.name }}</span>
        <NTag size="small" :type="item.scope === 'write' ? 'warning' : 'info'">
          {{ item.scope === 'write' ? $t('apps.apiKeys.scopeWriteShort') : $t('apps.apiKeys.scopeReadShort') }}
        </NTag>
        <code class="sp-api-keys-item-prefix">{{ item.keyPrefix }}…</code>
      </div>
      <div class="sp-api-keys-item-sub">
        {{ $t('apps.apiKeys.lastUsed') }}：{{ formatTime(item.lastUsedAt) }}
      </div>
      <NButton size="small" type="error" quaternary @click="confirmDelete(item)">
        {{ $t('apps.apiKeys.revoke') }}
      </NButton>
    </div>
  </div>
</template>

<style scoped>
.sp-api-keys {
  max-width: 560px;
}

.sp-api-keys-desc {
  margin: 0 0 16px;
  opacity: 0.75;
  line-height: 1.6;
}

.sp-api-keys-created {
  margin-bottom: 16px;
}

.sp-api-keys-created-row {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 8px;
  flex-wrap: wrap;
}

.sp-api-keys-created-row code {
  word-break: break-all;
}

.sp-api-keys-form {
  margin-bottom: 20px;
}

.sp-api-keys-empty {
  opacity: 0.6;
  padding: 12px 0;
}

.sp-api-keys-item {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 10px 0;
  border-top: 1px solid rgba(128, 128, 128, 0.2);
}

.sp-api-keys-item-main {
  display: flex;
  align-items: center;
  gap: 8px;
  flex: 1;
  min-width: 0;
  flex-wrap: wrap;
}

.sp-api-keys-item-name {
  font-weight: 600;
}

.sp-api-keys-item-prefix {
  opacity: 0.7;
}

.sp-api-keys-item-sub {
  opacity: 0.65;
  font-size: 12px;
  white-space: nowrap;
}
.scope-hint {
  margin-top: 6px;
  font-size: 12.5px;
  opacity: 0.65;
}
</style>
