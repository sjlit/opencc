<script setup lang="ts">
defineOptions({ name: 'setting-queue' })

import { useAuthStore } from '@/stores/auth'

const auth = useAuthStore()
import { computed, onMounted, reactive, ref } from 'vue'

import { useRefreshOnActivated } from '@/composables/useRefreshOnActivated'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Delete, EditPen, Plus, Refresh, Search } from '@element-plus/icons-vue'

import { listUserOptions } from '@/apis/options'
import { createQueue, deleteQueue, getQueue, listQueues, updateQueue, type QueueListQuery } from '@/apis/queues'
import type { QueueDefinition, QueueMember, UserOptionItem } from '@/apis/types'
import TablePagination from '@/components/TablePagination.vue'
import RowActionButton from '@/components/RowActionButton.vue'
import { usePagedList } from '@/composables/usePagedList'
import { runConfigWrite } from '@/utils/configMutation'
import { queueStrategyLabel } from '@/utils/telephony'

interface MemberRow {
  user_id: number
  label: string
  auto_eligible: boolean
  existing: boolean
  penalty: number
  enabled: boolean
}

const keyword = ref('')
const enabledFilter = ref('')
const users = ref<UserOptionItem[]>([])

const {
  items: queues,
  total,
  page,
  pageSize,
  loading,
  errorMessage,
  load,
  search,
  reset,
  setPage,
  setPageSize,
  afterDelete,
} = usePagedList<QueueDefinition, QueueListQuery>((query) => listQueues(query), {
  initialFilters: () => ({}),
  errorMessage: '加载队列列表失败',
  pageSize: 20,
})

const dialogVisible = ref(false)
const submitting = ref(false)
const editingName = ref<string | null>(null)
const canSubmit = computed(() =>
  editingName.value ? auth.canAction('setting.queue.edit') : auth.canAction('setting.queue.create'),
)
const memberRows = ref<MemberRow[]>([])

const form = reactive({
  name: '',
  strategy: 'longest_idle_agent',
  max_wait_seconds: 120,
  ring_timeout_seconds: 30,
  retry_delay_seconds: 5,
  wrap_up_seconds: 15,
  disposition_required: false,
  max_waiting_calls: 0,
  service_level_target_seconds: 20,
  moh: 'local_stream://default',
  tts_engine: 'tts_commandline',
  tts_voice: 'zh',
  announce_template: '',
  announce_interval_seconds: 0,
  enabled: true,
  revision: 0,
})

const userLabels = computed(() => {
  const map = new Map<number, string>()
  for (const user of users.value) {
    map.set(user.value, user.display_name ? `${user.display_name} (${user.username})` : user.username)
  }
  return map
})

function eligibleUsers(): UserOptionItem[] {
  return users.value.filter((user) => user.enabled && user.acd_enabled)
}

function enabledMemberCount(queue: QueueDefinition): number {
  return (queue.members ?? []).filter((member) => member.enabled).length
}

async function loadUsers(): Promise<void> {
  try {
    users.value = await listUserOptions({ limit: 200 })
  } catch {
    users.value = []
  }
}

function buildFilters(): QueueListQuery {
  return {
    q: keyword.value.trim() || undefined,
    enabled: enabledFilter.value === 'enabled' ? true : enabledFilter.value === 'disabled' ? false : undefined,
  }
}

function handleSearch(): void {
  void search(buildFilters())
}

function handleReset(): void {
  keyword.value = ''
  enabledFilter.value = ''
  void reset()
}

function buildMemberRows(existing: QueueMember[]): MemberRow[] {
  const existingByUser = new Map(existing.map((member) => [member.user_id, member]))
  const seen = new Set<number>()
  const rows: MemberRow[] = []
  for (const user of eligibleUsers()) {
    const member = existingByUser.get(user.value)
    seen.add(user.value)
    rows.push({
      user_id: user.value,
      label: userLabels.value.get(user.value) ?? `用户 ${user.value}`,
      auto_eligible: true,
      existing: member !== undefined,
      penalty: member?.penalty ?? 0,
      enabled: member?.enabled ?? false,
    })
  }
  for (const member of existing) {
    if (seen.has(member.user_id)) continue
    rows.push({
      user_id: member.user_id,
      label: userLabels.value.get(member.user_id) ?? `用户 ${member.user_id}`,
      auto_eligible: false,
      existing: true,
      penalty: member.penalty,
      enabled: member.enabled,
    })
  }
  return rows
}

function resetForm(): void {
  editingName.value = null
  form.name = ''
  form.strategy = 'longest_idle_agent'
  form.max_wait_seconds = 120
  form.ring_timeout_seconds = 30
  form.retry_delay_seconds = 5
  form.wrap_up_seconds = 15
  form.disposition_required = false
  form.max_waiting_calls = 0
  form.service_level_target_seconds = 20
  form.moh = 'local_stream://default'
  form.tts_engine = 'tts_commandline'
  form.tts_voice = 'zh'
  form.announce_template = ''
  form.announce_interval_seconds = 0
  form.enabled = true
  form.revision = 0
  memberRows.value = buildMemberRows([])
}

function fillQueue(queue: QueueDefinition): void {
  editingName.value = queue.name
  form.name = queue.name
  form.strategy = queue.strategy
  form.max_wait_seconds = queue.max_wait_seconds
  form.ring_timeout_seconds = queue.ring_timeout_seconds
  form.retry_delay_seconds = queue.retry_delay_seconds
  form.wrap_up_seconds = queue.wrap_up_seconds
  form.disposition_required = Boolean(queue.disposition_required)
  form.max_waiting_calls = queue.max_waiting_calls
  form.service_level_target_seconds = queue.service_level_target_seconds
  form.moh = queue.moh
  form.tts_engine = queue.tts_engine
  form.tts_voice = queue.tts_voice
  form.announce_template = queue.announce_template
  form.announce_interval_seconds = queue.announce_interval_seconds
  form.enabled = queue.enabled
  form.revision = queue.revision
  memberRows.value = buildMemberRows(queue.members ?? [])
}

function openCreate(): void {
  resetForm()
  dialogVisible.value = true
}

function openEdit(queue: QueueDefinition): void {
  fillQueue(queue)
  dialogVisible.value = true
}

async function reloadCurrentQueue(): Promise<void> {
  await load()
  if (editingName.value) {
    try {
      fillQueue(await getQueue(editingName.value))
    } catch {
      // keep current dialog values
    }
  }
}

function payloadMembers(): QueueMember[] {
  // Only send selected users plus disabled rows that were already members.
  // Unselected non-members must not be persisted as disabled queue members.
  return memberRows.value
    .filter((row) => row.enabled || row.existing)
    .map((row) => ({
      user_id: row.user_id,
      penalty: row.penalty,
      enabled: row.enabled,
    }))
}

async function submit(): Promise<void> {
  const name = form.name.trim()
  if (!name) {
    ElMessage.warning('请输入队列名')
    return
  }
  if (form.ring_timeout_seconds < 1 || form.ring_timeout_seconds > 55) {
    ElMessage.warning('振铃超时必须在 1–55 秒之间')
    return
  }
  if (form.max_waiting_calls < -1 || form.max_waiting_calls > 10000) {
    ElMessage.warning('等待人数上限必须在 -1–10000 之间')
    return
  }
  const body = {
    name,
    strategy: form.strategy,
    max_wait_seconds: form.max_wait_seconds,
    ring_timeout_seconds: form.ring_timeout_seconds,
    retry_delay_seconds: form.retry_delay_seconds,
    wrap_up_seconds: form.wrap_up_seconds,
    disposition_required: form.disposition_required,
    max_waiting_calls: form.max_waiting_calls,
    service_level_target_seconds: form.service_level_target_seconds,
    moh: form.moh.trim(),
    tts_engine: form.tts_engine.trim(),
    tts_voice: form.tts_voice.trim(),
    announce_template: form.announce_template.trim(),
    announce_interval_seconds: form.announce_interval_seconds,
    enabled: form.enabled,
    members: payloadMembers(),
  }
  submitting.value = true
  try {
    const result = editingName.value
      ? await runConfigWrite(
          () => updateQueue(editingName.value as string, { ...body, revision: form.revision }),
          {
            successMessage: '队列已保存',
            fallbackError: '保存队列失败',
            conflictMessage: '该队列已被其他人修改。加载最新数据会覆盖当前未保存的内容。',
            onConflict: reloadCurrentQueue,
          },
        )
      : await runConfigWrite(() => createQueue(body), {
          successMessage: '队列已创建',
          fallbackError: '创建队列失败',
          onConflict: load,
        })
    if (result.outcome === 'saved') {
      dialogVisible.value = false
      if (editingName.value) await load()
      else handleReset()
    }
  } finally {
    submitting.value = false
  }
}

async function handleDelete(queue: QueueDefinition): Promise<void> {
  try {
    await ElMessageBox.confirm(
      `确认删除队列 ${queue.name}？等待中的来电会被释放并走 @error 路由。`,
      '删除队列',
      { type: 'warning', confirmButtonText: '删除', cancelButtonText: '取消' },
    )
  } catch {
    return
  }
  const result = await runConfigWrite(() => deleteQueue(queue.name), {
    successMessage: '队列已删除',
    fallbackError: '删除队列失败',
    onConflict: load,
  })
  if (result.outcome === 'saved') await afterDelete()
}

onMounted(() => {
  void load()
  void loadUsers()
})

useRefreshOnActivated(() => {
  void load()
  void loadUsers()
})
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">队列管理</h2>
      <div class="header-actions">
        <el-button :loading="loading" :icon="Refresh" @click="load">刷新</el-button>
        <el-button v-if="auth.canAction('setting.queue.create')" type="primary" :icon="Plus" @click="openCreate">新增队列</el-button>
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
      <div class="filters">
        <label class="filter-field"><span class="filter-field__label">队列名</span><el-input v-model="keyword" placeholder="搜索队列名" clearable class="filter-input">
          <template #prefix><el-icon><Search /></el-icon></template>
        </el-input></label>
        <label class="filter-field"><span class="filter-field__label">启用状态</span><el-select v-model="enabledFilter" placeholder="启用状态" clearable class="filter-select">
          <el-option label="已启用" value="enabled" />
          <el-option label="已禁用" value="disabled" />
        </el-select></label>
        <el-button type="primary" :icon="Search" @click="handleSearch">查询</el-button>
        <el-button @click="handleReset">重置</el-button>
      </div>
      <el-table border :data="queues" v-loading="loading" empty-text="暂无队列">
        <el-table-column prop="name" label="队列名" min-width="120" />
        <el-table-column label="策略" width="120">
          <template #default="{ row }">{{ queueStrategyLabel(row.strategy) }}</template>
        </el-table-column>
        <el-table-column label="成员" width="90">
          <template #default="{ row }">
            {{ enabledMemberCount(row) }} / {{ (row.members ?? []).length }}
          </template>
        </el-table-column>
        <el-table-column prop="max_wait_seconds" label="最长等待(s)" width="110" />
        <el-table-column prop="ring_timeout_seconds" label="振铃超时(s)" width="110" />
        <el-table-column prop="wrap_up_seconds" label="话后(s)" width="90" />
        <el-table-column label="结果码" width="90">
          <template #default="{ row }">
            <el-tag v-if="row.disposition_required" size="small" type="warning">必填</el-tag>
            <span v-else class="muted">可选</span>
          </template>
        </el-table-column>
        <el-table-column label="等待上限" width="100">
          <template #default="{ row }">
            {{ row.max_waiting_calls === -1 ? '不限' : row.max_waiting_calls === 0 ? '自动' : row.max_waiting_calls }}
          </template>
        </el-table-column>
        <el-table-column label="状态" width="80">
          <template #default="{ row }">
            <el-tag size="small" :type="row.enabled ? 'success' : 'danger'">
              {{ row.enabled ? '启用' : '禁用' }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="80" fixed="right">
          <template #default="{ row }">
            <RowActionButton v-if="auth.canAction('setting.queue.edit')" :icon="EditPen" label="编辑" @click="openEdit(row)" />
            <RowActionButton v-if="auth.canAction('setting.queue.delete')" :icon="Delete" label="删除" type="danger" @click="handleDelete(row)" />
          </template>
        </el-table-column>
      </el-table>
      <TablePagination
        :page="page"
        :page-size="pageSize"
        :total="total"
        @update:page="setPage"
        @update:page-size="setPageSize"
      />
    </el-card>

    <el-dialog
      v-model="dialogVisible"
      :title="editingName ? `编辑队列 ${editingName}` : '新增队列'"
      width="760px"
      destroy-on-close
    >
      <el-form label-width="130px" @submit.prevent="submit">
        <el-row :gutter="16">
          <el-col :span="12">
            <el-form-item label="队列名" required>
              <el-input v-model="form.name" :disabled="editingName !== null" />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="路由策略">
              <el-select v-model="form.strategy" class="full-width">
                <el-option label="最长空闲优先" value="longest_idle_agent" />
                <el-option label="轮询" value="round_robin" />
                <el-option label="最少接听优先" value="fewest_calls" />
                <el-option label="最短累计通话优先" value="least_talk_time" />
                <el-option label="随机分配" value="random" />
              </el-select>
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="最长等待(s)">
              <el-input-number v-model="form.max_wait_seconds" :min="0" :max="86400" />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="振铃超时(s)">
              <el-input-number v-model="form.ring_timeout_seconds" :min="1" :max="55" />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="重试间隔(s)">
              <el-input-number v-model="form.retry_delay_seconds" :min="0" :max="3600" />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="话后处理(s)">
              <el-input-number v-model="form.wrap_up_seconds" :min="0" :max="3600" />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="要求结果码">
              <el-switch v-model="form.disposition_required" />
              <div class="switch-hint">开启后坐席必须选择结果码才能结束话后处理</div>
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="等待人数上限">
              <el-input-number v-model="form.max_waiting_calls" :min="-1" :max="10000" />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="SLA 目标(s)">
              <el-input-number v-model="form.service_level_target_seconds" :min="0" :max="86400" />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="等待音乐">
              <el-input v-model="form.moh" placeholder="local_stream://default 或 none" />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="TTS 引擎">
              <el-input v-model="form.tts_engine" placeholder="tts_commandline" />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="TTS 声音">
              <el-input v-model="form.tts_voice" placeholder="zh" />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="播报间隔(s)">
              <el-input-number v-model="form.announce_interval_seconds" :min="0" :max="3600" />
            </el-form-item>
          </el-col>
          <el-col :span="24">
            <el-form-item label="播报模板">
              <el-input
                v-model="form.announce_template"
                placeholder="支持 {position}、{wait_seconds}、{queue}；间隔为 0 关闭"
              />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="启用">
              <el-switch v-model="form.enabled" />
            </el-form-item>
          </el-col>
        </el-row>

        <el-form-item label="队列成员">
          <div class="member-box">
            <div class="member-hint">
              只列出已启用且开启 ACD 的用户；取消勾选会以禁用成员保留在队列中。
            </div>
            <el-table border :data="memberRows" size="small" empty-text="没有可加入队列的 ACD 用户" max-height="240">
              <el-table-column label="用户" min-width="180">
                <template #default="{ row }">
                  {{ row.label }}
                  <el-tag v-if="!row.auto_eligible" size="small" type="warning">当前不可用</el-tag>
                </template>
              </el-table-column>
              <el-table-column label="Penalty" width="150">
                <template #default="{ row }">
                  <el-input-number v-model="row.penalty" :min="0" :max="100" size="small" />
                </template>
              </el-table-column>
              <el-table-column label="参与排队" width="110">
                <template #default="{ row }">
                  <el-switch v-model="row.enabled" />
                </template>
              </el-table-column>
            </el-table>
          </div>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="dialogVisible = false">取消</el-button>
        <el-button v-if="canSubmit" type="primary" :loading="submitting" @click="submit">保存</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.section {
  margin-bottom: 16px;
}

.header-actions {
  display: flex;
  gap: 8px;
}

.full-width {
  width: 100%;
}

.member-box {
  width: 100%;
}

.member-hint {
  color: var(--oc-text-3);
  font-size: 12px;
  margin-bottom: 6px;
}

.muted {
  color: var(--oc-text-3);
}

.switch-hint {
  margin-left: 10px;
  color: var(--oc-text-3);
  font-size: 12px;
}
</style>