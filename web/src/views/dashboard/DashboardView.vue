<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Refresh } from '@element-plus/icons-vue'

import { ApiError } from '@/apis/request'
import { getConfigStatus, getSystemStatus, getVersion, requestConfigReload } from '@/apis/system'
import type { ConfigStatus, SystemStatus } from '@/apis/types'
import { useAuthStore } from '@/stores/auth'
import { formatDateTime, formatUptime } from '@/utils/format'

const auth = useAuthStore()

const loading = ref(false)
const errorMessage = ref('')
const version = ref('-')
const status = ref<SystemStatus | null>(null)
const configStatus = ref<ConfigStatus | null>(null)
const configError = ref('')
const reloading = ref(false)
const reloadingConfig = ref(false)

const connectedNodes = computed(
  () => (status.value?.nodes ?? []).filter((node) => node.connected).length,
)

function describeError(error: unknown): string {
  if (error instanceof ApiError) return error.message
  return '加载失败，请稍后重试'
}

async function loadStatus(): Promise<void> {
  loading.value = true
  errorMessage.value = ''
  try {
    const versionResp = await getVersion()
    version.value = versionResp.version
    if (auth.isAdmin) {
      status.value = await getSystemStatus()
    }
  } catch (error) {
    errorMessage.value = describeError(error)
  } finally {
    loading.value = false
  }
}

async function loadConfigStatus(): Promise<void> {
  if (!auth.isAdmin) return
  reloadingConfig.value = true
  configError.value = ''
  try {
    configStatus.value = await getConfigStatus()
  } catch (error) {
    configError.value = describeError(error)
  } finally {
    reloadingConfig.value = false
  }
}

async function loadAll(): Promise<void> {
  await Promise.all([loadStatus(), loadConfigStatus()])
}

async function handleReloadConfig(): Promise<void> {
  try {
    await ElMessageBox.confirm('将触发配置快照重载、队列刷新和 gateway rescan，确认继续？', '重载配置', {
      type: 'warning',
      confirmButtonText: '确认重载',
      cancelButtonText: '取消',
    })
  } catch {
    return
  }
  reloading.value = true
  try {
    const resp = await requestConfigReload()
    ElMessage.success(`已提交配置重载（${resp.result}）`)
    window.setTimeout(() => {
      void loadConfigStatus()
    }, 1000)
  } catch (error) {
    ElMessage.error(describeError(error))
  } finally {
    reloading.value = false
  }
}

onMounted(() => {
  void loadAll()
})
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">系统状态</h2>
      <el-button :loading="loading" :icon="Refresh" @click="loadAll">刷新</el-button>
    </div>

    <el-alert
      v-if="errorMessage"
      :title="errorMessage"
      type="error"
      show-icon
      :closable="false"
      class="section"
    />

    <el-alert
      v-if="!auth.isAdmin"
      title="系统状态、节点与配置快照仅管理员可见；当前账号可查看版本信息。"
      type="info"
      show-icon
      :closable="false"
      class="section"
    />

    <el-row :gutter="16" class="section">
      <el-col :xs="24" :sm="12" :lg="6">
        <el-card shadow="never">
          <div class="stat-label">版本</div>
          <div class="stat-value">{{ version }}</div>
        </el-card>
      </el-col>
      <template v-if="auth.isAdmin">
        <el-col :xs="24" :sm="12" :lg="6">
          <el-card shadow="never">
            <div class="stat-label">运行时长</div>
            <div class="stat-value stat-value--small">
              {{ status ? formatUptime(status.uptime_seconds) : '-' }}
            </div>
          </el-card>
        </el-col>
        <el-col :xs="24" :sm="12" :lg="6">
          <el-card shadow="never">
            <div class="stat-label">活跃通话</div>
            <div class="stat-value">{{ status?.active_call_count ?? '-' }}</div>
          </el-card>
        </el-col>
        <el-col :xs="24" :sm="12" :lg="6">
          <el-card shadow="never">
            <div class="stat-label">已连接 ESL 节点</div>
            <div class="stat-value">
              {{ status ? `${connectedNodes} / ${status.nodes.length}` : '-' }}
            </div>
          </el-card>
        </el-col>
      </template>
    </el-row>

    <el-card v-if="auth.isAdmin" shadow="never" class="section">
      <template #header>FreeSWITCH 节点</template>
      <el-table :data="status?.nodes ?? []" v-loading="loading" empty-text="暂无节点">
        <el-table-column prop="name" label="节点" min-width="110" />
        <el-table-column prop="addr" label="地址" min-width="160" />
        <el-table-column label="连接状态" width="110">
          <template #default="{ row }">
            <el-tag :type="row.connected ? 'success' : 'danger'" size="small">
              {{ row.connected ? '已连接' : '未连接' }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column prop="writer_count" label="Writer" width="90" />
        <el-table-column prop="reconnect_count" label="重连次数" width="100" />
        <el-table-column label="连接时间" min-width="170">
          <template #default="{ row }">{{ formatDateTime(row.connected_at) }}</template>
        </el-table-column>
        <el-table-column label="最后事件" min-width="170">
          <template #default="{ row }">{{ formatDateTime(row.last_event_at) }}</template>
        </el-table-column>
      </el-table>
    </el-card>

    <el-card v-if="auth.isAdmin" shadow="never" class="section">
      <template #header>
        <div class="card-header">
          <span>配置快照</span>
          <div class="card-actions">
            <el-button
              size="small"
              :loading="reloadingConfig"
              @click="loadConfigStatus"
            >
              刷新状态
            </el-button>
            <el-button
              size="small"
              type="primary"
              :loading="reloading"
              @click="handleReloadConfig"
            >
              重载配置
            </el-button>
          </div>
        </div>
      </template>

      <el-alert
        v-if="configError"
        :title="configError"
        type="error"
        show-icon
        :closable="false"
        class="section"
      />

      <template v-if="configStatus">
        <div class="config-tags section">
          <el-tag :type="configStatus.stale ? 'danger' : 'success'">
            {{ configStatus.stale ? '快照过期' : '快照正常' }}
          </el-tag>
          <el-tag :type="configStatus.recovery_pending ? 'warning' : 'info'">
            {{ configStatus.recovery_pending ? '恢复中' : '无待恢复项' }}
          </el-tag>
          <el-tag v-if="configStatus.consecutive_failures > 0" type="danger">
            连续失败 {{ configStatus.consecutive_failures }} 次
          </el-tag>
        </div>

        <el-alert
          v-if="configStatus.last_error"
          :title="`最近错误：${configStatus.last_error}`"
          type="warning"
          show-icon
          :closable="false"
          class="section"
        />
        <el-alert
          v-if="configStatus.last_recovery_error"
          :title="`最近恢复错误：${configStatus.last_recovery_error}`"
          type="warning"
          show-icon
          :closable="false"
          class="section"
        />

        <el-descriptions :column="3" border>
          <el-descriptions-item label="Generation">{{ configStatus.generation }}</el-descriptions-item>
          <el-descriptions-item label="加载时间">
            {{ formatDateTime(configStatus.loaded_at) }}
          </el-descriptions-item>
          <el-descriptions-item label="最后尝试">
            {{ formatDateTime(configStatus.last_attempt_at) }}
          </el-descriptions-item>
          <el-descriptions-item label="设备数">{{ configStatus.device_count }}</el-descriptions-item>
          <el-descriptions-item label="队列数">{{ configStatus.queue_count }}</el-descriptions-item>
          <el-descriptions-item label="Trunk 数">{{ configStatus.trunk_count }}</el-descriptions-item>
          <el-descriptions-item label="Inbound Route">
            {{ configStatus.inbound_route_count }}
          </el-descriptions-item>
          <el-descriptions-item label="Outbound Route">
            {{ configStatus.outbound_route_count }}
          </el-descriptions-item>
          <el-descriptions-item label="恢复基准 Generation">
            {{ configStatus.recovery_base_generation }}
          </el-descriptions-item>
          <el-descriptions-item label="最后恢复时间">
            {{ formatDateTime(configStatus.last_recovery_at) }}
          </el-descriptions-item>
        </el-descriptions>
      </template>
      <el-empty v-else-if="!configError" description="暂无配置状态" :image-size="60" />
    </el-card>
  </div>
</template>

<style scoped>
.section {
  margin-bottom: 16px;
}

.stat-label {
  color: #909399;
  font-size: 13px;
}

.stat-value {
  margin-top: 8px;
  font-size: 26px;
  font-weight: 600;
  line-height: 1.2;
}

.stat-value--small {
  font-size: 18px;
}

.card-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.card-actions {
  display: flex;
  gap: 8px;
}

.config-tags {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
</style>
