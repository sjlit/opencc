import { createRouter, createWebHistory } from 'vue-router'

import DefaultLayout from '@/layouts/DefaultLayout.vue'
import { useAuthStore } from '@/stores/auth'

const router = createRouter({
  history: createWebHistory('/console/'),
  routes: [
    {
      path: '/login',
      name: 'login',
      component: () => import('@/views/login/LoginView.vue'),
      meta: { public: true, title: '登录' },
    },
    {
      path: '/',
      component: DefaultLayout,
      children: [
        { path: '', redirect: { name: 'realtime' } },
        {
          path: 'realtime',
          name: 'realtime',
          component: () => import('@/views/realtime/RealtimeOverviewView.vue'),
          meta: { title: '实时总览', roles: ['admin', 'supervisor'] },
        },
        {
          path: 'agents',
          name: 'agents',
          component: () => import('@/views/agents/AgentsMonitorView.vue'),
          meta: { title: '坐席监控', roles: ['admin', 'supervisor'] },
        },
        {
          path: 'queues',
          name: 'queues',
          component: () => import('@/views/queues/QueueMonitorView.vue'),
          meta: { title: '排队电话', roles: ['admin', 'supervisor'] },
        },
        {
          path: 'calls',
          name: 'calls',
          component: () => import('@/views/calls/CallListView.vue'),
          meta: { title: '通话', roles: ['admin', 'supervisor'] },
        },
        {
          path: 'calls/:node/:callId',
          name: 'call-detail',
          component: () => import('@/views/calls/CallDetailView.vue'),
          meta: { title: '通话详情', roles: ['admin', 'supervisor'] },
        },
        {
          path: 'monitors',
          name: 'monitors',
          component: () => import('@/views/monitors/MonitorsView.vue'),
          meta: { title: '监听会话', roles: ['admin', 'supervisor'] },
        },
        {
          path: 'dashboard',
          name: 'dashboard',
          component: () => import('@/views/dashboard/DashboardView.vue'),
          meta: { title: '系统状态' },
        },
      ],
    },
    {
      path: '/403',
      name: 'forbidden',
      component: () => import('@/views/error/ForbiddenView.vue'),
      meta: { public: true, title: '无权限' },
    },
    {
      path: '/:pathMatch(.*)*',
      name: 'not-found',
      component: () => import('@/views/error/NotFoundView.vue'),
      meta: { public: true, title: '页面不存在' },
    },
  ],
  scrollBehavior: () => ({ top: 0 }),
})

router.beforeEach(async (to) => {
  const auth = useAuthStore()
  if (!auth.initialized) {
    await auth.restore()
  }
  if (to.meta.public) {
    if (to.name === 'login' && auth.isAuthenticated) {
      return { name: auth.canOperate ? 'realtime' : 'dashboard' }
    }
    return true
  }
  if (!auth.isAuthenticated) {
    return {
      name: 'login',
      query: to.fullPath && to.fullPath !== '/' ? { redirect: to.fullPath } : {},
    }
  }
  const roles = to.meta.roles as string[] | undefined
  if (roles && roles.length > 0 && !auth.hasRole(roles)) {
    if (to.name === 'realtime' && !auth.canOperate) {
      return { name: 'dashboard' }
    }
    return { name: 'forbidden' }
  }
  return true
})

router.afterEach((to) => {
  const title = typeof to.meta.title === 'string' ? to.meta.title : ''
  document.title = title ? `${title} - opencc` : 'opencc 控制台'
})

export default router
