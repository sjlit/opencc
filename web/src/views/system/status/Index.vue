<script setup lang="ts">
defineOptions({ name: 'system-status' })
import { computed, onMounted, ref } from 'vue'

import { useRefreshOnActivated } from '@/composables/useRefreshOnActivated'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Refresh } from '@element-plus/icons-vue'

import { ApiError } from '@/apis/request'
import { getConfigStatus, getRetentionStatus, getSystemNodes, getSystemStatus, getVersion, requestConfigReload } from '@/apis/system'
import type { ConfigStatus, NodeSummary, RetentionStatusItem, SystemStatus } from '@/apis/types'
import PageHeader from '@/components/PageHeader.vue'
import StatCard from '@/components/StatCard.vue'
import { useAuthStore } from '@/stores/auth'
import { formatDateTime, formatDuration, formatUptime } from '@/utils/format'

const auth = useAuthStore()

const loading = ref(false)
const errorMessage = ref('')
const version = ref('-')
const status = ref<SystemStatus | null>(null)
const nodesSummary = ref<NodeSummary[]>([])
const nodesLoading = ref(false)
const nodesError = ref('')
const configStatus = ref<ConfigStatus | null>(null)
const configError = ref('')
const retentionStatus = ref<RetentionStatusItem[]>([])
const retentionError = ref('')
const reloading = ref(false)
const reloadingConfig = ref(false)

const connectedNodes = computed(
  () => (status.value?.nodes ?? []).filter((node) => node.connected).length,
)

const richNodes = computed(() =>
  auth.canAction('system.status.runtime') && status.value ? status.value.nodes : null,
)
const nodeRows = computed(() => richNodes.value ?? nodesSummary.value)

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
    if (auth.canAction('system.status.runtime')) {
      status.value = await getSystemStatus()
    }
  } catch (error) {
    errorMessage.value = describeError(error)
  } finally {
    loading.value = false
  }
}

async function loadNodes(): Promise<void> {
  if (!auth.canAction('system.status.nodes')) {
    nodesSummary.value = []
    return
  }
  nodesLoading.value = true
  nodesError.value = ''
  try {
    nodesSummary.value = (await getSystemNodes()).nodes
  } catch (error) {
    nodesSummary.value = []
    nodesError.value = describeError(error)
  } finally {
    nodesLoading.value = false
  }
}

async function loadConfigStatus(): Promise<void> {
  if (!auth.canAction('system.status.config')) return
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

async function loadRetentionStatus(): Promise<void> {
  if (!auth.canAction('system.status.retention')) return
  retentionError.value = ''
  try {
    retentionStatus.value = (await getRetentionStatus()).targets
  } catch (error) {
    retentionError.value = describeError(error)
  }
}

async function loadAll(): Promise<void> {
  await Promise.all([loadStatus(), loadNodes(), loadConfigStatus(), loadRetentionStatus()])
}

function retentionTargetLabel(target: string): string {
  switch (target) {
    case 'cdr':
      return 'CDR 通话数据'
    case 'recordings':
      return '录音文件'
    case 'agent_history':
      return '坐席状态历史'
    default:
      return target
  }
}

async function handleReloadConfig(): Promise<void> {
  try {
    await ElMessageBox.confirm('将重新协调配置快照、队列和 gateway 配置，确认继续？', '重载配置', {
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
    ElMessage.success(`已请求配置协调（${resp.result}）`)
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

useRefreshOnActivated(loadAll)
</script>

<template>
  <div class="page">
    <PageHeader title="系统状态">
      <template #actions>
        <el-button :loading="loading" :icon="Refresh" @click="loadAll">刷新</el-button>
        <el-button
          v-if="auth.canAction('system.status.reload')"
          type="primary"
          :loading="reloading"
          @click="handleReloadConfig"
        >
          重载配置
        </el-button>
      </template>
    </PageHeader>

    <el-alert
      v-if="errorMessage"
      :title="errorMessage"
      type="error"
      show-icon
      :closable="false"
      class="section"
    />

    <el-alert
      v-if="!auth.canAction('system.status.runtime') && !auth.canAction('system.status.nodes')"
      title="当前账号仅可查看已授权的系统状态模块；未授权的诊断数据不会加载。"
      type="info"
      show-icon
      :closable="false"
      class="section"
    />

    <el-row :gutter="16" class="section">
      <el-col :xs="24" :sm="12" :lg="6">
        <StatCard label="版本" :value="version" />
      </el-col>
      <template v-if="auth.canAction('system.status.runtime')">
        <el-col :xs="24" :sm="12" :lg="6">
          <StatCard label="运行时长" :value="status ? formatUptime(status.uptime_seconds) : '-'" />
        </el-col>
        <el-col :xs="24" :sm="12" :lg="6">
          <StatCard label="活跃通话" :value="status?.active_call_count ?? '-'" />
        </el-col>
        <el-col :xs="24" :sm="12" :lg="6">
          <StatCard label="已连接 ESL 节点" :value="status ? `${connectedNodes} / ${status.nodes.length}` : '-'" />
        </el-col>
      </template>
    </el-row>

    <el-card v-if="auth.canAction('system.status.nodes')" shadow="never" class="section">
      <template #header>FreeSWITCH 节点</template>
      <el-alert
        v-if="nodesError"
        :title="nodesError"
        type="error"
        show-icon
        :closable="false"
        class="section"
      />
      <el-table border :data="nodeRows" v-loading="loading || nodesLoading" empty-text="暂无节点">
        <el-table-column prop="name" label="节点" min-width="110" />
        <el-table-column v-if="richNodes" prop="addr" label="地址" min-width="160" />
        <el-table-column label="连接状态" width="110">
          <template #default="{ row }">
            <el-tag :type="row.connected ? 'success' : 'danger'" size="small">
              {{ row.connected ? '已连接' : '未连接' }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column v-if="!richNodes" prop="state" label="节点状态" min-width="100" />
        <template v-if="richNodes">
          <el-table-column prop="writer_count" label="Writer" width="90" />
          <el-table-column prop="reconnect_count" label="重连次数" width="100" />
          <el-table-column label="连接时间" min-width="170">
            <template #default="{ row }">{{ formatDateTime(row.connected_at) }}</template>
          </el-table-column>
          <el-table-column label="最后事件" min-width="170">
            <template #default="{ row }">{{ formatDateTime(row.last_event_at) }}</template>
          </el-table-column>
        </template>
      </el-table>
    </el-card>

    <el-card v-if="auth.canAction('system.status.config')" shadow="never" class="section">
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
          <el-tag :type="configStatus.pending ? 'warning' : 'success'">
            {{ configStatus.pending ? '生效中' : '已生效' }}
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

        <el-descriptions :column="3" border>
          <el-descriptions-item label="Desired Generation">{{ configStatus.generation }}</el-descriptions-item>
          <el-descriptions-item label="路由 Generation">{{ configStatus.routing_generation }}</el-descriptions-item>
          <el-descriptions-item label="队列已应用 Generation">
            {{ configStatus.queues_applied_generation }}
          </el-descriptions-item>
          <el-descriptions-item label="网关已应用 Generation">
            {{ configStatus.gateways_applied_generation }}
          </el-descriptions-item>
          <el-descriptions-item label="加载时间">
            {{ formatDateTime(configStatus.loaded_at) }}
          </el-descriptions-item>
          <el-descriptions-item label="最后尝试">
            {{ formatDateTime(configStatus.last_attempt_at) }}
          </el-descriptions-item>
          <el-descriptions-item label="最后成功">
            {{ formatDateTime(configStatus.last_success_at) }}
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
        </el-descriptions>
      </template>
      <el-empty v-else-if="!configError" description="暂无配置状态" :image-size="60" />
    </el-card>

    <el-card v-if="auth.canAction('system.status.retention')" shadow="never" class="section">
      <template #header>
        <div class="card-header">
          <span>数据保留与清理</span>
          <el-button size="small" @click="loadRetentionStatus">刷新状态</el-button>
        </div>
      </template>
      <el-alert
        v-if="retentionError"
        :title="retentionError"
        type="error"
        show-icon
        :closable="false"
        class="section"
      />
      <el-table border :data="retentionStatus" size="small" empty-text="暂无保留策略状态">
        <el-table-column label="数据" min-width="140">
          <template #default="{ row }">{{ retentionTargetLabel(row.target) }}</template>
        </el-table-column>
        <el-table-column label="策略" width="130">
          <template #default="{ row }">
            <el-tag :type="row.configured ? 'success' : 'info'" size="small">
              {{ row.configured ? `保留 ${formatDuration(row.retention_seconds)}` : '未启用' }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="执行间隔" width="110">
          <template #default="{ row }">
            {{ row.configured ? formatDuration(row.interval_seconds) : '-' }}
          </template>
        </el-table-column>
        <el-table-column label="最近运行" width="160">
          <template #default="{ row }">{{ formatDateTime(row.last_run_at) }}</template>
        </el-table-column>
        <el-table-column label="最近成功" width="160">
          <template #default="{ row }">{{ formatDateTime(row.last_success_at) }}</template>
        </el-table-column>
        <el-table-column label="最近删除" width="120">
          <template #default="{ row }">{{ row.last_deleted_rows }} 行 / {{ row.last_deleted_files }} 文件</template>
        </el-table-column>
        <el-table-column label="累计删除" width="120">
          <template #default="{ row }">{{ row.total_deleted_rows }} 行 / {{ row.total_deleted_files }} 文件</template>
        </el-table-column>
        <el-table-column prop="last_error" label="最近错误" min-width="160" />
      </el-table>
      <div class="hint muted retention-hint">
        后台清理会永久删除超出保留期的数据与录音文件，请谨慎配置；进程重启后“最近运行”统计会归零。
      </div>
    </el-card>
  </div>
</template>

<style scoped>
.section {
  margin-bottom: 16px;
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

.retention-hint {
  margin-top: 10px;
  color: var(--oc-text-3);
  font-size: 12px;
}
</style>
