<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ArrowLeft, Refresh } from '@element-plus/icons-vue'

import { getCDRCall } from '@/apis/cdr'
import RecordingPlayer from '@/components/RecordingPlayer.vue'
import type { CDRCallDetail } from '@/apis/types'
import { useAuthStore } from '@/stores/auth'
import { describeError } from '@/utils/errors'
import { formatDateTime, formatDuration } from '@/utils/format'
import {
  cdrStateLabel,
  cdrStateTagType,
  directionLabel,
  legRoleLabel,
  legStateLabel,
  legStateTagType,
  queueResultLabel,
  queueResultTagType,
} from '@/utils/telephony'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()

const loading = ref(false)
const errorMessage = ref('')
const detail = ref<CDRCallDetail | null>(null)

function routeParams(): { node: string; callId: string } {
  return {
    node: String(route.params.node ?? ''),
    callId: String(route.params.callId ?? ''),
  }
}

async function load(): Promise<void> {
  const { node, callId } = routeParams()
  loading.value = true
  errorMessage.value = ''
  try {
    detail.value = await getCDRCall(callId, node)
  } catch (error) {
    detail.value = null
    errorMessage.value = describeError(error, '加载通话记录详情失败')
  } finally {
    loading.value = false
  }
}

function formatArguments(value: unknown): string {
  if (value == null) return '-'
  if (typeof value === 'string') return value
  try {
    return JSON.stringify(value)
  } catch {
    return String(value)
  }
}

function goBack(): void {
  void router.push({ name: 'record-cdr' })
}

function openActiveCall(): void {
  if (!detail.value) return
  void router.push({
    name: 'monitor-call-detail',
    params: { node: detail.value.call.node, callId: detail.value.call.call_id },
  })
}

onMounted(() => {
  void load()
})
</script>

<template>
  <div class="page">
    <div class="page-header">
      <div class="header-left">
        <el-button :icon="ArrowLeft" @click="goBack">返回列表</el-button>
        <h2 class="page-title">通话记录详情</h2>
      </div>
      <div class="header-actions">
        <el-button :loading="loading" :icon="Refresh" @click="load">刷新</el-button>
        <el-button v-if="detail" link type="primary" @click="openActiveCall">查看当前通话</el-button>
      </div>
    </div>

    <el-alert
      v-if="errorMessage"
      :title="errorMessage"
      type="error"
      show-icon
      :closable="false"
      class="section"
    />

    <template v-if="detail">
      <el-card shadow="never" class="section" v-loading="loading">
        <template #header>
          <div class="card-header">
            <span>主单信息</span>
            <el-tag :type="cdrStateTagType(detail.call.state)" size="small">
              {{ cdrStateLabel(detail.call.state) }}
            </el-tag>
          </div>
        </template>
        <el-descriptions :column="3" border>
          <el-descriptions-item label="Call ID">{{ detail.call.call_id }}</el-descriptions-item>
          <el-descriptions-item label="节点">{{ detail.call.node }}</el-descriptions-item>
          <el-descriptions-item label="Domain">{{ detail.call.domain }}</el-descriptions-item>
          <el-descriptions-item label="方向">{{ directionLabel(detail.call.direction) }}</el-descriptions-item>
          <el-descriptions-item label="主叫">{{ detail.call.caller || '-' }}</el-descriptions-item>
          <el-descriptions-item label="被叫">{{ detail.call.callee || '-' }}</el-descriptions-item>
          <el-descriptions-item label="主叫分机">
            {{ detail.call.caller_device_number || '-' }}
          </el-descriptions-item>
          <el-descriptions-item label="最后队列">
            {{ detail.call.last_queue_name || '-' }}
          </el-descriptions-item>
          <el-descriptions-item label="最后坐席">
            {{ detail.call.last_agent_username || '-' }} ({{ detail.call.last_agent_device_number || '-' }})
          </el-descriptions-item>
          <el-descriptions-item label="结果码">
            <template v-if="detail.call.disposition && (detail.call.disposition.label || detail.call.disposition.code)">
              {{ detail.call.disposition.label || detail.call.disposition.code }}
              <span v-if="detail.call.disposition.label && detail.call.disposition.code" class="muted">
                （{{ detail.call.disposition.code }}）
              </span>
            </template>
            <template v-else>-</template>
          </el-descriptions-item>
          <el-descriptions-item label="话后小结">
            <span class="wrap-text">{{ detail.call.disposition?.note || '-' }}</span>
          </el-descriptions-item>
          <el-descriptions-item label="开始时间">
            {{ formatDateTime(detail.call.started_at) }}
          </el-descriptions-item>
          <el-descriptions-item label="系统应答">
            {{ formatDateTime(detail.call.answered_at) }}
          </el-descriptions-item>
          <el-descriptions-item label="首次坐席应答">
            {{ formatDateTime(detail.call.first_agent_answered_at) }}
          </el-descriptions-item>
          <el-descriptions-item label="挂断时间">
            {{ formatDateTime(detail.call.hangup_at) }}
          </el-descriptions-item>
          <el-descriptions-item label="计费时长">
            {{ formatDuration(detail.call.bill_seconds) }}
          </el-descriptions-item>
          <el-descriptions-item label="坐席通话">
            {{ formatDuration(detail.call.agent_talk_seconds) }}
          </el-descriptions-item>
          <el-descriptions-item label="排队等待">
            {{ formatDuration(detail.call.queue_wait_seconds) }}
          </el-descriptions-item>
          <el-descriptions-item label="转接次数">{{ detail.call.transfer_count }}</el-descriptions-item>
          <el-descriptions-item label="结束原因">{{ detail.call.end_reason || '-' }}</el-descriptions-item>
          <el-descriptions-item label="挂断原因">{{ detail.call.hangup_cause || '-' }}</el-descriptions-item>
        </el-descriptions>
      </el-card>

      <el-card shadow="never" class="section">
        <template #header>Leg 明细（{{ detail.legs.length }}）</template>
        <el-table border :data="detail.legs" empty-text="没有 leg 记录" size="small">
          <el-table-column label="角色" width="80">
            <template #default="{ row }">{{ legRoleLabel(row.leg_role) }}</template>
          </el-table-column>
          <el-table-column label="状态" width="90">
            <template #default="{ row }">
              <el-tag size="small" :type="legStateTagType(row.state)">{{ legStateLabel(row.state) }}</el-tag>
            </template>
          </el-table-column>
          <el-table-column prop="device_number" label="分机" width="120" />
          <el-table-column prop="user_id" label="用户 ID" width="90" />
          <el-table-column prop="queue_name" label="队列" width="110" />
          <el-table-column label="线路" min-width="130">
            <template #default="{ row }">{{ row.trunk_name || row.gateway_name || '-' }}</template>
          </el-table-column>
          <el-table-column label="录音" min-width="260">
            <template #default="{ row }">
              <RecordingPlayer
                v-if="row.recording_id && auth.canAction('record.cdr.recording')"
                :recording-id="row.recording_id"
              />
              <span v-else-if="row.recording_id" class="muted">无播放录音权限</span>
              <span v-else class="muted">-</span>
            </template>
          </el-table-column>
          <el-table-column label="开始" width="160">
            <template #default="{ row }">{{ formatDateTime(row.started_at) }}</template>
          </el-table-column>
          <el-table-column label="应答" width="160">
            <template #default="{ row }">{{ formatDateTime(row.answered_at) }}</template>
          </el-table-column>
          <el-table-column label="挂断" width="160">
            <template #default="{ row }">{{ formatDateTime(row.hangup_at) }}</template>
          </el-table-column>
          <el-table-column label="时长" width="90">
            <template #default="{ row }">{{ formatDuration(row.bill_seconds) }}</template>
          </el-table-column>
          <el-table-column prop="hangup_cause" label="挂断原因" min-width="120" />
        </el-table>
      </el-card>

      <el-card shadow="never" class="section">
        <template #header>排队尝试（{{ detail.queue_attempts.length }}）</template>
        <el-table border :data="detail.queue_attempts" empty-text="没有排队记录" size="small">
          <el-table-column prop="queue_name" label="队列" width="120" />
          <el-table-column prop="id" label="尝试 ID" min-width="170" />
          <el-table-column label="入队时间" width="160">
            <template #default="{ row }">{{ formatDateTime(row.enqueued_at) }}</template>
          </el-table-column>
          <el-table-column label="等待时长" width="100">
            <template #default="{ row }">{{ formatDuration(row.wait_seconds) }}</template>
          </el-table-column>
          <el-table-column label="结果" width="100">
            <template #default="{ row }">
              <el-tag size="small" :type="queueResultTagType(row.result)">
                {{ queueResultLabel(row.result) }}
              </el-tag>
            </template>
          </el-table-column>
          <el-table-column label="接听分机" width="110">
            <template #default="{ row }">{{ row.answered_device_number || '-' }}</template>
          </el-table-column>
          <el-table-column label="接听用户 ID" width="100">
            <template #default="{ row }">{{ row.answered_user_id || '-' }}</template>
          </el-table-column>
          <el-table-column prop="answered_leg_id" label="接听 Leg" min-width="160" />
        </el-table>
      </el-card>

      <el-card shadow="never">
        <template #header>流程执行（{{ detail.flows.length }}）</template>
        <el-table border :data="detail.flows" empty-text="没有流程执行记录" size="small">
          <el-table-column prop="flow_id" label="流程" width="120" />
          <el-table-column prop="flow_version" label="版本" width="70" />
          <el-table-column prop="flow_node_id" label="节点" width="120" />
          <el-table-column prop="runnable" label="类型" width="100" />
          <el-table-column label="参数" min-width="220">
            <template #default="{ row }">
              <span class="mono">{{ formatArguments(row.arguments) }}</span>
            </template>
          </el-table-column>
          <el-table-column prop="result" label="结果" width="100" />
          <el-table-column label="开始" width="160">
            <template #default="{ row }">{{ formatDateTime(row.started_at) }}</template>
          </el-table-column>
          <el-table-column label="结束" width="160">
            <template #default="{ row }">{{ formatDateTime(row.ended_at) }}</template>
          </el-table-column>
          <el-table-column prop="error" label="错误" min-width="140" />
        </el-table>
      </el-card>
    </template>

    <el-empty v-else-if="!loading && !errorMessage" description="未找到通话记录" />
  </div>
</template>

<style scoped>
.section {
  margin-bottom: 16px;
}

.header-left {
  display: flex;
  align-items: center;
  gap: 12px;
}

.header-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}

.card-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.mono {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 12px;
  word-break: break-all;
}

.muted {
  color: var(--oc-text-3);
  font-size: 12px;
}

.wrap-text {
  white-space: pre-wrap;
  word-break: break-word;
}
</style>
