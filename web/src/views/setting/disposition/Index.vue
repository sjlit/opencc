<script setup lang="ts">
defineOptions({ name: 'setting-disposition' })

import { computed, onMounted, reactive, ref } from 'vue'
import { useRefreshOnActivated } from '@/composables/useRefreshOnActivated'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Delete, EditPen, Plus, Refresh, Search } from '@element-plus/icons-vue'

import { listQueueOptions } from '@/apis/options'
import {
  createDispositionCode,
  deleteDispositionCode,
  listDispositionCodes,
  updateDispositionCode,
} from '@/apis/dispositions'
import type { DispositionCode, QueueOptionItem } from '@/apis/types'
import RowActionButton from '@/components/RowActionButton.vue'
import { useAuthStore } from '@/stores/auth'
import { runConfigWrite } from '@/utils/configMutation'
import { describeError } from '@/utils/errors'

/** Sentinel for the form and the filter: the code applies to every queue. */
const COMMON = '__common__'
const ALL = 'all'
const CODE_PATTERN = /^[a-z0-9][a-z0-9_-]{0,31}$/

const auth = useAuthStore()

const items = ref<DispositionCode[]>([])
const queues = ref<QueueOptionItem[]>([])
const loading = ref(false)
const errorMessage = ref('')
const keyword = ref('')
const queueFilter = ref(ALL)
const enabledFilter = ref('')

const dialogVisible = ref(false)
const submitting = ref(false)
const editingId = ref<number | null>(null)
const canSubmit = computed(() =>
  editingId.value
    ? auth.canAction('setting.disposition.edit')
    : auth.canAction('setting.disposition.create'),
)

const form = reactive({
  queue: COMMON,
  code: '',
  label: '',
  require_note: false,
  sort: 0,
  enabled: true,
  revision: 0,
})

const filtered = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  return items.value.filter((item) => {
    // Picking a queue shows what an agent of that queue may select: the
    // queue's own codes plus the domain-wide ones.
    if (queueFilter.value === COMMON) {
      if (item.queue_name) return false
    } else if (queueFilter.value !== ALL && item.queue_name && item.queue_name !== queueFilter.value) {
      return false
    }
    if (enabledFilter.value === 'enabled' && !item.enabled) return false
    if (enabledFilter.value === 'disabled' && item.enabled) return false
    if (kw && !`${item.code} ${item.label}`.toLowerCase().includes(kw)) return false
    return true
  })
})

function resetFilters(): void {
  keyword.value = ''
  queueFilter.value = ALL
  enabledFilter.value = ''
}

async function load(): Promise<void> {
  loading.value = true
  errorMessage.value = ''
  try {
    items.value = await listDispositionCodes()
  } catch (error) {
    errorMessage.value = describeError(error, '加载结果码失败')
  } finally {
    loading.value = false
  }
}

async function loadQueues(): Promise<void> {
  try {
    queues.value = await listQueueOptions({ limit: 200 })
  } catch {
    // Without queue access the queue name can still be typed by hand.
    queues.value = []
  }
}

function resetForm(): void {
  editingId.value = null
  form.queue = COMMON
  form.code = ''
  form.label = ''
  form.require_note = false
  form.sort = 0
  form.enabled = true
  form.revision = 0
}

function fillForm(item: DispositionCode): void {
  editingId.value = item.id
  form.queue = item.queue_name || COMMON
  form.code = item.code
  form.label = item.label
  form.require_note = item.require_note
  form.sort = item.sort
  form.enabled = item.enabled
  form.revision = item.revision
}

function openCreate(): void {
  resetForm()
  dialogVisible.value = true
}

function openEdit(item: DispositionCode): void {
  fillForm(item)
  dialogVisible.value = true
}

async function reloadEditing(): Promise<void> {
  await load()
  if (editingId.value === null) return
  const latest = items.value.find((item) => item.id === editingId.value)
  if (latest) fillForm(latest)
}

async function submit(): Promise<void> {
  const code = form.code.trim()
  const label = form.label.trim()
  if (!CODE_PATTERN.test(code)) {
    ElMessage.warning('结果码只能使用小写字母、数字、_ 和 -，以字母或数字开头，最长 32 位')
    return
  }
  if (!label) {
    ElMessage.warning('请输入结果码名称')
    return
  }
  const queueName = form.queue === COMMON ? '' : form.queue.trim()
  const body = {
    queue_name: queueName,
    code,
    label,
    require_note: form.require_note,
    sort: form.sort,
    enabled: form.enabled,
  }
  submitting.value = true
  try {
    const result = await runConfigWrite(
      () =>
        editingId.value
          ? updateDispositionCode(editingId.value, { ...body, revision: form.revision })
          : createDispositionCode(body),
      {
        successMessage: editingId.value ? '结果码已保存' : '结果码已创建',
        fallbackError: '保存结果码失败',
        conflictMessage: '该结果码已被其他人修改。加载最新数据会覆盖当前未保存的内容。',
        onConflict: reloadEditing,
      },
    )
    if (result.outcome === 'saved') {
      dialogVisible.value = false
      await load()
    }
  } finally {
    submitting.value = false
  }
}

async function handleDelete(item: DispositionCode): Promise<void> {
  const scope = item.queue_name ? `队列 ${item.queue_name}` : '全部队列'
  try {
    await ElMessageBox.confirm(
      `确认删除${scope}的结果码「${item.label}」（${item.code}）？已填写该结果码的通话记录不受影响。`,
      '删除结果码',
      { type: 'warning', confirmButtonText: '删除', cancelButtonText: '取消' },
    )
  } catch {
    return
  }
  const result = await runConfigWrite(() => deleteDispositionCode(item.id), {
    successMessage: '结果码已删除',
    fallbackError: '删除结果码失败',
    onConflict: load,
  })
  if (result.outcome === 'saved') await load()
}

onMounted(() => {
  void load()
  void loadQueues()
})

useRefreshOnActivated(() => {
  void load()
})
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">结果码</h2>
      <div class="header-actions">
        <el-button :loading="loading" :icon="Refresh" @click="load">刷新</el-button>
        <el-button
          v-if="auth.canAction('setting.disposition.create')"
          type="primary"
          :icon="Plus"
          @click="openCreate"
        >新增结果码</el-button>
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
        <label class="filter-field">
          <span class="filter-field__label">适用队列</span>
          <el-select v-model="queueFilter" placeholder="适用队列" class="filter-select">
            <el-option label="全部队列" :value="ALL" />
            <el-option label="通用（不限队列）" :value="COMMON" />
            <el-option v-for="queue in queues" :key="queue.name" :label="queue.label" :value="queue.name" />
          </el-select>
        </label>
        <label class="filter-field">
          <span class="filter-field__label">启用状态</span>
          <el-select v-model="enabledFilter" placeholder="启用状态" clearable class="filter-select">
            <el-option label="已启用" value="enabled" />
            <el-option label="已禁用" value="disabled" />
          </el-select>
        </label>
        <label class="filter-field">
          <span class="filter-field__label">关键字</span>
          <el-input v-model="keyword" placeholder="搜索结果码 / 名称" clearable class="filter-input">
            <template #prefix><el-icon><Search /></el-icon></template>
          </el-input>
        </label>
        <el-button @click="resetFilters">重置</el-button>
        <span class="muted filter-count">共 {{ filtered.length }} 条</span>
      </div>

      <div class="list-hint">
        结果码用于坐席话后小结。「通用」的结果码对所有队列可用；指定队列的结果码只在该队列的话后处理中提供。
        在队列管理中开启「要求结果码」后，坐席必须选择结果码才能结束话后处理。
      </div>

      <el-table border :data="filtered" v-loading="loading" empty-text="暂无结果码" max-height="640">
        <el-table-column label="适用队列" min-width="150">
          <template #default="{ row }">
            <el-tag v-if="row.queue_name" size="small" type="warning" effect="plain">{{ row.queue_name }}</el-tag>
            <el-tag v-else size="small" type="info" effect="plain">通用</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="结果码" min-width="130">
          <template #default="{ row }">
            <span class="mono">{{ row.code }}</span>
          </template>
        </el-table-column>
        <el-table-column prop="label" label="名称" min-width="160" />
        <el-table-column label="备注必填" width="100">
          <template #default="{ row }">{{ row.require_note ? '是' : '否' }}</template>
        </el-table-column>
        <el-table-column prop="sort" label="排序" width="80" />
        <el-table-column label="状态" width="90">
          <template #default="{ row }">
            <el-tag size="small" :type="row.enabled ? 'success' : 'danger'">
              {{ row.enabled ? '启用' : '禁用' }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="80" fixed="right">
          <template #default="{ row }">
            <RowActionButton
              v-if="auth.canAction('setting.disposition.edit')"
              :icon="EditPen"
              label="编辑"
              @click="openEdit(row)"
            />
            <RowActionButton
              v-if="auth.canAction('setting.disposition.delete')"
              :icon="Delete"
              label="删除"
              type="danger"
              @click="handleDelete(row)"
            />
          </template>
        </el-table-column>
      </el-table>
    </el-card>

    <el-dialog
      v-model="dialogVisible"
      :title="editingId ? '编辑结果码' : '新增结果码'"
      width="520px"
      destroy-on-close
    >
      <el-form label-width="100px" @submit.prevent="submit">
        <el-form-item label="适用队列">
          <el-select
            v-model="form.queue"
            filterable
            allow-create
            default-first-option
            class="full-width"
          >
            <el-option label="通用（不限队列）" :value="COMMON" />
            <el-option v-for="queue in queues" :key="queue.name" :label="queue.label" :value="queue.name" />
          </el-select>
          <div class="field-hint">
            指定队列时须为已存在的队列名；通用结果码适用于所有队列
          </div>
        </el-form-item>
        <el-form-item label="结果码" required>
          <el-input
            v-model="form.code"
            placeholder="如 sold、callback、not_interested"
            maxlength="32"
            :disabled="editingId !== null"
          />
          <div class="field-hint">小写字母、数字、_ 和 -，以字母或数字开头；用于 CDR 筛选，保存后不可修改</div>
        </el-form-item>
        <el-form-item label="名称" required>
          <el-input v-model="form.label" placeholder="坐席在话后处理中看到的名称" maxlength="64" />
        </el-form-item>
        <el-form-item label="备注必填">
          <el-switch v-model="form.require_note" />
          <span class="inline-hint">选择该结果码时坐席必须填写备注</span>
        </el-form-item>
        <el-form-item label="排序">
          <el-input-number v-model="form.sort" :min="0" :max="9999" />
          <span class="inline-hint">数值越小越靠前</span>
        </el-form-item>
        <el-form-item label="启用">
          <el-switch v-model="form.enabled" />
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

.filter-count {
  margin-left: auto;
}

.list-hint {
  margin-bottom: 12px;
  color: var(--oc-text-3);
  font-size: 12px;
  line-height: 1.6;
}

.mono {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 12px;
}

.muted {
  color: var(--oc-text-3);
  font-size: 12px;
}

.field-hint {
  margin-top: 4px;
  color: var(--oc-text-3);
  font-size: 12px;
  line-height: 1.4;
}

.inline-hint {
  margin-left: 10px;
  color: var(--oc-text-3);
  font-size: 12px;
}
</style>
