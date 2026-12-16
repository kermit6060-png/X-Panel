<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { NButton, NForm, NFormItem, NInput, NSelect, useMessage } from 'naive-ui'
import { useI18n } from 'vue-i18n'
import { getValueByName, save } from '@/api/system/moduleConfig'

const { t } = useI18n()
const ms = useMessage()

interface AIConfig {
  provider: string
  apiKey: string
  baseUrl: string
  model: string
}

const providerOptions = [
  { label: 'Cloudflare Workers AI (推荐)', value: 'workers-ai' },
  { label: 'Google Gemini', value: 'gemini' },
  { label: 'OpenAI 兼容', value: 'openai' },
]

const config = ref<AIConfig>({
  provider: 'workers-ai',
  apiKey: '',
  baseUrl: 'http://192.168.1.60:3001/v1',
  model: 'auto',
})

const loading = ref(false)
const saving = ref(false)

async function loadConfig() {
  loading.value = true
  try {
    const res = await getValueByName<AIConfig>('aiConfig')
    const data = res?.data
    if (data) {
      if (data.provider)
        config.value.provider = data.provider
      if (data.apiKey !== undefined)
        config.value.apiKey = data.apiKey
      if (data.baseUrl)
        config.value.baseUrl = data.baseUrl
      if (data.model)
        config.value.model = data.model
    }
  }
  catch {
    // 使用默认值
  }
  finally {
    loading.value = false
  }
}

async function saveConfig() {
  saving.value = true
  try {
    await save('aiConfig', config.value)
    ms.success(t('apps.aiSettings.saveSuccess'))
  }
  catch {
    ms.error(t('apps.aiSettings.saveFailed'))
  }
  finally {
    saving.value = false
  }
}

function handleProviderChange() {
  // 根据提供商切换默认模型
  if (config.value.provider === 'workers-ai' && !config.value.model) {
    config.value.model = '@cf/google/gemma-4-26b-a4b-it'
  }
  else if (config.value.provider === 'gemini' && !config.value.model) {
    config.value.model = 'gemini-2.0-flash'
  }
  else if (config.value.provider === 'openai' && !config.value.model) {
    config.value.model = 'auto'
  }
}

onMounted(() => {
  loadConfig()
})
</script>

<template>
  <div class="sp-ai-settings">
    <NForm label-placement="top">
      <NFormItem :label="$t('apps.aiSettings.provider')">
        <NSelect
          v-model:value="config.provider"
          :options="providerOptions"
          @update:value="handleProviderChange"
        />
      </NFormItem>

      <NFormItem
        v-if="config.provider === 'workers-ai'"
        :label="$t('apps.aiSettings.workersAiModel')"
      >
        <NInput v-model:value="config.model" placeholder="@cf/google/gemma-4-26b-a4b-it" />
        <template #feedback>
          {{ $t('apps.aiSettings.workersAiModelHint') }}
        </template>
      </NFormItem>

      <NFormItem
        v-if="config.provider === 'gemini'"
        :label="$t('apps.aiSettings.model')"
      >
        <NInput v-model:value="config.model" placeholder="gemini-2.0-flash" />
      </NFormItem>

      <NFormItem
        v-if="config.provider === 'openai'"
        :label="$t('apps.aiSettings.model')"
      >
        <NInput v-model:value="config.model" placeholder="auto" />
      </NFormItem>

      <NFormItem :label="$t('apps.aiSettings.apiKey')">
        <NInput
          v-model:value="config.apiKey"
          type="password"
          show-password-on="click"
          :placeholder="$t('apps.aiSettings.apiKeyPlaceholder')"
        />
      </NFormItem>

      <NFormItem :label="$t('apps.aiSettings.baseUrl')">
        <NInput
          v-model:value="config.baseUrl"
          :placeholder="$t('apps.aiSettings.baseUrlPlaceholder')"
        />
        <template #feedback>
          <span v-if="config.provider === 'workers-ai'">{{ $t('apps.aiSettings.workersAiBaseUrlHint') }}</span>
          <span v-else-if="config.provider === 'openai'">{{ $t('apps.aiSettings.openaiBaseUrlHint') }}</span>
        </template>
      </NFormItem>

      <div class="sp-ai-actions">
        <NButton type="primary" :loading="saving" @click="saveConfig">
          {{ $t('common.save') }}
        </NButton>
      </div>
    </NForm>
  </div>
</template>

<style scoped>
.sp-ai-settings {
  max-width: 560px;
}

.sp-ai-actions {
  display: flex;
  gap: 12px;
  margin-top: 8px;
}

</style>
