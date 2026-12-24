<script setup lang="ts">
import { onBeforeUnmount, onMounted } from 'vue'

import { useConfigStatusStore } from '@/stores/configStatus'
import { useAuthStore } from '@/stores/auth'
import { formatDateTime } from '@/utils/format'

const auth = useAuthStore()
const store = useConfigStatusStore()

onMounted(() => {
  if (auth.canAction('system.status.config')) store.start()
})

onBeforeUnmount(() => {
  store.stop()
})
</script>

<template>
  <div v-if="auth.canAction('system.status.config') && store.needsAttention" class="config-banner">
    <el-alert
      v-if="store.error"
      :title="store.error"
      description="配置生效状态暂时无法获取，将自动重试。"
      type="error"
      show-icon
      :closable="false"
    />
    <el-alert
      v-else-if="store.status"
      :title="
        store.status.pending
          ? '配置已保存，路由、队列或网关正在后台生效；请勿重复提交相同修改。'
          : '配置生效存在异常记录'
      "
      :description="
        [
          store.status.last_error ? `最近错误：${store.status.last_error}` : '',
          store.status.last_attempt_at
            ? `最近尝试：${formatDateTime(store.status.last_attempt_at)}`
            : '',
          `连续失败 ${store.status.consecutive_failures} 次`,
          store.polling ? '正在自动刷新生效状态…' : '',
        ]
          .filter(Boolean)
          .join('；')
      "
      :type="store.status.pending ? 'warning' : 'error'"
      show-icon
      :closable="false"
    />
  </div>
</template>

<style scoped>
.config-banner {
  margin: 12px 20px 0;
}
</style>
