<script setup lang="ts">
defineOptions({ name: 'route-caller-list' })

import { computed, onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Delete, Download, EditPen, Plus, Refresh, Search, Upload } from '@element-plus/icons-vue'

import {
  addCallerEntries,
  deleteCallerEntry,
  deleteCallerList,
  exportCallerListCsv,
  importCallerEntries,
  listCallerEntries,
  listCallerLists,
  updateCallerList,
  createCallerList,
} from '@/apis/callerLists'
import type { CallerEntry, CallerList } from '@/apis/types'
import PageHeader from '@/components/PageHeader.vue'
import RowActionButton from '@/components/RowActionButton.vue'
import { useAuthStore } from '@/stores/auth'
import { describeError } from '@/utils/errors'

const auth = useAuthStore()

const lists = ref<CallerList[]>([])
const loading = ref(false)
const errorMessage = ref('')

// Metadata dialog
const dialogVisible = ref(false)
const submitting = ref(false)
const editingName = ref<string | null>(null)
const canSubmit = computed(() =>
  editingName.value
    ? auth.canAction('route.caller-list.edit')
    : auth.canAction('route.caller-list.create'),
)
const form = reactive({
  name: '',
  kind: 'custom',
  description: '',
  enabled: true,
  revision: 0,
})

const KIND_OPTIONS = [
  { value: 'custom', label: '自定义' },
  { value: 'vip', label: 'VIP' },
  { value: 'blacklist', label: '黑名单' },
  { value: 'whitelist', label: '白名单' },
]

async function load(): Promise<void> {
  loading.value = true
  try {
    lists.value = await listCallerLists()
    errorMessage.value = ''
  } catch (error) {
    errorMessage.value = describeError(error, '加载号码名单失败')
  } finally {
    loading.value = false
  }
}

function openCreate(): void {
  editingName.value = null
  form.name = ''
  form.kind = 'custom'
  form.description = ''
  form.enabled = true
  form.revision = 0
  dialogVisible.value = true
}

function openEdit(item: CallerList): void {
  editingName.value = item.name
  form.name = item.name
  form.kind = item.kind || 'custom'
  form.description = item.description
  form.enabled = item.enabled
  form.revision = item.revision
  dialogVisible.value = true
}

async function submit(): Promise<void> {
  if (!editingName.value && !form.name.trim()) {
    ElMessage.warning('请输入名单名称')
    return
  }
  submitting.value = true
  try {
    if (editingName.value) {
      await updateCallerList(editingName.value, {
        kind: form.kind.trim(),
        description: form.description.trim(),
        enabled: form.enabled,
        revision: form.revision,
      })
      ElMessage.success('号码名单已更新')
    } else {
      await createCallerList({
        name: form.name.trim(),
        kind: form.kind.trim(),
        description: form.description.trim(),
        enabled: form.enabled,
      })
      ElMessage.success('号码名单已创建')
    }
    dialogVisible.value = false
    await load()
  } catch (error) {
    ElMessage.error(describeError(error, '保存号码名单失败'))
  } finally {
    submitting.value = false
  }
}

async function remove(item: CallerList): Promise<void> {
  try {
    await ElMessageBox.confirm(`确认删除号码名单 ${item.name} 及其 ${item.entry_count} 个条目？`, '删除号码名单', {
      type: 'warning',
      confirmButtonText: '删除',
      cancelButtonText: '取消',
    })
  } catch {
    return
  }
  try {
    await deleteCallerList(item.name)
    ElMessage.success('号码名单已删除')
    await load()
  } catch (error) {
    ElMessage.error(describeError(error, '删除号码名单失败'))
  }
}

// ---- Entries ----

const entriesVisible = ref(false)
const activeList = ref<CallerList | null>(null)
const entries = ref<CallerEntry[]>([])
const entriesTotal = ref(0)
const entriesOffset = ref(0)
const entriesQuery = ref('')
const entriesLoading = ref(false)
const ENTRY_PAGE_SIZE = 20

const newEntry = reactive({ number: '', note: '' })
const addingEntry = ref(false)

// Import dialog
const importVisible = ref(false)
const importMode = ref<'replace' | 'append'>('append')
const importCsv = ref('')
const importing = ref(false)

const canEditEntries = computed(() => auth.canAction('route.caller-list.edit'))

function openEntries(item: CallerList): void {
  activeList.value = item
  entriesQuery.value = ''
  entriesOffset.value = 0
  entries.value = []
  entriesTotal.value = 0
  newEntry.number = ''
  newEntry.note = ''
  entriesVisible.value = true
  void loadEntries()
}

async function loadEntries(): Promise<void> {
  if (!activeList.value) return
  entriesLoading.value = true
  try {
    const data = await listCallerEntries(activeList.value.name, {
      q: entriesQuery.value.trim() || undefined,
      limit: ENTRY_PAGE_SIZE,
      offset: entriesOffset.value,
    })
    entries.value = data.items
    entriesTotal.value = data.total
  } catch (error) {
    ElMessage.error(describeError(error, '加载名单条目失败'))
  } finally {
    entriesLoading.value = false
  }
}

function searchEntries(): void {
  entriesOffset.value = 0
  void loadEntries()
}

function changeEntryPage(offset: number): void {
  entriesOffset.value = Math.max(0, offset)
  void loadEntries()
}

async function refreshActiveList(): Promise<void> {
  await load()
  if (!activeList.value) return
  const latest = lists.value.find((item) => item.name === activeList.value?.name)
  if (latest) activeList.value = latest
  await loadEntries()
}

async function addEntry(): Promise<void> {
  if (!activeList.value) return
  const number = newEntry.number.trim()
  if (!number) {
    ElMessage.warning('请输入号码')
    return
  }
  addingEntry.value = true
  try {
    const result = await addCallerEntries(activeList.value.name, [{ number, note: newEntry.note.trim() }])
    ElMessage.success(result.added ? '条目已添加' : '条目已更新')
    newEntry.number = ''
    newEntry.note = ''
    await refreshActiveList()
  } catch (error) {
    ElMessage.error(describeError(error, '添加条目失败'))
  } finally {
    addingEntry.value = false
  }
}

async function removeEntry(entry: CallerEntry): Promise<void> {
  if (!activeList.value) return
  try {
    await ElMessageBox.confirm(`确认从 ${activeList.value.name} 删除号码 ${entry.number}？`, '删除条目', {
      type: 'warning',
      confirmButtonText: '删除',
      cancelButtonText: '取消',
    })
  } catch {
    return
  }
  try {
    await deleteCallerEntry(activeList.value.name, entry.number)
    ElMessage.success('条目已删除')
    await refreshActiveList()
  } catch (error) {
    ElMessage.error(describeError(error, '删除条目失败'))
  }
}

function openImport(): void {
  importMode.value = 'append'
  importCsv.value = ''
  importVisible.value = true
}

async function submitImport(): Promise<void> {
  if (!activeList.value) return
  if (!importCsv.value.trim()) {
    ElMessage.warning('请粘贴 CSV 内容')
    return
  }
  importing.value = true
  try {
    const result = await importCallerEntries(activeList.value.name, importCsv.value, importMode.value)
    ElMessage.success(`已导入 ${result.count} 条（新增 ${result.added}，更新 ${result.updated}）`)
    importVisible.value = false
    entriesOffset.value = 0
    await refreshActiveList()
  } catch (error) {
    ElMessage.error(describeError(error, '导入 CSV 失败'))
  } finally {
    importing.value = false
  }
}

async function exportCsv(): Promise<void> {
  if (!activeList.value) return
  try {
    const csv = await exportCallerListCsv(activeList.value.name)
    const blob = new Blob([csv], { type: 'text/csv;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = url
    link.download = `${activeList.value.name}.csv`
    link.click()
    URL.revokeObjectURL(url)
  } catch (error) {
    ElMessage.error(describeError(error, '导出 CSV 失败'))
  }
}

onMounted(load)
</script>

<template>
  <div class="page">
    <PageHeader title="号码名单" description="维护号码集合，流程表达式 in_list(&quot;名单名&quot;) 会按主叫号码判断是否命中" />

    <el-alert v-if="errorMessage" :title="errorMessage" type="error" show-icon :closable="false" class="section" />

    <el-card shadow="never">
      <div class="toolbar">
        <el-button :icon="Refresh" :loading="loading" @click="load">刷新</el-button>
        <el-button
          v-if="auth.canAction('route.caller-list.create')"
          type="primary"
          :icon="Plus"
          @click="openCreate"
        >新建名单</el-button>
      </div>
      <el-table v-loading="loading" :data="lists" empty-text="暂无号码名单" row-key="id">
        <el-table-column prop="name" label="名称" min-width="150" />
        <el-table-column label="类型" width="110">
          <template #default="{ row }">
            <el-tag size="small" effect="plain">{{ KIND_OPTIONS.find((item) => item.value === row.kind)?.label ?? row.kind }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column prop="description" label="说明" min-width="220" show-overflow-tooltip />
        <el-table-column prop="entry_count" label="条目数" width="90" />
        <el-table-column prop="revision" label="版本" width="80" />
        <el-table-column label="状态" width="90">
          <template #default="{ row }">
            <el-tag :type="row.enabled ? 'success' : 'info'" size="small">{{ row.enabled ? '启用' : '停用' }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="230" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" @click="openEntries(row)">管理条目</el-button>
            <RowActionButton
              v-if="auth.canAction('route.caller-list.edit')"
              :icon="EditPen"
              label="编辑"
              @click="openEdit(row)"
            />
            <RowActionButton
              v-if="auth.canAction('route.caller-list.delete')"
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
      :title="editingName ? `编辑名单 ${editingName}` : '新建号码名单'"
      width="520px"
      destroy-on-close
      :close-on-click-modal="false"
    >
      <el-form label-width="90px" @submit.prevent="submit">
        <el-form-item label="名称" required>
          <el-input v-model="form.name" :disabled="editingName !== null" placeholder="例如 vip" />
        </el-form-item>
        <el-form-item label="类型">
          <el-select v-model="form.kind" filterable allow-create default-first-option class="full-width">
            <el-option v-for="item in KIND_OPTIONS" :key="item.value" :label="item.label" :value="item.value" />
          </el-select>
        </el-form-item>
        <el-form-item label="说明">
          <el-input v-model="form.description" type="textarea" :rows="2" maxlength="255" show-word-limit />
        </el-form-item>
        <el-form-item label="启用">
          <el-switch v-model="form.enabled" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="dialogVisible = false">取消</el-button>
        <el-button type="primary" :loading="submitting" :disabled="!canSubmit" @click="submit">保存</el-button>
      </template>
    </el-dialog>

    <el-dialog
      v-model="entriesVisible"
      :title="activeList ? `号码名单 · ${activeList.name}` : '号码名单'"
      width="780px"
      destroy-on-close
    >
      <div class="entries-toolbar">
        <div class="search-group">
          <el-input
            v-model="entriesQuery"
            placeholder="搜索号码"
            clearable
            class="search-input"
            @keyup.enter="searchEntries"
            @clear="searchEntries"
          />
          <el-button :icon="Search" @click="searchEntries">搜索</el-button>
        </div>
        <div class="entries-actions">
          <el-button :icon="Download" @click="exportCsv">导出 CSV</el-button>
          <el-button
            v-if="canEditEntries"
            :icon="Upload"
            @click="openImport"
          >导入 CSV</el-button>
        </div>
      </div>

      <div v-if="canEditEntries" class="add-entry">
        <el-input v-model="newEntry.number" placeholder="号码" class="number-input" />
        <el-input v-model="newEntry.note" placeholder="备注（可选）" />
        <el-button type="primary" :icon="Plus" :loading="addingEntry" @click="addEntry">添加</el-button>
      </div>

      <el-table v-loading="entriesLoading" :data="entries" empty-text="暂无条目" row-key="number" size="small">
        <el-table-column prop="number" label="号码" min-width="150" />
        <el-table-column prop="note" label="备注" min-width="220" />
        <el-table-column v-if="canEditEntries" label="操作" width="90" fixed="right">
          <template #default="{ row }">
            <RowActionButton :icon="Delete" label="删除" type="danger" @click="removeEntry(row)" />
          </template>
        </el-table-column>
      </el-table>
      <div class="entries-pager">
        <span class="muted">共 {{ entriesTotal }} 条</span>
        <el-button size="small" :disabled="entriesOffset === 0" @click="changeEntryPage(entriesOffset - ENTRY_PAGE_SIZE)">上一页</el-button>
        <el-button size="small" :disabled="entriesOffset + ENTRY_PAGE_SIZE >= entriesTotal" @click="changeEntryPage(entriesOffset + ENTRY_PAGE_SIZE)">下一页</el-button>
      </div>
    </el-dialog>

    <el-dialog v-model="importVisible" title="导入号码 CSV" width="560px" destroy-on-close>
      <el-form label-width="90px">
        <el-form-item label="导入方式">
          <el-radio-group v-model="importMode">
            <el-radio value="append">追加/更新</el-radio>
            <el-radio value="replace">替换全部</el-radio>
          </el-radio-group>
        </el-form-item>
        <el-form-item label="CSV 内容">
          <el-input
            v-model="importCsv"
            type="textarea"
            :rows="10"
            placeholder="number,note&#10;13800138000,VIP 客户&#10;13900139000,"
          />
          <div class="hint">支持带表头或无表头；每行 number,note；重复号码以最后一行为准</div>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="importVisible = false">取消</el-button>
        <el-button type="primary" :loading="importing" @click="submitImport">导入</el-button>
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
.full-width {
  width: 100%;
}
.entries-toolbar {
  display: flex;
  justify-content: space-between;
  gap: var(--oc-space-3);
  margin-bottom: var(--oc-space-3);
}
.search-group,
.entries-actions {
  display: flex;
  gap: var(--oc-space-2);
}
.search-input {
  width: 220px;
}
.add-entry {
  display: flex;
  gap: var(--oc-space-2);
  margin-bottom: var(--oc-space-3);
}
.number-input {
  width: 180px;
}
.entries-pager {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: var(--oc-space-2);
  margin-top: var(--oc-space-3);
}
.muted,
.hint {
  color: var(--oc-text-3);
  font-size: var(--oc-fs-xs);
}
.hint {
  margin-top: var(--oc-space-1);
}
</style>
