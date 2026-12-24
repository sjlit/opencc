<script setup lang="ts">
defineOptions({ name: 'route-flow' })
import { computed, onMounted, reactive, ref } from 'vue'

import { useRefreshOnActivated } from '@/composables/useRefreshOnActivated'
import { useRouter } from 'vue-router'
import { ElMessage } from 'element-plus'
import { Plus, Refresh, Search } from '@element-plus/icons-vue'

import { createFlow, listFlows, type FlowListQuery } from '@/apis/flows'
import type { FlowSummary, FlowWriteRequest } from '@/apis/types'
import TablePagination from '@/components/TablePagination.vue'
import { usePagedList } from '@/composables/usePagedList'
import { runConfigWrite } from '@/utils/configMutation'
import { useAuthStore } from '@/stores/auth'
import { formatDateTime } from '@/utils/format'

const router = useRouter()
const auth = useAuthStore()

const keyword = ref('')
const canCreate = computed(() => auth.canAction('route.flow.create'))
const canEdit = computed(() => auth.canAction('route.flow.edit'))

const {
  items: flows,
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
} = usePagedList<FlowSummary, FlowListQuery>((query) => listFlows(query), {
  initialFilters: () => ({}),
  errorMessage: '加载流程列表失败',
  pageSize: 20,
})

const dialogVisible = ref(false)
const submitting = ref(false)

const form = reactive({
  flow_id: '',
  name: '',
})

function handleSearch(): void {
  void search({ q: keyword.value.trim() || undefined })
}

function handleReset(): void {
  keyword.value = ''
  void reset()
}

function openCreate(): void {
  form.flow_id = ''
  form.name = ''
  dialogVisible.value = true
}

function starterDefinition(): FlowWriteRequest {
  return {
    name: form.name.trim(),
    start: 'hangup',
    nodes: [
      {
        id: 'hangup',
        title: '挂断',
        runnable: 'hangup',
        arguments: { cause: 'NORMAL_CLEARING' },
      },
    ],
  }
}

async function submit(): Promise<void> {
  const flowId = form.flow_id.trim()
  if (!flowId) {
    ElMessage.warning('请输入 flow_id（小写字母、数字、-、_）')
    return
  }
  if (!form.name.trim()) {
    ElMessage.warning('请输入流程名称')
    return
  }
  submitting.value = true
  try {
    const result = await runConfigWrite(
      () => createFlow({ ...starterDefinition(), flow_id: flowId }),
      {
        successMessage: '流程已创建，可在画布中继续编排',
        fallbackError: '创建流程失败',
        onConflict: load,
      },
    )
    if (result.outcome === 'saved') {
      dialogVisible.value = false
      await load()
      void router.push({ name: 'route-flow-edit', params: { flowId } })
    }
  } finally {
    submitting.value = false
  }
}

function openEdit(flow: FlowSummary): void {
  void router.push({ name: 'route-flow-edit', params: { flowId: flow.flow_id } })
}

onMounted(() => {
  void load()
})

useRefreshOnActivated(load)
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">呼叫流程</h2>
      <div class="header-actions">
        <el-button :loading="loading" :icon="Refresh" @click="load">刷新</el-button>
        <el-button v-if="canCreate" type="primary" :icon="Plus" @click="openCreate">新建流程</el-button>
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
        <label class="filter-field"><span class="filter-field__label">关键字</span><el-input v-model="keyword" placeholder="搜索 flow_id / 名称" clearable class="filter-input" /></label>
        <el-button type="primary" :icon="Search" @click="handleSearch">查询</el-button>
        <el-button @click="handleReset">重置</el-button>
      </div>

      <el-table border :data="flows" v-loading="loading" empty-text="暂无流程">
        <el-table-column prop="flow_id" label="Flow ID" min-width="150" />
        <el-table-column prop="name" label="名称" min-width="180" />
        <el-table-column label="最新版本" width="100">
          <template #default="{ row }">v{{ row.latest_version }}</template>
        </el-table-column>
        <el-table-column label="当前发布" width="100">
          <template #default="{ row }">
            <el-tag size="small" type="success">v{{ row.active_version }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="更新时间" width="165">
          <template #default="{ row }">{{ formatDateTime(row.updated_at) }}</template>
        </el-table-column>
        <el-table-column v-if="canEdit" label="操作" width="110" fixed="right">
          <template #default="{ row }">
            <el-button v-if="canEdit" link type="primary" @click="openEdit(row)">画布编辑</el-button>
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
      <div class="hint">
        流程支持画布可视化编排与 JSON 编辑；校验、发布细节见 docs/flows.md。
      </div>
    </el-card>

    <el-dialog v-model="dialogVisible" title="新建流程" width="520px" destroy-on-close>
      <el-form label-width="86px" @submit.prevent="submit">
        <el-form-item label="Flow ID" required>
          <el-input
            v-model="form.flow_id"
            placeholder="小写字母、数字、-、_，例如 support_main"
          />
        </el-form-item>
        <el-form-item label="名称" required>
          <el-input v-model="form.name" maxlength="128" placeholder="流程显示名称" />
        </el-form-item>
        <div class="dialog-hint">
          创建后进入画布并自动发布 v1（默认包含一个挂断节点），可继续添加节点后保存为新版本再发布。
        </div>
      </el-form>
      <template #footer>
        <el-button @click="dialogVisible = false">取消</el-button>
        <el-button v-if="canCreate" type="primary" :loading="submitting" @click="submit">创建并编辑</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.section {
  margin-bottom: 12px;
}

.header-actions {
  display: flex;
  gap: 8px;
}



.hint {
  margin-top: 10px;
  color: var(--oc-text-3);
  font-size: 12px;
}

.dialog-hint {
  margin-left: 86px;
  color: var(--oc-text-3);
  font-size: 12px;
  line-height: 1.6;
}
</style>
