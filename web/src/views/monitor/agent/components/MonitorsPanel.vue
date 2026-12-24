<script setup lang="ts">
defineOptions({ name: 'monitors-panel' })
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Microphone, Refresh } from '@element-plus/icons-vue'

import { changeMonitorMode, listMonitors, stopMonitor } from '@/apis/monitors'
import type { MonitorModeRequest, MonitorState } from '@/apis/types'
import { usePolling } from '@/composables/usePolling'
import { REALTIME_CHANNELS } from '@/realtime/channels'
import { useRealtimeStore } from '@/stores/realtime'
import MonitorCreateDialog from '@/components/MonitorCreateDialog.vue'
import { describeError } from '@/utils/errors'
import { formatDateTime } from '@/utils/format'
import {
  monitorModeLabel,
  monitorStateLabel,
  monitorStateTagType,
  whisperSideLabel,
} from '@/utils/telephony'

import { useAuthStore } from '@/stores/auth'

const router = useRouter()
const realtime = useRealtimeStore()
const auth = useAuthStore()

const restMonitors = ref<MonitorState[]>([])
const loading = ref(false)
const errorMessage = ref('')
const includeFinished = ref(false)

const liveMonitors = computed(() => realtime.monitorsInitialized && realtime.connected)

const monitors = computed<MonitorState[]>(() => {
  if (!liveMonitors.value) return restMonitors.value
  return realtime.monitorList.filter(
    (monitor) => includeFinished.value || !['ended', 'failed'].includes(monitor.state),
  )
})
const createVisible = ref(false)
const actionLoading = ref<Record<string, boolean>>({})
const modePermission: Record<string, string> = {
  listen: 'monitor.listen',
  'whisper-target': 'monitor.whisper',
  'whisper-peer': 'monitor.whisper',
  barge: 'monitor.barge',
}
function canCreateMonitor(): boolean {
  return auth.canAction('monitor.listen') || auth.canAction('monitor.whisper') || auth.canAction('monitor.barge')
}
function canModeCommand(command: string): boolean {
  return auth.canAction(modePermission[command] ?? '')
}

function canAnyModeCommand(): boolean {
  return Object.keys(modePermission).some((command) => canModeCommand(command))
}

let requestSeq = 0

function isActionLoading(key: string): boolean {
  return Boolean(actionLoading.value[key])
}

function shortId(id?: string): string {
  if (!id) return '-'
  return id.length > 12 ? `${id.slice(0, 8)}…${id.slice(-4)}` : id
}

function canSwitchMode(monitor: MonitorState): boolean {
  return monitor.state === 'active' && monitor.dtmf_control
}

function canStop(monitor: MonitorState): boolean {
  return ['starting', 'originating', 'active'].includes(monitor.state)
}

function canOpenCall(monitor: MonitorState): boolean {
  return Boolean(monitor.node && monitor.target_call_id) && !['ended', 'failed'].includes(monitor.state)
}

function openCall(monitor: MonitorState): void {
  if (!canOpenCall(monitor)) return
  void router.push({
    name: 'monitor-call-detail',
    params: { node: monitor.node, callId: monitor.target_call_id },
  })
}

async function refresh(silent = false): Promise<void> {
  const seq = ++requestSeq
  if (!silent) loading.value = true
  try {
    const response = await listMonitors(includeFinished.value)
    if (seq !== requestSeq) return
    restMonitors.value = response.monitors
    errorMessage.value = ''
  } catch (error) {
    if (seq !== requestSeq) return
    errorMessage.value = describeError(error, '加载监听会话失败')
  } finally {
    if (seq === requestSeq) loading.value = false
  }
}

async function handleModeCommand(monitor: MonitorState, command: unknown): Promise<void> {
  const key = `mode:${monitor.id}`
  if (actionLoading.value[key]) return
  const choice = String(command)
  if (!canModeCommand(choice)) return
  let body: MonitorModeRequest
  if (choice === 'listen') body = { mode: 'listen' }
  else if (choice === 'whisper-target') body = { mode: 'whisper', whisper_side: 'target' }
  else if (choice === 'whisper-peer') body = { mode: 'whisper', whisper_side: 'peer' }
  else if (choice === 'barge') body = { mode: 'barge' }
  else return

  actionLoading.value = { ...actionLoading.value, [key]: true }
  try {
    const response = await changeMonitorMode(monitor.id, body)
    ElMessage.success(`已切换为 ${monitorModeLabel(response.mode)}`)
    void refresh(true)
  } catch (error) {
    ElMessage.error(describeError(error, '切换监听模式失败'))
  } finally {
    const next = { ...actionLoading.value }
    delete next[key]
    actionLoading.value = next
  }
}

async function handleStop(monitor: MonitorState): Promise<void> {
  const key = `stop:${monitor.id}`
  if (!auth.canAction('monitor.stop')) return
  if (actionLoading.value[key]) return
  try {
    await ElMessageBox.confirm(
      '停止监听只结束班长侧会话，不会挂断被监听的目标通话。确认继续？',
      '停止监听',
      { type: 'warning', confirmButtonText: '确认停止', cancelButtonText: '取消' },
    )
  } catch {
    return
  }
  actionLoading.value = { ...actionLoading.value, [key]: true }
  try {
    await stopMonitor(monitor.id)
    ElMessage.success('监听停止请求已提交')
    void refresh(true)
  } catch (error) {
    ElMessage.error(describeError(error, '停止监听失败'))
  } finally {
    const next = { ...actionLoading.value }
    delete next[key]
    actionLoading.value = next
  }
}

function handleCreated(): void {
  void refresh(true)
}

const fallbackPolling = usePolling(() => refresh(true), {
  intervalMs: 5000,
  immediate: false,
  enabled: () => !liveMonitors.value,
})
watch(liveMonitors, (live) => {
  if (!live) fallbackPolling.refresh()
})

watch(includeFinished, () => {
  void refresh()
})

onMounted(() => {
  realtime.ensureSubscription(REALTIME_CHANNELS.monitors.id, REALTIME_CHANNELS.monitors.spec)
  void refresh()
})

onBeforeUnmount(() => {
  realtime.releaseSubscription(REALTIME_CHANNELS.monitors.id)
})
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">通话监听</h2>
      <div class="header-actions">
        <el-switch
          v-model="includeFinished"
          active-text="包含最近结束（10 分钟）"
          class="finished-switch"
        />
        <el-button :loading="loading" :icon="Refresh" @click="refresh()">刷新</el-button>
        <el-button v-if="canCreateMonitor()" type="primary" :icon="Microphone" @click="createVisible = true">
          创建监听
        </el-button>
      </div>
    </div>

    <el-alert
      v-if="errorMessage"
      :title="errorMessage"
      type="warning"
      show-icon
      :closable="false"
      class="section"
    />

    <el-card shadow="never">
      <el-table border :data="monitors" v-loading="loading" empty-text="当前没有监听会话">
        <el-table-column label="状态" width="110">
          <template #default="{ row }">
            <el-tag size="small" :type="monitorStateTagType(row.state)">
              {{ monitorStateLabel(row.state) }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="模式" min-width="150">
          <template #default="{ row }">
            <span>{{ monitorModeLabel(row.mode) }}</span>
            <span v-if="row.mode === 'whisper' && row.whisper_side" class="muted">
              · {{ whisperSideLabel(row.whisper_side) }}
            </span>
          </template>
        </el-table-column>
        <el-table-column label="班长分机" width="110">
          <template #default="{ row }">{{ row.supervisor_device_number || '-' }}</template>
        </el-table-column>
        <el-table-column label="监听目标" min-width="200">
          <template #default="{ row }">
            <div v-if="row.target_device_number">分机 {{ row.target_device_number }}</div>
            <div class="mono-row">
              <el-tooltip :content="row.target_call_id" placement="top">
                <span class="mono">{{ shortId(row.target_call_id) }}</span>
              </el-tooltip>
              <el-button
                v-if="canOpenCall(row) && auth.canView('/monitor/call')"
                link
                type="primary"
                size="small"
                @click="openCall(row)"
              >
                查看通话
              </el-button>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="节点" width="90">
          <template #default="{ row }">{{ row.node || '-' }}</template>
        </el-table-column>
        <el-table-column label="DTMF 控制" width="100">
          <template #default="{ row }">
            <el-tag size="small" :type="row.dtmf_control ? 'success' : 'info'">
              {{ row.dtmf_control ? '已开启' : '已关闭' }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="请求时间" width="165">
          <template #default="{ row }">{{ formatDateTime(row.requested_at) }}</template>
        </el-table-column>
        <el-table-column label="接听时间" width="165">
          <template #default="{ row }">{{ formatDateTime(row.answered_at) }}</template>
        </el-table-column>
        <el-table-column label="结束 / 错误" min-width="160">
          <template #default="{ row }">
            <template v-if="row.error">
              <div class="error-text">{{ row.error }}</div>
              <div class="muted small">{{ formatDateTime(row.ended_at) }}</div>
            </template>
            <template v-else-if="row.ended_at || row.end_reason">
              <div>{{ row.end_reason || '-' }}</div>
              <div class="muted small">{{ formatDateTime(row.ended_at) }}</div>
            </template>
            <span v-else class="muted">-</span>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="190" fixed="right">
          <template #default="{ row }">
            <div class="row-actions">
              <el-dropdown
                trigger="click"
                :disabled="!canSwitchMode(row) || !canAnyModeCommand() || isActionLoading(`mode:${row.id}`)"
                @command="handleModeCommand(row, $event)"
              >
                <el-button
                  size="small"
                  :loading="isActionLoading(`mode:${row.id}`)"
                  :disabled="!canSwitchMode(row)"
                >
                  切换模式
                </el-button>
                <template #dropdown>
                  <el-dropdown-menu>
                    <el-dropdown-item command="listen" :disabled="!canModeCommand('listen')">监听</el-dropdown-item>
                    <el-dropdown-item command="whisper-target" :disabled="!canModeCommand('whisper-target')">
                      耳语 → 仅被监听方
                    </el-dropdown-item>
                    <el-dropdown-item command="whisper-peer" :disabled="!canModeCommand('whisper-peer')">
                      耳语 → 仅对端
                    </el-dropdown-item>
                    <el-dropdown-item command="barge" :disabled="!canModeCommand('barge')">强插</el-dropdown-item>
                  </el-dropdown-menu>
                </template>
              </el-dropdown>
              <el-button
                v-if="canStop(row) && auth.canAction('monitor.stop')"
                size="small"
                type="danger"
                plain
                :loading="isActionLoading(`stop:${row.id}`)"
                @click="handleStop(row)"
              >
                停止
              </el-button>
            </div>
          </template>
        </el-table-column>
      </el-table>
    </el-card>

    <MonitorCreateDialog v-model="createVisible" @created="handleCreated" />
  </div>
</template>

<style scoped>
.section {
  margin-bottom: 16px;
}

.header-actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
}

.finished-switch {
  margin-right: 4px;
}

.muted {
  color: var(--oc-text-3);
  font-size: 12px;
}

.small {
  font-size: 12px;
}

.mono {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 12px;
}

.mono-row {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-wrap: wrap;
}

.row-actions {
  display: flex;
  align-items: center;
  gap: 6px;
}

.error-text {
  color: var(--oc-danger);
  font-size: 12px;
  word-break: break-all;
}
</style>
