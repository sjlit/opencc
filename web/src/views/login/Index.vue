<script setup lang="ts">
import { reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage, type FormInstance, type FormRules } from 'element-plus'
import { Lock, User } from '@element-plus/icons-vue'

import { ApiError } from '@/apis/request'
import { useAuthStore } from '@/stores/auth'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()

const formRef = ref<FormInstance>()
const form = reactive({
  username: '',
  password: '',
})
const rules: FormRules = {
  username: [{ required: true, message: '请输入用户名', trigger: 'blur' }],
  password: [{ required: true, message: '请输入密码', trigger: 'blur' }],
}
const loading = ref(false)
const errorMessage = ref('')

function describeLoginError(error: unknown): string {
  if (error instanceof ApiError) {
    if (error.status === 429) return '登录尝试过于频繁，请稍后再试'
    if (error.status === 401) return '用户名或密码错误'
    return error.message
  }
  return '登录失败，请稍后重试'
}

async function submit(): Promise<void> {
  if (!formRef.value) return
  const valid = await formRef.value.validate().catch(() => false)
  if (!valid) return
  loading.value = true
  errorMessage.value = ''
  try {
    await auth.login(form.username.trim(), form.password)
    ElMessage.success('登录成功')
    const fallback = auth.landingPath()
    const rawRedirect = route.query.redirect
    let redirect = fallback
    if (typeof rawRedirect === 'string' && rawRedirect.startsWith('/') && !rawRedirect.startsWith('//')) {
      redirect = auth.canRoute(rawRedirect.split('?')[0] ?? rawRedirect) ? rawRedirect : fallback
    }
    await router.replace(redirect)
  } catch (error) {
    errorMessage.value = describeLoginError(error)
  } finally {
    loading.value = false
  }
}
</script>

<template>
  <div class="login-page">
    <el-card class="login-card" shadow="always">
      <div class="login-title">opencc 控制台</div>
      <div class="login-subtitle">呼叫中心调度核心服务</div>

      <el-alert
        v-if="errorMessage"
        :title="errorMessage"
        type="error"
        :closable="false"
        show-icon
        class="login-alert"
      />

      <el-form
        ref="formRef"
        :model="form"
        :rules="rules"
        label-position="top"
        @submit.prevent="submit"
      >
        <el-form-item label="用户名" prop="username">
          <el-input
            v-model="form.username"
            placeholder="请输入用户名"
            autocomplete="username"
            :prefix-icon="User"
          />
        </el-form-item>
        <el-form-item label="密码" prop="password">
          <el-input
            v-model="form.password"
            type="password"
            placeholder="请输入密码"
            autocomplete="current-password"
            show-password
            :prefix-icon="Lock"
          />
        </el-form-item>
        <el-form-item>
          <el-button type="primary" native-type="submit" :loading="loading" class="login-button">
            登录
          </el-button>
        </el-form-item>
      </el-form>
    </el-card>
  </div>
</template>

<style scoped>
.login-page {
  min-height: 100%;
  display: grid;
  place-items: center;
  padding: 24px;
  background: linear-gradient(
    135deg,
    var(--oc-sidebar-bg) 0%,
    color-mix(in srgb, var(--oc-primary) 45%, var(--oc-sidebar-bg)) 100%
  );
  box-sizing: border-box;
}

.login-card {
  width: 100%;
  max-width: 400px;
}

.login-title {
  font-size: 22px;
  font-weight: 600;
  text-align: center;
}

.login-subtitle {
  margin: 8px 0 24px;
  color: var(--oc-text-3);
  font-size: 13px;
  text-align: center;
}

.login-alert {
  margin-bottom: 16px;
}

.login-button {
  width: 100%;
}
</style>
