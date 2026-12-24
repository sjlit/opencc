<script setup lang="ts">
defineOptions({ name: 'setting-trunk' })

const auth = useAuthStore()
import { useAuthStore } from '@/stores/auth'
import { computed, onMounted, reactive, ref } from 'vue'

import { useRefreshOnActivated } from '@/composables/useRefreshOnActivated'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Delete, EditPen, Plus, Refresh, Search, View } from '@element-plus/icons-vue'

import { createTrunk, deleteTrunk, getTrunk, getTrunkState, listTrunks, updateTrunk, type TrunkListQuery } from '@/apis/trunks'
import type { Trunk, TrunkState } from '@/apis/types'
import TablePagination from '@/components/TablePagination.vue'
import RowActionButton from '@/components/RowActionButton.vue'
import { usePagedList } from '@/composables/usePagedList'
import { runConfigWrite } from '@/utils/configMutation'
import { describeError } from '@/utils/errors'
import { formatDateTime } from '@/utils/format'
import { trunkModeLabel } from '@/utils/telephony'

const keyword = ref('')

const {
  items: trunks,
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
} = usePagedList<Trunk, TrunkListQuery>((query) => listTrunks(query), {
  initialFilters: () => ({}),
  errorMessage: '加载 Trunk 列表失败',
  pageSize: 20,
})

const dialogVisible = ref(false)
const submitting = ref(false)
const editingName = ref<string | null>(null)
const canSubmit = computed(() =>
  editingName.value ? auth.canAction('setting.trunk.edit') : auth.canAction('setting.trunk.create'),
)
const form = reactive({
  name: '',
  trunk_mode: 'register',
  profile: 'default',
  gateway_name: '',
  proxy: '',
  transport: 'udp',
  username: '',
  password: '',
  from_domain: '',
  from_user: '',
  register_user: '',
  register_password: '',
  caller_id_name: '',
  caller_id_number: '',
  expire_seconds: 600,
  retry_seconds: 30,
  codec_prefs: '',
  enabled: true,
  revision: 0,
})

const stateDialogVisible = ref(false)
const stateLoading = ref(false)
const stateError = ref('')
const stateTitle = ref('')
const trunkState = ref<TrunkState | null>(null)

function handleSearch(): void {
  void search({ q: keyword.value.trim() || undefined })
}

function handleReset(): void {
  keyword.value = ''
  void reset()
}

function resetForm(): void {
  editingName.value = null
  form.name = ''
  form.trunk_mode = 'register'
  form.profile = 'default'
  form.gateway_name = ''
  form.proxy = ''
  form.transport = 'udp'
  form.username = ''
  form.password = ''
  form.from_domain = ''
  form.from_user = ''
  form.register_user = ''
  form.register_password = ''
  form.caller_id_name = ''
  form.caller_id_number = ''
  form.expire_seconds = 600
  form.retry_seconds = 30
  form.codec_prefs = ''
  form.enabled = true
  form.revision = 0
}

function fillTrunk(trunk: Trunk): void {
  editingName.value = trunk.name
  form.name = trunk.name
  form.trunk_mode = trunk.trunk_mode
  form.profile = trunk.profile || 'default'
  form.gateway_name = trunk.gateway_name ?? ''
  form.proxy = trunk.proxy ?? ''
  form.transport = trunk.transport || 'udp'
  form.username = trunk.username ?? ''
  form.password = ''
  form.from_domain = trunk.from_domain ?? ''
  form.from_user = trunk.from_user ?? ''
  form.register_user = trunk.register_user ?? ''
  form.register_password = ''
  form.caller_id_name = trunk.caller_id_name ?? ''
  form.caller_id_number = trunk.caller_id_number ?? ''
  form.expire_seconds = trunk.expire_seconds || 600
  form.retry_seconds = trunk.retry_seconds || 30
  form.codec_prefs = trunk.codec_prefs ?? ''
  form.enabled = trunk.enabled
  form.revision = trunk.revision
}

function openCreate(): void {
  resetForm()
  dialogVisible.value = true
}

function openEdit(trunk: Trunk): void {
  fillTrunk(trunk)
  dialogVisible.value = true
}

async function reloadCurrentTrunk(): Promise<void> {
  await load()
  if (editingName.value) {
    try {
      fillTrunk(await getTrunk(editingName.value))
    } catch {
      // keep current dialog values
    }
  }
  await loadCurrentState()
}

async function loadCurrentState(): Promise<void> {
  if (!stateDialogVisible.value || !stateTitle.value) return
  stateLoading.value = true
  stateError.value = ''
  try {
    trunkState.value = await getTrunkState(stateTitle.value)
  } catch (error) {
    trunkState.value = null
    stateError.value = describeError(error, '获取 Trunk 状态失败')
  } finally {
    stateLoading.value = false
  }
}

function openState(trunk: Trunk): void {
  stateTitle.value = trunk.name
  stateDialogVisible.value = true
  trunkState.value = null
  void loadCurrentState()
}

async function submit(): Promise<void> {
  const name = form.name.trim()
  if (!name) {
    ElMessage.warning('请输入 Trunk 名称')
    return
  }
  if (form.trunk_mode === 'register' && (!form.proxy.trim() || !form.username.trim())) {
    ElMessage.warning('register 模式需要填写 proxy 和 username')
    return
  }
  if (!editingName.value && form.trunk_mode === 'register' && !form.password) {
    ElMessage.warning('register 模式需要填写密码')
    return
  }
  if (form.trunk_mode === 'peer' && !form.proxy.trim()) {
    ElMessage.warning('peer 模式需要填写 proxy')
    return
  }
  if (form.trunk_mode === 'remote_register' && !form.register_user.trim()) {
    ElMessage.warning('remote_register 模式需要填写 register_user')
    return
  }
  if (!editingName.value && form.trunk_mode === 'remote_register' && !form.register_password) {
    ElMessage.warning('remote_register 模式需要填写注册密码')
    return
  }
  const isRemote = form.trunk_mode === 'remote_register'
  const isRegister = form.trunk_mode === 'register'
  const body = {
    name,
    trunk_mode: form.trunk_mode,
    profile: form.profile.trim() || 'default',
    caller_id_name: form.caller_id_name.trim(),
    caller_id_number: form.caller_id_number.trim(),
    enabled: form.enabled,
    gateway_name: isRemote ? '' : form.gateway_name.trim(),
    proxy: isRemote ? '' : form.proxy.trim(),
    transport: isRemote ? 'udp' : form.transport,
    username: isRegister ? form.username.trim() : '',
    ...(isRegister && form.password ? { password: form.password } : {}),
    from_domain: isRegister ? form.from_domain.trim() : '',
    from_user: isRegister ? form.from_user.trim() : '',
    register_user: isRemote ? form.register_user.trim() : '',
    ...(isRemote && form.register_password ? { register_password: form.register_password } : {}),
    expire_seconds: isRemote ? 0 : form.expire_seconds,
    retry_seconds: isRemote ? 0 : form.retry_seconds,
    codec_prefs: isRemote ? '' : form.codec_prefs.trim(),
  }
  submitting.value = true
  try {
    const result = editingName.value
      ? await runConfigWrite(
          () => updateTrunk(editingName.value as string, { ...body, revision: form.revision }),
          {
            successMessage: 'Trunk 已保存',
            fallbackError: '保存 Trunk 失败',
            conflictMessage: '该 Trunk 已被其他人修改。加载最新数据会覆盖当前未保存的内容。',
            onConflict: reloadCurrentTrunk,
          },
        )
      : await runConfigWrite(() => createTrunk(body), {
          successMessage: 'Trunk 已创建',
          fallbackError: '创建 Trunk 失败',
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

async function handleDelete(trunk: Trunk): Promise<void> {
  try {
    await ElMessageBox.confirm(`确认删除 Trunk ${trunk.name}？`, '删除 Trunk', {
      type: 'warning',
      confirmButtonText: '删除',
      cancelButtonText: '取消',
    })
  } catch {
    return
  }
  const result = await runConfigWrite(() => deleteTrunk(trunk.name), {
    successMessage: 'Trunk 已删除',
    fallbackError: '删除 Trunk 失败',
    onConflict: load,
  })
  if (result.outcome === 'saved') await afterDelete()
}

function registrationTagType(state: TrunkState): 'success' | 'info' | 'danger' {
  if (state.error) return 'danger'
  return state.registered ? 'success' : 'info'
}

onMounted(() => {
  void load()
})

useRefreshOnActivated(load)
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">中继管理</h2>
      <div class="header-actions">
        <el-button :loading="loading" :icon="Refresh" @click="load">刷新</el-button>
        <el-button v-if="auth.canAction('setting.trunk.create')" type="primary" :icon="Plus" @click="openCreate">新增中继</el-button>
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
        <label class="filter-field"><span class="filter-field__label">关键字</span><el-input v-model="keyword" placeholder="搜索名称 / 模式 / 网关 / 主叫" clearable class="filter-input" /></label>
        <el-button type="primary" :icon="Search" @click="handleSearch">查询</el-button>
        <el-button @click="handleReset">重置</el-button>
      </div>

      <el-table border :data="trunks" v-loading="loading" empty-text="暂无 Trunk">
        <el-table-column prop="name" label="名称" min-width="130" />
        <el-table-column label="模式" width="170">
          <template #default="{ row }">{{ trunkModeLabel(row.trunk_mode) }}</template>
        </el-table-column>
        <el-table-column prop="profile" label="Profile" width="90" />
        <el-table-column label="Proxy / 网关" min-width="190">
          <template #default="{ row }">
            <div>{{ row.proxy || '-' }}</div>
            <div class="muted">{{ row.gateway_name || row.register_user || '-' }}</div>
          </template>
        </el-table-column>
        <el-table-column prop="caller_id_number" label="主叫号码" width="130" />
        <el-table-column label="凭据" width="110">
          <template #default="{ row }">
            <el-tag v-if="row.password_set || row.register_password_set" size="small" type="success">
              {{ row.trunk_mode === 'remote_register' ? '注册密码已设' : '密码已设' }}
            </el-tag>
            <el-tag v-else size="small" type="info">无</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="状态" width="80">
          <template #default="{ row }">
            <el-tag size="small" :type="row.enabled ? 'success' : 'danger'">
              {{ row.enabled ? '启用' : '禁用' }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="更新时间" width="160">
          <template #default="{ row }">{{ formatDateTime(row.updated_at) }}</template>
        </el-table-column>
        <el-table-column label="操作" width="104" fixed="right">
          <template #default="{ row }">
            <RowActionButton :icon="View" label="状态" @click="openState(row)" />
            <RowActionButton v-if="auth.canAction('setting.trunk.edit')" :icon="EditPen" label="编辑" @click="openEdit(row)" />
            <RowActionButton v-if="auth.canAction('setting.trunk.delete')" :icon="Delete" label="删除" type="danger" @click="handleDelete(row)" />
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
      :title="editingName ? `编辑中继 ${editingName}` : '新增中继'"
      width="700px"
      destroy-on-close
    >
      <el-form label-width="130px" @submit.prevent="submit">
        <el-row :gutter="16">
          <el-col :span="12">
            <el-form-item label="名称" required>
              <el-input v-model="form.name" :disabled="editingName !== null" />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="模式">
              <el-select v-model="form.trunk_mode" :disabled="editingName !== null" class="full-width">
                <el-option label="IP 白名单 (peer)" value="peer" />
                <el-option label="FS 注册到线路 (register)" value="register" />
                <el-option label="外部网关注册到 FS (remote_register)" value="remote_register" />
              </el-select>
              <div v-if="editingName !== null" class="field-hint">模式创建后不可修改，如需切换请新建 Trunk</div>
            </el-form-item>
          </el-col>
          <el-col v-if="form.trunk_mode !== 'remote_register'" :span="12">
            <el-form-item label="Profile">
              <el-input v-model="form.profile" placeholder="default" />
            </el-form-item>
          </el-col>
          <el-col v-if="form.trunk_mode !== 'remote_register'" :span="12">
            <el-form-item label="Gateway 名称">
              <el-input v-model="form.gateway_name" placeholder="留空自动生成" />
            </el-form-item>
          </el-col>
          <template v-if="form.trunk_mode !== 'remote_register'">
            <el-col :span="12">
              <el-form-item label="Proxy" required>
                <el-input v-model="form.proxy" placeholder="sip.carrier.example:5060" />
              </el-form-item>
            </el-col>
            <el-col :span="12">
              <el-form-item label="传输">
                <el-select v-model="form.transport" class="full-width">
                  <el-option label="UDP" value="udp" />
                  <el-option label="TCP" value="tcp" />
                  <el-option label="TLS" value="tls" />
                </el-select>
              </el-form-item>
            </el-col>
          </template>
          <template v-if="form.trunk_mode === 'register'">
            <el-col :span="12">
              <el-form-item label="用户名" required>
                <el-input v-model="form.username" />
              </el-form-item>
            </el-col>
            <el-col :span="12">
              <el-form-item label="密码" :required="editingName === null">
                <el-input
                  v-model="form.password"
                  type="password"
                  show-password
                  :placeholder="editingName ? '留空保留原密码' : ''"
                />
              </el-form-item>
            </el-col>
            <el-col :span="12">
              <el-form-item label="From Domain">
                <el-input v-model="form.from_domain" />
              </el-form-item>
            </el-col>
            <el-col :span="12">
              <el-form-item label="From User">
                <el-input v-model="form.from_user" />
              </el-form-item>
            </el-col>
          </template>
          <template v-if="form.trunk_mode === 'remote_register'">
            <el-col :span="12">
              <el-form-item label="注册用户名" required>
                <el-input v-model="form.register_user" />
              </el-form-item>
            </el-col>
            <el-col :span="12">
              <el-form-item label="注册密码" :required="editingName === null">
                <el-input
                  v-model="form.register_password"
                  type="password"
                  show-password
                  :placeholder="editingName ? '留空保留原密码' : ''"
                />
              </el-form-item>
            </el-col>
          </template>
          <el-col :span="12">
            <el-form-item label="主叫显示名">
              <el-input v-model="form.caller_id_name" />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="主叫号码">
              <el-input v-model="form.caller_id_number" />
            </el-form-item>
          </el-col>
          <template v-if="form.trunk_mode !== 'remote_register'">
            <el-col :span="12">
              <el-form-item label="注册有效期(s)">
                <el-input-number v-model="form.expire_seconds" :min="0" :max="86400" />
              </el-form-item>
            </el-col>
            <el-col :span="12">
              <el-form-item label="重试间隔(s)">
                <el-input-number v-model="form.retry_seconds" :min="0" :max="3600" />
              </el-form-item>
            </el-col>
            <el-col :span="24">
              <el-form-item label="Codec 偏好">
                <el-input v-model="form.codec_prefs" />
              </el-form-item>
            </el-col>
          </template>
          <el-col :span="12">
            <el-form-item label="启用">
              <el-switch v-model="form.enabled" />
            </el-form-item>
          </el-col>
        </el-row>
      </el-form>
      <template #footer>
        <el-button @click="dialogVisible = false">取消</el-button>
        <el-button v-if="canSubmit" type="primary" :loading="submitting" @click="submit">保存</el-button>
      </template>
    </el-dialog>

    <el-dialog v-model="stateDialogVisible" :title="`中继状态：${stateTitle}`" width="620px">
      <div v-loading="stateLoading">
        <el-alert
          v-if="stateError"
          :title="stateError"
          type="error"
          show-icon
          :closable="false"
          class="section"
        />
        <template v-if="trunkState">
          <el-descriptions :column="2" border>
            <el-descriptions-item label="名称">{{ trunkState.name }}</el-descriptions-item>
            <el-descriptions-item label="模式">{{ trunkModeLabel(trunkState.trunk_mode) }}</el-descriptions-item>
            <el-descriptions-item label="启用">
              <el-tag size="small" :type="trunkState.enabled ? 'success' : 'danger'">
                {{ trunkState.enabled ? '启用' : '禁用' }}
              </el-tag>
            </el-descriptions-item>
            <el-descriptions-item label="Domain">{{ trunkState.domain }}</el-descriptions-item>
            <template v-if="trunkState.trunk_mode === 'remote_register'">
              <el-descriptions-item label="注册用户">{{ trunkState.register_user || '-' }}</el-descriptions-item>
              <el-descriptions-item label="注册状态">
                <el-tag size="small" :type="registrationTagType(trunkState)">
                  {{ trunkState.registered ? '已注册' : '未注册' }}
                </el-tag>
              </el-descriptions-item>
              <el-descriptions-item v-if="trunkState.registration?.contact" label="Contact" :span="2">
                {{ trunkState.registration.contact }}
              </el-descriptions-item>
            </template>
            <template v-else>
              <el-descriptions-item label="Gateway">{{ trunkState.gateway_name || '-' }}</el-descriptions-item>
              <el-descriptions-item label="节点">{{ trunkState.node || '-' }}</el-descriptions-item>
            </template>
          </el-descriptions>
          <el-alert
            v-if="trunkState.error"
            :title="trunkState.error"
            type="error"
            show-icon
            :closable="false"
            class="section-top"
          />
          <pre v-if="trunkState.gateway_status" class="code-block">{{ trunkState.gateway_status }}</pre>
        </template>
      </div>
      <template #footer>
        <el-button @click="stateDialogVisible = false">关闭</el-button>
        <el-button type="primary" :loading="stateLoading" @click="loadCurrentState">刷新</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.section {
  margin-bottom: 16px;
}

.section-top {
  margin-top: 14px;
}

.header-actions {
  display: flex;
  gap: 8px;
}



.full-width {
  width: 100%;
}

.muted {
  color: var(--oc-text-3);
  font-size: 12px;
}

.field-hint {
  color: var(--oc-text-3);
  font-size: 12px;
  line-height: 1.4;
  margin-top: 4px;
}

.code-block {
  margin: 14px 0 0;
  padding: 10px;
  background: var(--oc-bg-page);
  border-radius: 4px;
  font-size: 12px;
  overflow: auto;
  max-height: 260px;
  white-space: pre-wrap;
  word-break: break-all;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
}
</style>