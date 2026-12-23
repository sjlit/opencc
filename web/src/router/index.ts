import { createRouter, createWebHistory } from 'vue-router'

import DefaultLayout from '@/layouts/DefaultLayout.vue'
import { useAuthStore } from '@/stores/auth'

declare module 'vue-router' {
  interface RouteMeta {
    title?: string
    roles?: string[]
    public?: boolean
    menu?: string
    /** true 时页面进入 KeepAlive 缓存（按路由名纳入 include），切页签不销毁。 */
    keepAlive?: boolean
  }
}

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
          meta: { title: '运营总览', roles: ['admin', 'supervisor'], keepAlive: true },
        },
        {
          path: 'agents',
          name: 'agents',
          component: () => import('@/views/agents/AgentsMonitorView.vue'),
          meta: { title: '坐席状态', roles: ['admin', 'supervisor'], keepAlive: true },
        },
        {
          path: 'queues',
          name: 'queues',
          component: () => import('@/views/queues/QueueMonitorView.vue'),
          meta: { title: '排队等待', roles: ['admin', 'supervisor'], keepAlive: true },
        },
        {
          path: 'calls',
          name: 'calls',
          component: () => import('@/views/calls/CallListView.vue'),
          meta: { title: '实时通话', roles: ['admin', 'supervisor'], keepAlive: true },
        },
        {
          path: 'calls/:node/:callId',
          name: 'call-detail',
          component: () => import('@/views/calls/CallDetailView.vue'),
          meta: { title: '实时通话详情', roles: ['admin', 'supervisor'], menu: '/calls' },
        },
        {
          path: 'monitors',
          name: 'monitors',
          component: () => import('@/views/monitors/MonitorsView.vue'),
          meta: { title: '通话监听', roles: ['admin', 'supervisor'], keepAlive: true },
        },
        {
          path: 'cdr',
          name: 'cdr-list',
          component: () => import('@/views/cdr/CDRListView.vue'),
          meta: { title: '通话记录', roles: ['admin', 'supervisor'], keepAlive: true },
        },
        {
          path: 'cdr/queue-attempts',
          name: 'cdr-queue-attempts',
          component: () => import('@/views/cdr/QueueAttemptsView.vue'),
          meta: { title: '排队记录', roles: ['admin', 'supervisor'], keepAlive: true },
        },
        {
          path: 'cdr/:node/:callId',
          name: 'cdr-detail',
          component: () => import('@/views/cdr/CDRDetailView.vue'),
          meta: { title: '通话记录详情', roles: ['admin', 'supervisor'], menu: '/cdr' },
        },
        {
          path: 'flow-runs',
          name: 'flow-runs',
          component: () => import('@/views/flow-runs/FlowRunsView.vue'),
          meta: { title: '流程记录', roles: ['admin', 'supervisor'], keepAlive: true },
        },
        {
          path: 'flow-runs/:runId',
          name: 'flow-run-detail',
          component: () => import('@/views/flow-runs/FlowRunDetailView.vue'),
          meta: { title: '流程记录详情', roles: ['admin', 'supervisor'], menu: '/flow-runs' },
        },
        {
          path: 'reports',
          name: 'reports',
          component: () => import('@/views/reports/ReportsView.vue'),
          meta: { title: '运营报表', roles: ['admin', 'supervisor'], keepAlive: true },
        },
        {
          path: 'config/users',
          name: 'config-users',
          component: () => import('@/views/config/UsersView.vue'),
          meta: { title: '用户管理', roles: ['admin'], keepAlive: true },
        },
        {
          path: 'config/devices',
          name: 'config-devices',
          component: () => import('@/views/config/DevicesView.vue'),
          meta: { title: '分机管理', roles: ['admin'], keepAlive: true },
        },
        {
          path: 'config/queues',
          name: 'config-queues',
          component: () => import('@/views/config/QueuesView.vue'),
          meta: { title: '队列管理', roles: ['admin'], keepAlive: true },
        },
        {
          path: 'config/trunks',
          name: 'config-trunks',
          component: () => import('@/views/config/TrunksView.vue'),
          meta: { title: '中继管理', roles: ['admin'], keepAlive: true },
        },
        {
          path: 'config/inbound-routes',
          name: 'config-inbound-routes',
          component: () => import('@/views/config/InboundRoutesView.vue'),
          meta: { title: '呼入路由', roles: ['admin'], keepAlive: true },
        },
        {
          path: 'config/outbound-routes',
          name: 'config-outbound-routes',
          component: () => import('@/views/config/OutboundRoutesView.vue'),
          meta: { title: '呼出路由', roles: ['admin'], keepAlive: true },
        },
        {
          path: 'config/flows',
          name: 'flows',
          component: () => import('@/views/config/FlowsView.vue'),
          meta: { title: '呼叫流程', roles: ['admin'], keepAlive: true },
        },
        {
          path: 'config/flows/:flowId',
          name: 'flow-edit',
          component: () => import('@/views/config/FlowEditorView.vue'),
          meta: { title: '流程编辑', roles: ['admin'], menu: '/config/flows' },
        },
        {
          path: 'audit-logs',
          name: 'audit-logs',
          component: () => import('@/views/audit/AuditLogsView.vue'),
          meta: { title: '审计日志', roles: ['admin'], keepAlive: true },
        },
        {
          path: 'dashboard',
          name: 'dashboard',
          component: () => import('@/views/dashboard/DashboardView.vue'),
          meta: { title: '系统状态', keepAlive: true },
        },
        {
          // 监控视觉改造 Demo（mock 数据，不进菜单，确认效果后再推广到正式页面）。
          path: 'demo/monitor-preview',
          name: 'monitor-demo',
          component: () => import('@/views/demo/MonitorDemoView.vue'),
          meta: { title: '监控改造Demo', roles: ['admin', 'supervisor'] },
        },
      ],
    },
    {
      path: '/wallboard',
      name: 'wallboard',
      component: () => import('@/views/wallboard/WallboardView.vue'),
      meta: { title: '监控大屏', roles: ['admin', 'supervisor'] },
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
  const publicPage = Boolean(to.meta.public)
  // Opening a public page (notably /login) without a session must not trigger
  // a silent refresh. Only restore there when a same-tab login hint exists so
  // an already signed-in user still gets redirected automatically.
  if (!auth.initialized && (!publicPage || (to.name === 'login' && auth.hasSessionHint()))) {
    await auth.restore()
  }
  if (publicPage) {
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
