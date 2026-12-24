import { createRouter, createWebHistory, type RouteRecordRaw } from 'vue-router'

import { AUTHZ_PAGE_BY_PATH } from '@/generated/authzCatalog'
import DefaultLayout from '@/layouts/DefaultLayout.vue'
import { useAuthStore } from '@/stores/auth'
import { CONSOLE_GROUPS } from './modules'
import type { ConsoleRouteDef } from './modules'

declare module 'vue-router' {
  interface RouteMeta {
    title?: string
    public?: boolean
    menu?: string
    page?: string
    keepAlive?: boolean
  }
}

function toRoute(def: ConsoleRouteDef): RouteRecordRaw {
  const page = AUTHZ_PAGE_BY_PATH[def.page]
  return {
    path: def.path,
    name: def.name,
    component: def.component,
    meta: {
      title: def.title ?? page?.title ?? def.path,
      page: def.page,
      menu: def.menu,
      keepAlive: def.keepAlive,
    },
  } as RouteRecordRaw
}

const layoutRoutes: RouteRecordRaw[] = []
const fullscreenRoutes: RouteRecordRaw[] = []
for (const group of CONSOLE_GROUPS) {
  for (const item of group.items) {
    const route = toRoute(item)
    if (item.fullscreen) fullscreenRoutes.push(route)
    else layoutRoutes.push(route)
  }
}

const router = createRouter({
  history: createWebHistory('/console/'),
  routes: [
    {
      path: '/login',
      name: 'login',
      component: () => import('@/views/login/Index.vue'),
      meta: { public: true, title: '登录' },
    },
    {
      path: '/',
      component: DefaultLayout,
      children: [
        { path: '', name: 'home', component: { render: () => null } },
        ...layoutRoutes,
      ],
    },
    ...fullscreenRoutes,
    {
      path: '/403',
      name: 'forbidden',
      component: () => import('@/views/error/forbidden/Index.vue'),
      meta: { public: true, title: '无权限' },
    },
    {
      path: '/:pathMatch(.*)*',
      name: 'not-found',
      component: () => import('@/views/error/not-found/Index.vue'),
      meta: { public: true, title: '页面不存在' },
    },
  ],
  scrollBehavior: () => ({ top: 0 }),
})

router.beforeEach(async (to) => {
  const auth = useAuthStore()
  const publicPage = Boolean(to.meta.public)
  if (!auth.initialized && (!publicPage || (to.name === 'login' && auth.hasSessionHint()))) {
    await auth.restore()
  }
  if (publicPage) {
    if (to.name === 'login' && auth.isAuthenticated) {
      return { path: auth.landingPath() }
    }
    return true
  }
  if (!auth.isAuthenticated) {
    return {
      name: 'login',
      query: to.fullPath && to.fullPath !== '/' ? { redirect: to.fullPath } : {},
    }
  }
  if (to.name === 'home') {
    return { path: auth.landingPath() }
  }
  const page = to.meta.page as string | undefined
  if (page) {
    const view = AUTHZ_PAGE_BY_PATH[page]?.view
    if (view && !auth.canView(page)) {
      return { name: 'forbidden' }
    }
  }
  return true
})

router.afterEach((to) => {
  const title = typeof to.meta.title === 'string' ? to.meta.title : ''
  document.title = title ? `${title} - opencc` : 'opencc 控制台'
})

export default router
