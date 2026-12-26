<script setup lang="ts">
defineOptions({ name: 'route-calendar' })

import { computed, onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Delete, EditPen, Plus, Refresh } from '@element-plus/icons-vue'

import {
  createCalendar,
  deleteCalendar,
  listCalendars,
  updateCalendar,
} from '@/apis/calendars'
import type { CalendarItem, CalendarRules } from '@/apis/types'
import PageHeader from '@/components/PageHeader.vue'
import RowActionButton from '@/components/RowActionButton.vue'
import { useAuthStore } from '@/stores/auth'
import { describeError } from '@/utils/errors'

const auth = useAuthStore()

const items = ref<CalendarItem[]>([])
const loading = ref(false)
const errorMessage = ref('')

const dialogVisible = ref(false)
const submitting = ref(false)
const editingName = ref<string | null>(null)
const canSubmit = computed(() =>
  editingName.value
    ? auth.canAction('route.calendar.edit')
    : auth.canAction('route.calendar.create'),
)

interface WeeklyRow {
  weekday: number
  start: string
  end: string
}

interface RangeRow {
  start: string
  end: string
}

interface ExceptionRow {
  mode: 'date' | 'range'
  date: string
  start_date: string
  end_date: string
  closed: boolean
  ranges: RangeRow[]
}

const WEEKDAYS = [
  { value: 1, label: '周一' },
  { value: 2, label: '周二' },
  { value: 3, label: '周三' },
  { value: 4, label: '周四' },
  { value: 5, label: '周五' },
  { value: 6, label: '周六' },
  { value: 7, label: '周日' },
]

const form = reactive({
  name: '',
  display_name: '',
  enabled: true,
  revision: 0,
  weekly: [] as WeeklyRow[],
  exceptions: [] as ExceptionRow[],
})

const weekdayLabel = (value: number) => WEEKDAYS.find((item) => item.value === value)?.label ?? String(value)

function weeklySummary(item: CalendarItem): string {
  const weekly = item.rules?.weekly ?? []
  if (!weekly.length) return '未配置工作日'
  return weekly
    .slice(0, 3)
    .map((rule) => `${weekdayLabel(rule.weekday)} ${rule.start}-${rule.end}`)
    .join('；') + (weekly.length > 3 ? ` 等 ${weekly.length} 条` : '')
}

async function load(): Promise<void> {
  loading.value = true
  try {
    items.value = await listCalendars()
    errorMessage.value = ''
  } catch (error) {
    errorMessage.value = describeError(error, '加载日历列表失败')
  } finally {
    loading.value = false
  }
}

function resetForm(): void {
  editingName.value = null
  form.name = ''
  form.display_name = ''
  form.enabled = true
  form.revision = 0
  form.weekly = [1, 2, 3, 4, 5].map((weekday) => ({ weekday, start: '09:00', end: '18:00' }))
  form.exceptions = []
}

function toWeeklyRow(row: CalendarRules['weekly'][number]): WeeklyRow {
  return { weekday: row.weekday, start: row.start, end: row.end }
}

function toExceptionRow(row: NonNullable<CalendarRules['exceptions']>[number]): ExceptionRow {
  return {
    mode: row.date ? 'date' : 'range',
    date: row.date ?? '',
    start_date: row.start_date ?? '',
    end_date: row.end_date ?? '',
    closed: row.closed,
    ranges: (row.ranges ?? []).map((range) => ({ start: range.start, end: range.end })),
  }
}

function fillForm(item: CalendarItem): void {
  editingName.value = item.name
  form.name = item.name
  form.display_name = item.display_name
  form.enabled = item.enabled
  form.revision = item.revision
  form.weekly = (item.rules?.weekly ?? []).map(toWeeklyRow)
  form.exceptions = (item.rules?.exceptions ?? []).map(toExceptionRow)
}

function openCreate(): void {
  resetForm()
  dialogVisible.value = true
}

function openEdit(item: CalendarItem): void {
  fillForm(item)
  dialogVisible.value = true
}

function addWeekly(): void {
  form.weekly.push({ weekday: 1, start: '09:00', end: '18:00' })
}

function removeWeekly(index: number): void {
  form.weekly.splice(index, 1)
}

function addException(): void {
  form.exceptions.push({
    mode: 'date',
    date: '',
    start_date: '',
    end_date: '',
    closed: true,
    ranges: [],
  })
}

function removeException(index: number): void {
  form.exceptions.splice(index, 1)
}

function addExceptionRange(exception: ExceptionRow): void {
  exception.ranges.push({ start: '09:00', end: '18:00' })
}

function removeExceptionRange(exception: ExceptionRow, index: number): void {
  exception.ranges.splice(index, 1)
}

function buildRules(): CalendarRules {
  return {
    weekly: form.weekly.map((row) => ({
      weekday: row.weekday,
      start: row.start.trim(),
      end: row.end.trim(),
    })),
    exceptions: form.exceptions.map((row) => {
      const base = row.mode === 'date'
        ? { date: row.date.trim() }
        : { start_date: row.start_date.trim(), end_date: row.end_date.trim() }
      return {
        ...base,
        closed: row.closed,
        ranges: row.closed
          ? []
          : row.ranges.map((range) => ({ start: range.start.trim(), end: range.end.trim() })),
      }
    }),
  }
}

async function submit(): Promise<void> {
  if (!editingName.value && !form.name.trim()) {
    ElMessage.warning('请输入日历名称')
    return
  }
  if (!form.display_name.trim()) {
    ElMessage.warning('请输入显示名称')
    return
  }
  submitting.value = true
  try {
    const body = {
      name: form.name.trim(),
      display_name: form.display_name.trim(),
      rules: buildRules(),
      enabled: form.enabled,
      revision: form.revision,
    }
    if (editingName.value) {
      await updateCalendar(editingName.value, body)
      ElMessage.success('日历已更新')
    } else {
      await createCalendar(body)
      ElMessage.success('日历已创建')
    }
    dialogVisible.value = false
    await load()
  } catch (error) {
    ElMessage.error(describeError(error, '保存日历失败'))
  } finally {
    submitting.value = false
  }
}

async function remove(item: CalendarItem): Promise<void> {
  try {
    await ElMessageBox.confirm(`确认删除日历 ${item.name}？`, '删除日历', {
      type: 'warning',
      confirmButtonText: '删除',
      cancelButtonText: '取消',
    })
  } catch {
    return
  }
  try {
    await deleteCalendar(item.name)
    ElMessage.success('日历已删除')
    await load()
  } catch (error) {
    ElMessage.error(describeError(error, '删除日历失败'))
  }
}

onMounted(load)
</script>

<template>
  <div class="page">
    <PageHeader title="日历管理" description="配置工作日时间段与工作日历例外，供流程中的“日历路由”节点使用" />

    <el-alert v-if="errorMessage" :title="errorMessage" type="error" show-icon :closable="false" class="section" />

    <el-card shadow="never">
      <div class="toolbar">
        <el-button :icon="Refresh" :loading="loading" @click="load">刷新</el-button>
        <el-button
          v-if="auth.canAction('route.calendar.create')"
          type="primary"
          :icon="Plus"
          @click="openCreate"
        >新建日历</el-button>
      </div>
      <el-table v-loading="loading" :data="items" empty-text="暂无日历" row-key="id">
        <el-table-column prop="name" label="名称" min-width="140" />
        <el-table-column prop="display_name" label="显示名称" min-width="160" />
        <el-table-column label="时间段" min-width="280">
          <template #default="{ row }">{{ weeklySummary(row) }}</template>
        </el-table-column>
        <el-table-column prop="revision" label="版本" width="80" />
        <el-table-column label="状态" width="100">
          <template #default="{ row }">
            <el-tag :type="row.enabled ? 'success' : 'info'" size="small">{{ row.enabled ? '启用' : '停用' }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="170" fixed="right">
          <template #default="{ row }">
            <RowActionButton
              v-if="auth.canAction('route.calendar.edit')"
              :icon="EditPen"
              label="编辑"
              @click="openEdit(row)"
            />
            <RowActionButton
              v-if="auth.canAction('route.calendar.delete')"
              :icon="Delete"
              label="删除"
              type="danger"
              @click="remove(row)"
            />
          </template>
        </el-table-column>
      </el-table>
    </el-card>

    <el-dialog
      v-model="dialogVisible"
      :title="editingName ? `编辑日历 ${editingName}` : '新建日历'"
      width="780px"
      destroy-on-close
      :close-on-click-modal="false"
    >
      <el-form label-width="110px" @submit.prevent="submit">
        <el-form-item label="名称" required>
          <el-input v-model="form.name" :disabled="editingName !== null" placeholder="例如 workday" />
        </el-form-item>
        <el-form-item label="显示名称" required>
          <el-input v-model="form.display_name" placeholder="例如 工作日" />
        </el-form-item>
        <el-form-item label="启用">
          <el-switch v-model="form.enabled" />
        </el-form-item>

        <el-form-item label="工作日时间段">
          <div class="editor-block">
            <div v-for="(row, index) in form.weekly" :key="index" class="editor-row">
              <el-select v-model="row.weekday" class="weekday-select">
                <el-option v-for="day in WEEKDAYS" :key="day.value" :label="day.label" :value="day.value" />
              </el-select>
              <el-input v-model="row.start" class="time-input" placeholder="09:00" />
              <span class="sep">至</span>
              <el-input v-model="row.end" class="time-input" placeholder="18:00" />
              <el-button link type="danger" :icon="Delete" @click="removeWeekly(index)">删除</el-button>
            </div>
            <el-button link type="primary" :icon="Plus" @click="addWeekly">添加时间段</el-button>
            <div class="hint">时间为服务器时区的 HH:MM；结束早于开始表示跨午夜，24:00 表示到当天结束</div>
          </div>
        </el-form-item>

        <el-form-item label="例外日期">
          <div class="editor-block">
            <div v-for="(item, index) in form.exceptions" :key="index" class="exception-block">
              <div class="editor-row">
                <el-radio-group v-model="item.mode">
                  <el-radio value="date">单日</el-radio>
                  <el-radio value="range">日期区间</el-radio>
                </el-radio-group>
                <template v-if="item.mode === 'date'">
                  <el-input v-model="item.date" class="date-input" placeholder="YYYY-MM-DD" />
                </template>
                <template v-else>
                  <el-input v-model="item.start_date" class="date-input" placeholder="开始 YYYY-MM-DD" />
                  <span class="sep">至</span>
                  <el-input v-model="item.end_date" class="date-input" placeholder="结束 YYYY-MM-DD" />
                </template>
                <el-checkbox v-model="item.closed">全天关闭</el-checkbox>
                <el-button link type="danger" :icon="Delete" @click="removeException(index)">删除</el-button>
              </div>
              <div v-if="!item.closed" class="exception-ranges">
                <div v-for="(range, rangeIndex) in item.ranges" :key="rangeIndex" class="editor-row">
                  <el-input v-model="range.start" class="time-input" placeholder="09:00" />
                  <span class="sep">至</span>
                  <el-input v-model="range.end" class="time-input" placeholder="18:00" />
                  <el-button link type="danger" :icon="Delete" @click="removeExceptionRange(item, rangeIndex)">删除</el-button>
                </div>
                <el-button link type="primary" :icon="Plus" @click="addExceptionRange(item)">添加开放时段</el-button>
              </div>
            </div>
            <el-button link type="primary" :icon="Plus" @click="addException">添加例外日期</el-button>
            <div class="hint">例外优先于工作日规则；关闭后忽略时间段，“不关闭且无时间段”时回落到工作日规则</div>
          </div>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="dialogVisible = false">取消</el-button>
        <el-button type="primary" :loading="submitting" :disabled="!canSubmit" @click="submit">保存</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.section {
  margin-bottom: var(--oc-space-4);
}
.toolbar {
  display: flex;
  justify-content: flex-end;
  gap: var(--oc-space-2);
  margin-bottom: var(--oc-space-3);
}
.editor-block {
  width: 100%;
}
.editor-row {
  display: flex;
  align-items: center;
  gap: var(--oc-space-2);
  margin-bottom: var(--oc-space-2);
}
.exception-block {
  padding: var(--oc-space-2);
  margin-bottom: var(--oc-space-2);
  border: 1px solid var(--oc-border);
  border-radius: var(--oc-radius-card);
}
.exception-ranges {
  margin-left: var(--oc-space-4);
}
.weekday-select {
  width: 100px;
}
.time-input {
  width: 100px;
}
.date-input {
  width: 155px;
}
.sep {
  color: var(--oc-text-3);
}
.hint {
  margin-top: var(--oc-space-1);
  color: var(--oc-text-3);
  font-size: var(--oc-fs-xs);
}
</style>
