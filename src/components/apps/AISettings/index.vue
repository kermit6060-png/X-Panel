<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { NButton, NForm, NFormItem, NInput, NSelect, useMessage } from 'naive-ui'
import { useI18n } from 'vue-i18n'
import { getValueByName, save } from '@/api/system/moduleConfig'
import { useAuthStore } from '@/store'

const { t } = useI18n()
const ms = useMessage()

interface AIConfig {
  provider: string
  apiKey: string
  baseUrl: string
  model: string
  chatProvider: string
  chatApiKey: string
  chatBaseUrl: string
  chatModel: string
  /** 新闻/联网搜索代理（可选）：http://、https://、socks5://，服务器直连不了新闻源时用 */
  newsProxy: string
}

const chatProviderOptions = [
  { label: '跟随上面（默认）', value: '' },
  { label: 'OpenAI 兼容（FREE 网关等）', value: 'openai' },
  { label: 'Cloudflare Workers AI', value: 'workers-ai' },
  { label: 'Google Gemini', value: 'gemini' },
]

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
  chatProvider: '',
  chatApiKey: '',
  chatBaseUrl: '',
  chatModel: '',
  newsProxy: '',
})

const loading = ref(false)
const saving = ref(false)
const authStore = useAuthStore()
/** v3.5 #22：AI 设置是全局配置，只有管理员能读写（后端同样校验，非管理员只拿到不含密钥的摘要） */
const isAdmin = computed(() => authStore.userInfo?.role === 1)

async function loadConfig() {
  if (!isAdmin.value)
    return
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
      config.value.chatProvider = data.chatProvider ?? ''
      config.value.chatApiKey = data.chatApiKey ?? ''
      config.value.chatBaseUrl = data.chatBaseUrl ?? ''
      config.value.chatModel = data.chatModel ?? ''
      config.value.newsProxy = data.newsProxy ?? ''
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
  if (!isAdmin.value)
    return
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
    <div v-if="!isAdmin" class="sp-ai-settings-readonly">
      AI 设置是整个面板共用的配置，只有管理员可以查看和修改。
    </div>
    <NForm v-else label-placement="top">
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


      <div class="sp-ai-chat-head">
        对话模型（可选）
        <span>桌面 AI 对话单独走更强的模型；归类/描述仍用上面。留空则跟随上面。</span>
      </div>
      <NFormItem label="对话提供商">
        <NSelect v-model:value="config.chatProvider" :options="chatProviderOptions" />
      </NFormItem>
      <template v-if="config.chatProvider">
        <NFormItem label="对话模型">
          <NInput v-model:value="config.chatModel" placeholder="如 deepseek-chat / auto" />
        </NFormItem>
        <NFormItem label="对话 Base URL">
          <NInput v-model:value="config.chatBaseUrl" placeholder="http://192.168.1.60:3001/v1" />
        </NFormItem>
        <NFormItem label="对话 API Key">
          <NInput v-model:value="config.chatApiKey" type="password" show-password-on="click" placeholder="留空则用上面的 Key" />
        </NFormItem>
      </template>

      <NFormItem label="新闻代理（可选）">
        <NInput v-model:value="config.newsProxy" placeholder="如 http://192.168.1.2:7890 或 socks5://127.0.0.1:7891，留空直连" />
        <template #feedback>
          <span>面板服务器连不上新闻源时，AI 查新闻、联网搜索走这个代理；也可用环境变量 XPANEL_NEWS_PROXY。</span>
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

.sp-ai-chat-head {
  margin: 18px 0 10px;
  font-weight: 650;
}
.sp-ai-chat-head span {
  display: block;
  margin-top: 4px;
  font-weight: 400;
  font-size: 12px;
  opacity: .65;
}
.sp-ai-actions {
  display: flex;
  gap: 12px;
  margin-top: 8px;
}

</style>
