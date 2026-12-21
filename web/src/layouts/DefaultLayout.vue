<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage, ElMessageBox, type FormInstance, type FormRules } from 'element-plus'
import {
  ArrowLeft,
  ArrowRight,
  Connection,
  DataAnalysis,
  DataBoard,
  DataLine,
  Document,
  Files,
  Guide,
  Headset,
  List,
  Microphone,
  Monitor,
  Odometer,
  Operation,
  Phone,
  Share,
  SwitchButton,
  Tickets,
  User,
} from '@element-plus/icons-vue'

import ConfigReloadBanner from '@/components/ConfigReloadBanner.vue'
import { useAuthStore } from '@/stores/auth'
import { useRealtimeStore } from '@/stores/realtime'
import { formatDateTime, roleLabel } from '@/utils/format'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const realtime = useRealtimeStore()

const activeMenu = computed(() => {
  if (route.path.startsWith('/calls')) return '/calls'
  if (route.path.startsWith('/config/flows')) return '/config/flows'
  if (route.path.startsWith('/cdr/') && route.path !== '/cdr/queue-attempts') return '/cdr'
  if (route.path.startsWith('/flow-runs/')) return '/flow-runs'
  return route.path
})

const realtimeStatusLabel = computed(() => {
  switch (realtime.status) {
    case 'connected':
      return '实时已连接'
    case 'connecting':
      return '实时连接中'
    case 'reconnecting':
      return '实时重连中'
    default:
      return '实时未连接'
  }
})

const realtimeStatusTag = computed<'success' | 'warning' | 'info' | 'danger'>(() => {
  switch (realtime.status) {
    case 'connected':
      return 'success'
    case 'connecting':
    case 'reconnecting':
      return 'warning'
    case 'closed':
      return 'danger'
    default:
      return 'info'
  }
})

const realtimeHint = computed(() => {
  if (realtime.lastMessageAt) {
    return `实时事件通道，最近消息：${formatDateTime(realtime.lastMessageAt)}`
  }
  return '实时事件通道'
})

watch(
  () => auth.canOperate,
  (canOperate) => {
    if (canOperate) realtime.start()
    else realtime.stop()
  },
  { immediate: true },
)

watch(
  () => realtime.errorSeq,
  () => {
    if (realtime.lastError) ElMessage.error(realtime.lastError)
  },
)

onBeforeUnmount(() => {
  realtime.stop()
})

const collapsed = ref(false)
const passwordDialogVisible = ref(false)
const passwordFormRef = ref<FormInstance>()
const passwordSubmitting = ref(false)
const passwordForm = reactive({
  oldPassword: '',
  newPassword: '',
  confirmPassword: '',
})

const passwordRules: FormRules = {
  oldPassword: [{ required: true, message: '请输入当前密码', trigger: 'blur' }],
  newPassword: [
    { required: true, message: '请输入新密码', trigger: 'blur' },
    { min: 8, message: '新密码至少 8 个字符', trigger: 'blur' },
  ],
  confirmPassword: [
    { required: true, message: '请再次输入新密码', trigger: 'blur' },
    {
      validator: (_rule, value: string, callback) => {
        if (value !== passwordForm.newPassword) {
          callback(new Error('两次输入的新密码不一致'))
          return
        }
        callback()
      },
      trigger: 'blur',
    },
  ],
}

const displayName = computed(() => auth.user?.display_name || auth.user?.username || '-')

function openPasswordDialog(): void {
  passwordForm.oldPassword = ''
  passwordForm.newPassword = ''
  passwordForm.confirmPassword = ''
  passwordDialogVisible.value = true
}

async function submitPassword(): Promise<void> {
  if (!passwordFormRef.value) return
  const valid = await passwordFormRef.value.validate().catch(() => false)
  if (!valid) return
  passwordSubmitting.value = true
  try {
    await auth.changePassword(passwordForm.oldPassword, passwordForm.newPassword)
    ElMessage.success('密码已修改，其他会话已失效')
    passwordDialogVisible.value = false
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : '修改密码失败')
  } finally {
    passwordSubmitting.value = false
  }
}

async function handleLogout(): Promise<void> {
  try {
    await ElMessageBox.confirm('确认退出当前账号？', '退出登录', {
      type: 'warning',
      confirmButtonText: '退出',
      cancelButtonText: '取消',
    })
  } catch {
    return
  }
  await realtime.stop()
  await auth.logout()
  await router.replace({ name: 'login' })
}
</script>

<template>
  <el-container class="layout">
    <el-aside :width="collapsed ? '64px' : '208px'" class="layout-aside">
      <div class="logo">{{ collapsed ? 'cc' : 'opencc 控制台' }}</div>
      <el-menu
        :default-active="activeMenu"
        :collapse="collapsed"
        router
        background-color="#1f2d3d"
        text-color="#c0c4cc"
        active-text-color="#409eff"
        class="layout-menu"
      >
        <template v-if="auth.canOperate">
          <div v-if="!collapsed" class="menu-group-title">运营监控</div>
          <el-menu-item index="/realtime">
            <el-icon><Monitor /></el-icon>
            <template #title>实时总览</template>
          </el-menu-item>
          <el-menu-item index="/agents">
            <el-icon><Headset /></el-icon>
            <template #title>坐席监控</template>
          </el-menu-item>
          <el-menu-item index="/queues">
            <el-icon><Tickets /></el-icon>
            <template #title>排队电话</template>
          </el-menu-item>
          <el-menu-item index="/calls">
            <el-icon><Phone /></el-icon>
            <template #title>通话</template>
          </el-menu-item>
          <el-menu-item index="/monitors">
            <el-icon><Microphone /></el-icon>
            <template #title>监听会话</template>
          </el-menu-item>
          <el-menu-item index="/reports">
            <el-icon><DataAnalysis /></el-icon>
            <template #title>运营报表</template>
          </el-menu-item>
          <el-menu-item index="/wallboard">
            <el-icon><DataBoard /></el-icon>
            <template #title>值班大屏</template>
          </el-menu-item>
        </template>
        <template v-if="auth.canOperate">
          <div v-if="!collapsed" class="menu-group-title">记录查询</div>
          <el-menu-item index="/cdr">
            <el-icon><Document /></el-icon>
            <template #title>通话记录</template>
          </el-menu-item>
          <el-menu-item index="/cdr/queue-attempts">
            <el-icon><List /></el-icon>
            <template #title>排队记录</template>
          </el-menu-item>
          <el-menu-item index="/flow-runs">
            <el-icon><DataLine /></el-icon>
            <template #title>流程运行</template>
          </el-menu-item>
        </template>
        <template v-if="auth.isAdmin">
          <div v-if="!collapsed" class="menu-group-title">配置中心</div>
          <el-menu-item index="/config/users">
            <el-icon><User /></el-icon>
            <template #title>用户管理</template>
          </el-menu-item>
          <el-menu-item index="/config/devices">
            <el-icon><Monitor /></el-icon>
            <template #title>设备管理</template>
          </el-menu-item>
          <el-menu-item index="/config/queues">
            <el-icon><Tickets /></el-icon>
            <template #title>队列管理</template>
          </el-menu-item>
          <el-menu-item index="/config/trunks">
            <el-icon><Connection /></el-icon>
            <template #title>Trunk 管理</template>
          </el-menu-item>
          <el-menu-item index="/config/inbound-routes">
            <el-icon><Guide /></el-icon>
            <template #title>呼入路由</template>
          </el-menu-item>
          <el-menu-item index="/config/outbound-routes">
            <el-icon><Share /></el-icon>
            <template #title>呼出路由</template>
          </el-menu-item>
          <el-menu-item index="/config/flows">
            <el-icon><Operation /></el-icon>
            <template #title>流程管理</template>
          </el-menu-item>
        </template>
        <div v-if="!collapsed" class="menu-group-title">系统</div>
        <el-menu-item index="/dashboard">
          <el-icon><Odometer /></el-icon>
          <template #title>系统状态</template>
        </el-menu-item>
        <el-menu-item v-if="auth.isAdmin" index="/audit-logs">
          <el-icon><Files /></el-icon>
          <template #title>审计日志</template>
        </el-menu-item>
      </el-menu>
    </el-aside>

    <el-container class="layout-main">
      <el-header class="layout-header">
        <el-button text circle :aria-label="collapsed ? '展开菜单' : '收起菜单'" @click="collapsed = !collapsed">
          <el-icon>
            <ArrowRight v-if="collapsed" />
            <ArrowLeft v-else />
          </el-icon>
        </el-button>

        <div class="header-right">
          <el-tooltip v-if="auth.canOperate" :content="realtimeHint" placement="bottom">
            <el-tag size="small" :type="realtimeStatusTag" effect="plain" class="realtime-tag">
              <span class="status-dot" :class="`status-dot--${realtimeStatusTag}`"></span>
              {{ realtimeStatusLabel }}
            </el-tag>
          </el-tooltip>
          <el-dropdown trigger="click">
            <span class="user-trigger">
              <el-icon><User /></el-icon>
              <span>{{ displayName }}</span>
              <el-tag size="small" type="info">{{ roleLabel(auth.user?.role) }}</el-tag>
            </span>
            <template #dropdown>
              <el-dropdown-menu>
                <el-dropdown-item disabled>
                  {{ auth.user?.domain }} / {{ auth.user?.username }}
                </el-dropdown-item>
                <el-dropdown-item divided @click="openPasswordDialog">修改密码</el-dropdown-item>
                <el-dropdown-item @click="handleLogout">
                  <el-icon><SwitchButton /></el-icon>
                  退出登录
                </el-dropdown-item>
              </el-dropdown-menu>
            </template>
          </el-dropdown>
        </div>
      </el-header>

      <el-main class="layout-content">
        <el-alert
          v-if="auth.canOperate && realtime.status === 'reconnecting'"
          title="实时连接已断开，正在自动重连；当前页面数据可能不是最新。"
          type="warning"
          show-icon
          :closable="false"
          class="connection-banner"
        />
        <el-alert
          v-else-if="auth.canOperate && realtime.status === 'connecting'"
          title="正在连接实时事件通道…"
          type="info"
          show-icon
          :closable="false"
          class="connection-banner"
        />
        <ConfigReloadBanner />
        <router-view />
      </el-main>
    </el-container>

    <el-dialog v-model="passwordDialogVisible" title="修改密码" width="420px" destroy-on-close>
      <el-form
        ref="passwordFormRef"
        :model="passwordForm"
        :rules="passwordRules"
        label-width="88px"
        @submit.prevent="submitPassword"
      >
        <el-form-item label="当前密码" prop="oldPassword">
          <el-input v-model="passwordForm.oldPassword" type="password" show-password autocomplete="current-password" />
        </el-form-item>
        <el-form-item label="新密码" prop="newPassword">
          <el-input v-model="passwordForm.newPassword" type="password" show-password autocomplete="new-password" />
        </el-form-item>
        <el-form-item label="确认密码" prop="confirmPassword">
          <el-input v-model="passwordForm.confirmPassword" type="password" show-password autocomplete="new-password" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="passwordDialogVisible = false">取消</el-button>
        <el-button type="primary" :loading="passwordSubmitting" @click="submitPassword">确认修改</el-button>
      </template>
    </el-dialog>
  </el-container>
</template>

<style scoped>
.layout {
  height: 100%;
}

.layout-aside {
  display: flex;
  flex-direction: column;
  background: #1f2d3d;
  transition: width 0.2s;
  overflow: hidden;
}

.logo {
  height: 56px;
  display: flex;
  align-items: center;
  justify-content: center;
  color: #fff;
  font-size: 16px;
  font-weight: 600;
  white-space: nowrap;
  border-bottom: 1px solid rgba(255, 255, 255, 0.08);
}

.layout-menu {
  flex: 1;
  border-right: none;
}

.menu-group-title {
  padding: 12px 20px 4px;
  color: #7d8ba1;
  font-size: 12px;
  letter-spacing: 0.04em;
}

.realtime-tag {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.status-dot {
  display: inline-block;
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: #909399;
}

.status-dot--success {
  background: #67c23a;
}

.status-dot--warning {
  background: #e6a23c;
}

.status-dot--danger {
  background: #f56c6c;
}

.connection-banner {
  margin: 12px 20px 0;
}

.layout-main {
  min-width: 0;
}

.layout-header {
  height: 56px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  background: #fff;
  border-bottom: 1px solid #ebeef5;
}

.header-right {
  display: flex;
  align-items: center;
  gap: 12px;
}

.user-trigger {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  cursor: pointer;
  color: #303133;
  outline: none;
}

.layout-content {
  padding: 0;
  overflow: auto;
}
</style>
