<script setup lang="ts">
import { onBeforeUnmount, onMounted } from 'vue'

import { useConfigStatusStore } from '@/stores/configStatus'
import { useAuthStore } from '@/stores/auth'
import { formatDateTime } from '@/utils/format'

const auth = useAuthStore()
const store = useConfigStatusStore()

onMounted(() => {
  if (auth.isAdmin) store.start()
})

onBeforeUnmount(() => {
  store.stop()
})
</script>

<template>
  <div v-if="auth.isAdmin && store.needsAttention" class="config-banner">
    <el-alert
      v-if="store.error"
      :title="store.error"
      :description="store.pending ? '配置快照恢复状态暂时无法获取，将自动重试。' : undefined"
      type="error"
      show-icon
      :closable="false"
    />
    <el-alert
      v-else-if="store.status"
      :title="
        store.pending || store.status.stale || store.status.recovery_pending
          ? '配置已保存，配置快照或网关/队列正在后台重试生效；请勿重复提交相同修改。'
          : '配置重载存在异常记录'
      "
      :description="
        [
          store.status.last_error ? `最近错误：${store.status.last_error}` : '',
          store.status.last_recovery_error
            ? `恢复错误：${store.status.last_recovery_error}`
            : '',
          store.status.last_attempt_at
            ? `最近尝试：${formatDateTime(store.status.last_attempt_at)}`
            : '',
          `连续失败 ${store.status.consecutive_failures} 次`,
          store.polling ? '正在自动刷新恢复状态…' : '',
        ]
          .filter(Boolean)
          .join('；')
      "
      :type="store.polling ? 'warning' : 'error'"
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
