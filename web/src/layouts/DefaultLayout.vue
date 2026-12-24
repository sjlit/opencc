<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  ElMain,
  ElMessage,
  ElMessageBox,
  type FormInstance,
  type FormRules,
  type MenuInstance,
} from 'element-plus'
import { ArrowLeft, ArrowRight, Check, Close, Expand, Fold, Lock, Monitor, Moon, Sunny, SwitchButton } from '@element-plus/icons-vue'

import ConfigReloadBanner from '@/components/ConfigReloadBanner.vue'
import { useAuthStore } from '@/stores/auth'
import { useQueryPolicyStore } from '@/stores/queryPolicy'
import { useRealtimeStore } from '@/stores/realtime'
import { useThemeStore } from '@/stores/theme'
import { cachedNamesForTabs, useVisitedTabsStore, type VisitedTab } from '@/stores/visitedTabs'
import { formatDateTime } from '@/utils/format'
import type { ThemeMode } from '@/utils/theme'
import { activeMenuGroupKey, menuEntries, visibleMenuGroups } from './menu'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const realtime = useRealtimeStore()
const theme = useThemeStore()
const visitedTabs = useVisitedTabsStore()
const queryPolicy = useQueryPolicyStore()

/** 页签刷新计数：右键「刷新」时递增，迫使 router-view 按新 key 重挂载（保活页同时短暂移出 include 清理旧实例）。 */
const refreshKeys = reactive<Record<string, number>>({})

/** 路由表中声明 keepAlive 的路由名集合（KeepAlive include 按此过滤）。 */
const keepAliveRouteNames = computed<ReadonlySet<string>>(
  () =>
    new Set(
      router
        .getRoutes()
        .filter((item) => item.meta.keepAlive && item.name)
        .map((item) => String(item.name)),
    ),
)

/** 临时移出 KeepAlive include 的路由名：右键刷新时用，移出即修剪缓存、卸载实例。 */
const suppressCacheNames = ref<string[]>([])

/** 当前打开页签中应保活的路由名；关闭页签时名字移出，缓存随之被修剪。 */
const cachedViews = computed(() =>
  cachedNamesForTabs(visitedTabs.tabs, keepAliveRouteNames.value).filter(
    (name) => !suppressCacheNames.value.includes(name),
  ),
)

const affixTab = computed<VisitedTab>(() =>
  auth.canView('/monitor/realtime')
    ? { fullPath: '/monitor/realtime', title: '运营总览', name: 'monitor-realtime', affix: true }
    : auth.canView('/system/status')
      ? { fullPath: '/system/status', title: '系统状态', name: 'system-status', affix: true }
      : { fullPath: auth.landingPath(), title: '工作台', name: 'home', affix: true },
)

const tabsStorageKey = computed(() =>
  auth.user ? `opencc:visited-tabs:${auth.user.domain}:${auth.user.username}` : null,
)

let lastTabsUser: string | null = null
watch(
  () => auth.user?.username ?? null,
  (username) => {
    if (username === lastTabsUser) return
    lastTabsUser = username
    visitedTabs.reset()
    if (!username || !tabsStorageKey.value) return
    try {
      const raw = sessionStorage.getItem(tabsStorageKey.value)
      const parsed = raw ? (JSON.parse(raw) as unknown) : []
      if (Array.isArray(parsed)) {
        visitedTabs.restore(
          parsed.filter(
            (item): item is VisitedTab =>
              typeof item === 'object' &&
              item !== null &&
              typeof (item as VisitedTab).fullPath === 'string' &&
              typeof (item as VisitedTab).title === 'string',
          ),
        )
      }
    } catch {
      // 存储损坏时从固定页签重新开始
    }
    visitedTabs.ensureAffix(affixTab.value)
  },
  { immediate: true },
)

watch(
  () => visitedTabs.tabs,
  (tabs) => {
    if (tabsStorageKey.value) {
      sessionStorage.setItem(tabsStorageKey.value, JSON.stringify(tabs))
    }
  },
  { deep: true },
)

watch(
  () => route.fullPath,
  () => {
    const title = route.meta.title
    if (typeof title !== 'string' || !title || !route.name) return
    visitedTabs.ensureAffix(affixTab.value)
    visitedTabs.addTab({
      fullPath: route.fullPath,
      title,
      name: String(route.name),
    })
  },
  { immediate: true },
)

function activateTab(tab: VisitedTab): void {
  if (route.fullPath !== tab.fullPath) void router.push(tab.fullPath)
}

function closeTab(tab: VisitedTab): void {
  if (tab.affix) return
  const wasActive = route.fullPath === tab.fullPath
  const next = visitedTabs.closeTab(tab.fullPath)
  pruneScrollPositions([tab])
  if (wasActive) void router.push(next ?? affixTab.value.fullPath)
}

async function refreshTab(tab: VisitedTab): Promise<void> {
  const name = tab.name
  // 递增 refreshKeys 使组件 key 变化：保活页据此新建实例，非保活页直接重挂载。
  refreshKeys[tab.fullPath] = (refreshKeys[tab.fullPath] ?? 0) + 1
  // 刷新后回到全新状态：清掉该页保存的滚动位置；正在浏览该页时直接回顶部。
  pruneScrollPositions([tab], true)
  if (route.fullPath === tab.fullPath) scrollContentToTop()
  if (name && keepAliveRouteNames.value.has(name)) {
    // 仅移出 include 只会修剪已停用的缓存实例（激活中的当前实例不会被卸载），
    // 故先靠新 key 换实例形成停用旧实例，再短暂移出 include 清掉该旧缓存。
    if (!suppressCacheNames.value.includes(name)) {
      suppressCacheNames.value = [...suppressCacheNames.value, name]
    }
    activateTab(tab)
    await nextTick()
    await nextTick()
    suppressCacheNames.value = suppressCacheNames.value.filter((item) => item !== name)
    return
  }
  activateTab(tab)
}

function handleTabCommand(command: { action: string; path: string }): void {
  const tab = visitedTabs.tabs.find((item) => item.fullPath === command.path)
  if (!tab) return
  if (command.action === 'refresh') {
    void refreshTab(tab)
  } else if (command.action === 'close') {
    closeTab(tab)
  } else if (command.action === 'closeOthers') {
    const removed = visitedTabs.tabs.filter((item) => !item.affix && item.fullPath !== tab.fullPath)
    visitedTabs.closeOthers(tab.fullPath)
    pruneScrollPositions(removed)
    activateTab(tab)
  } else if (command.action === 'closeAll') {
    const removed = visitedTabs.tabs.filter((item) => !item.affix)
    const next = visitedTabs.closeAll()
    pruneScrollPositions(removed)
    void router.push(next ?? affixTab.value.fullPath)
  }
}

/* ---- 内容区滚动位置（按路由名，保活页切回时恢复） ---- */
// el-main 的 ref 是组件实例而非 DOM 元素，必须取其 $el（<main>）读写 scrollTop。
const contentRef = ref<InstanceType<typeof ElMain>>()
const scrollPositions = reactive<Record<string, number>>({})

function contentScrollEl(): HTMLElement | undefined {
  const el = contentRef.value?.$el
  return el instanceof HTMLElement ? el : undefined
}

function currentRouteName(): string {
  return typeof route.name === 'string' ? route.name : ''
}

function onContentScroll(): void {
  const name = currentRouteName()
  const el = contentScrollEl()
  if (name && el) scrollPositions[name] = el.scrollTop
}

function restoreContentScroll(): void {
  const el = contentScrollEl()
  if (!el) return
  const name = currentRouteName()
  el.scrollTop = name && keepAliveRouteNames.value.has(name) ? (scrollPositions[name] ?? 0) : 0
}

/**
 * 页签关闭/刷新后清掉被移除页签保存的滚动位置，使重新打开回到顶部。
 * 同名路由仍有页签打开时保留（其滚动位置仍有效）。
 */
function pruneScrollPositions(removedTabs: VisitedTab[], force = false): void {
  for (const tab of removedTabs) {
    if (!tab.name) continue
    // force=true 为页签刷新：页签仍在也要清；关闭路径则在页签已移除后调用。
    if (force || !visitedTabs.tabs.some((item) => item.name === tab.name)) {
      delete scrollPositions[tab.name]
    }
  }
}

function scrollContentToTop(): void {
  const el = contentScrollEl()
  if (el) el.scrollTop = 0
}

/* ---- 页签条溢出：隐藏原生滚动条，箭头 + 自动滚入 + 滚轮横移 ---- */
const tabsBarRef = ref<HTMLElement>()
const tabsOverflow = ref(false)
const canScrollTabsLeft = ref(false)
const canScrollTabsRight = ref(false)
let tabsResizeObserver: ResizeObserver | null = null

function updateTabsScrollState(): void {
  const el = tabsBarRef.value
  if (!el) {
    tabsOverflow.value = false
    canScrollTabsLeft.value = false
    canScrollTabsRight.value = false
    return
  }
  tabsOverflow.value = el.scrollWidth > el.clientWidth + 1
  canScrollTabsLeft.value = el.scrollLeft > 0
  canScrollTabsRight.value = el.scrollLeft < el.scrollWidth - el.clientWidth - 1
}

function scrollTabsBy(direction: -1 | 1): void {
  const el = tabsBarRef.value
  if (!el) return
  el.scrollBy({ left: direction * el.clientWidth * 0.8 })
}

/** 把激活页签滚到可见（容器内计算，避免 scrollIntoView 连带滚动外层内容区）。 */
function scrollActiveTabIntoView(): void {
  const el = tabsBarRef.value
  const active = el?.querySelector<HTMLElement>('.tab-item.is-active')
  if (!el || !active) return
  const barRect = el.getBoundingClientRect()
  const activeRect = active.getBoundingClientRect()
  if (activeRect.left < barRect.left) {
    el.scrollLeft -= barRect.left - activeRect.left + 8
  } else if (activeRect.right > barRect.right) {
    el.scrollLeft += activeRect.right - barRect.right + 8
  }
}

function onTabsWheel(event: WheelEvent): void {
  const el = tabsBarRef.value
  if (!el || !tabsOverflow.value) return
  const delta = Math.abs(event.deltaY) > Math.abs(event.deltaX) ? event.deltaY : event.deltaX
  if (!delta) return
  const step = event.deltaMode === 1 ? delta * 16 : delta
  const maxLeft = el.scrollWidth - el.clientWidth
  const next = Math.min(maxLeft, Math.max(0, el.scrollLeft + step))
  if (next === el.scrollLeft) return
  event.preventDefault()
  el.scrollLeft = next
}

onMounted(() => {
  void queryPolicy.load()
  const el = tabsBarRef.value
  if (!el) return
  // 非 passive：溢出消费纵向滚轮时阻止外层页面滚动；触控板横向手势走原生。
  el.addEventListener('wheel', onTabsWheel, { passive: false })
  if (typeof ResizeObserver !== 'undefined') {
    // 箭头出现/消失会改变页签区宽度，尺寸变化后顺带把激活页签滚回可见。
    tabsResizeObserver = new ResizeObserver(() => {
      updateTabsScrollState()
      scrollActiveTabIntoView()
    })
    tabsResizeObserver.observe(el)
  }
  updateTabsScrollState()
})

onBeforeUnmount(() => {
  tabsBarRef.value?.removeEventListener('wheel', onTabsWheel)
  tabsResizeObserver?.disconnect()
  tabsResizeObserver = null
})

watch(
  () => route.fullPath,
  async () => {
    await nextTick()
    restoreContentScroll()
    scrollActiveTabIntoView()
    updateTabsScrollState()
  },
)

watch(
  () => visitedTabs.tabs.length,
  () => {
    void nextTick(() => {
      updateTabsScrollState()
      scrollActiveTabIntoView()
    })
  },
)

const activeMenu = computed(() => route.meta.menu ?? route.path)
const visibleGroups = computed(() => visibleMenuGroups((permission) => auth.can(permission)))
const menuItems = computed(() => menuEntries(visibleGroups.value))
const activeGroupKey = computed(() => activeMenuGroupKey(visibleGroups.value, activeMenu.value))

const breadcrumb = computed<[string, string]>(() => {
  const currentTitle = (route.meta.title as string | undefined) ?? ''
  for (const group of visibleGroups.value) {
    const item = group.items.find((entry) => entry.path === activeMenu.value)
    if (item) return [group.title, currentTitle || item.title]
  }
  return ['', currentTitle]
})

function menuBadge(path: string): number | null {
  if (path === '/monitor/queue' && realtime.waitingInitialized && realtime.connected) {
    return realtime.waitingList.length
  }
  if (path === '/monitor/agent' && realtime.monitorsInitialized && realtime.connected) {
    return realtime.monitorList.filter((item) =>
      ['starting', 'originating', 'active', 'ending'].includes(item.state),
    ).length
  }
  return null
}

function setThemeMode(command: string | number | object): void {
  theme.setMode(command as ThemeMode)
}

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

const SIDEBAR_KEY = 'opencc:sidebar-collapsed'
const collapsed = ref(localStorage.getItem(SIDEBAR_KEY) === '1')
const menuRef = ref<MenuInstance>()
const openedGroups = ref<string[]>([])
const narrow = ref(window.matchMedia('(max-width: 1023px)').matches)
const drawerOpen = ref(false)
const narrowQuery = window.matchMedia('(max-width: 1023px)')
const onNarrowChange = (event: MediaQueryListEvent) => {
  narrow.value = event.matches
  drawerOpen.value = false
}
narrowQuery.addEventListener('change', onNarrowChange)
onBeforeUnmount(() => narrowQuery.removeEventListener('change', onNarrowChange))

const menuCollapsed = computed(() => !narrow.value && collapsed.value)
/** 侧栏当前是否可见：窄屏看抽屉开关，宽屏看折叠态（供折叠按钮图标/文案统一驱动）。 */
const sidebarVisible = computed(() => (narrow.value ? drawerOpen.value : !collapsed.value))
const logoWide = computed(() => !menuCollapsed.value)
const asideWidth = computed(() => {
  if (narrow.value) return drawerOpen.value ? '232px' : '0px'
  return collapsed.value ? '64px' : '232px'
})

watch(collapsed, (value) => {
  try {
    localStorage.setItem(SIDEBAR_KEY, value ? '1' : '0')
  } catch {
    // 忽略持久化失败
  }
})

watch(
  [activeMenu, activeGroupKey],
  ([, groupKey]) => {
    if (!groupKey) return
    if (!openedGroups.value.includes(groupKey)) {
      openedGroups.value = [...openedGroups.value, groupKey]
    }
    if (!menuCollapsed.value) {
      void nextTick(() => menuRef.value?.open(groupKey))
    }
  },
  { immediate: true },
)

watch(menuCollapsed, (isCollapsed) => {
  if (isCollapsed) return
  void nextTick(() => {
    const groupedKeys = new Set(
      visibleGroups.value.filter((group) => group.items.length > 1).map((group) => group.key),
    )
    for (const key of openedGroups.value) {
      if (groupedKeys.has(key)) menuRef.value?.open(key)
    }
  })
})

function handleGroupOpen(index: string): void {
  if (menuCollapsed.value || openedGroups.value.includes(index)) return
  openedGroups.value = [...openedGroups.value, index]
}

function handleGroupClose(index: string): void {
  if (menuCollapsed.value) return
  openedGroups.value = openedGroups.value.filter((key) => key !== index)
}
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
const avatarInitial = computed(() => displayName.value.slice(0, 1).toUpperCase())

function toggleCollapsed(): void {
  if (narrow.value) {
    drawerOpen.value = !drawerOpen.value
  } else {
    collapsed.value = !collapsed.value
  }
}

function onMenuSelect(): void {
  if (narrow.value) drawerOpen.value = false
}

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
  for (const key of Object.keys(scrollPositions)) delete scrollPositions[key]
  visitedTabs.reset()
  await auth.logout()
  await router.replace({ name: 'login' })
}
</script>

<template>
  <el-container class="layout">
    <div v-if="narrow && drawerOpen" class="aside-backdrop" @click="drawerOpen = false" />
    <el-aside
      :width="asideWidth"
      class="layout-aside"
      :class="{ 'is-drawer': narrow && drawerOpen }"
    >
      <div class="logo">
        <span class="logo-mark">cc</span>
        <span v-if="logoWide" class="logo-text">
          <span class="logo-name">opencc</span>
          <span class="logo-sub">呼叫中心控制台</span>
        </span>
      </div>
      <el-menu
        ref="menuRef"
        :default-active="activeMenu"
        :default-openeds="openedGroups"
        :collapse="menuCollapsed"
        :collapse-transition="false"
        router
        class="layout-menu"
        @open="handleGroupOpen"
        @close="handleGroupClose"
        @select="onMenuSelect"
      >
        <template v-for="entry in menuItems" :key="entry.kind === 'item' ? entry.item.path : entry.group.key">
          <el-menu-item v-if="entry.kind === 'item'" :index="entry.item.path">
            <el-icon><component :is="entry.item.icon" /></el-icon>
            <template #title>
              {{ entry.item.title }}
              <span v-if="menuBadge(entry.item.path)" class="menu-badge" :class="{ 'menu-badge--danger': (menuBadge(entry.item.path) ?? 0) >= 10 }">{{ menuBadge(entry.item.path) }}</span>
            </template>
          </el-menu-item>
          <el-sub-menu
            v-else
            :index="entry.group.key"
            popper-class="sidebar-menu-popper"
          >
            <template #title>
              <el-icon><component :is="entry.group.icon" /></el-icon>
              <span>{{ entry.group.title }}</span>
            </template>
            <el-menu-item
              v-for="item in entry.group.items"
              :key="item.path"
              :index="item.path"
            >
              <el-icon><component :is="item.icon" /></el-icon>
              <template #title>
                {{ item.title }}
                <span v-if="menuBadge(item.path)" class="menu-badge" :class="{ 'menu-badge--danger': (menuBadge(item.path) ?? 0) >= 10 }">{{ menuBadge(item.path) }}</span>
              </template>
            </el-menu-item>
          </el-sub-menu>
        </template>
      </el-menu>
    </el-aside>

    <el-container class="layout-main">
      <el-header class="layout-header">
        <div class="header-left">
          <el-tooltip :content="sidebarVisible ? '收起菜单' : '展开菜单'" placement="bottom">
            <el-button
              text
              circle
              :aria-label="sidebarVisible ? '收起菜单' : '展开菜单'"
              @click="toggleCollapsed"
            >
              <el-icon>
                <Fold v-if="sidebarVisible" />
                <Expand v-else />
              </el-icon>
            </el-button>
          </el-tooltip>
          <nav v-if="breadcrumb[1]" class="breadcrumb" aria-label="面包屑">
            <span v-if="breadcrumb[0]" class="breadcrumb-group">{{ breadcrumb[0] }}</span>
            <span v-if="breadcrumb[0]" class="breadcrumb-sep">/</span>
            <span class="breadcrumb-current">{{ breadcrumb[1] }}</span>
          </nav>
        </div>

        <div class="header-right">
          <el-tooltip v-if="auth.canOperate" :content="realtimeHint" placement="bottom">
            <el-tag size="small" :type="realtimeStatusTag" effect="plain" class="realtime-tag">
              <span class="status-dot" :class="`status-dot--${realtimeStatusTag}`"></span>
              {{ realtimeStatusLabel }}
            </el-tag>
          </el-tooltip>
          <el-dropdown trigger="click" @command="setThemeMode">
            <el-button text circle aria-label="切换主题">
              <el-icon>
                <Moon v-if="theme.resolved === 'dark'" />
                <Sunny v-else />
              </el-icon>
            </el-button>
            <template #dropdown>
              <el-dropdown-menu>
                <el-dropdown-item command="light">
                  <el-icon><Sunny /></el-icon>浅色
                  <el-icon v-if="theme.mode === 'light'" class="theme-check"><Check /></el-icon>
                </el-dropdown-item>
                <el-dropdown-item command="dark">
                  <el-icon><Moon /></el-icon>深色
                  <el-icon v-if="theme.mode === 'dark'" class="theme-check"><Check /></el-icon>
                </el-dropdown-item>
                <el-dropdown-item command="system">
                  <el-icon><Monitor /></el-icon>跟随系统
                  <el-icon v-if="theme.mode === 'system'" class="theme-check"><Check /></el-icon>
                </el-dropdown-item>
              </el-dropdown-menu>
            </template>
          </el-dropdown>
          <el-dropdown trigger="click">
            <span class="user-trigger">
              <span class="avatar">{{ avatarInitial }}</span>
            </span>
            <template #dropdown>
              <div class="user-menu-head">
                <span class="avatar avatar--lg">{{ avatarInitial }}</span>
                <span class="user-menu-text">
                  <span class="user-menu-name-row">
                    <span class="user-menu-name">{{ displayName }}</span>
                    <el-tag size="small" type="info">{{ auth.user?.role.name || auth.user?.role.code }}</el-tag>
                  </span>
                  <span class="user-menu-account">{{ auth.user?.username }}@{{ auth.user?.domain }}</span>
                </span>
              </div>
              <el-dropdown-menu>
                <el-dropdown-item @click="openPasswordDialog">
                  <el-icon><Lock /></el-icon>
                  修改密码
                </el-dropdown-item>
                <el-dropdown-item @click="handleLogout">
                  <el-icon><SwitchButton /></el-icon>
                  退出登录
                </el-dropdown-item>
              </el-dropdown-menu>
            </template>
          </el-dropdown>
        </div>
      </el-header>

      <div class="tabs-shell">
        <button
          v-if="tabsOverflow"
          type="button"
          class="tab-arrow"
          :disabled="!canScrollTabsLeft"
          aria-label="向左滚动页签"
          @click="scrollTabsBy(-1)"
        >
          <el-icon><ArrowLeft /></el-icon>
        </button>
        <nav
          ref="tabsBarRef"
          class="tabs-bar"
          aria-label="已打开页面"
          @scroll.passive="updateTabsScrollState"
        >
          <el-dropdown
            v-for="tab in visitedTabs.tabs"
            :key="tab.fullPath"
            trigger="contextmenu"
            @command="handleTabCommand"
          >
            <button
              type="button"
              class="tab-item"
              :class="{ 'is-active': route.fullPath === tab.fullPath }"
              :aria-current="route.fullPath === tab.fullPath ? 'page' : undefined"
              :title="tab.title"
              @click="activateTab(tab)"
            >
              <span class="tab-title">{{ tab.title }}</span>
              <span
                v-if="!tab.affix"
                class="tab-close"
                :aria-label="`关闭${tab.title}`"
                role="button"
                @click.stop="closeTab(tab)"
              >
                <el-icon><Close /></el-icon>
              </span>
            </button>
            <template #dropdown>
              <el-dropdown-menu>
                <el-dropdown-item :command="{ action: 'refresh', path: tab.fullPath }">刷新</el-dropdown-item>
                <el-dropdown-item :command="{ action: 'close', path: tab.fullPath }" :disabled="tab.affix">
                  关闭
                </el-dropdown-item>
                <el-dropdown-item :command="{ action: 'closeOthers', path: tab.fullPath }">关闭其他</el-dropdown-item>
                <el-dropdown-item :command="{ action: 'closeAll', path: tab.fullPath }">关闭全部</el-dropdown-item>
              </el-dropdown-menu>
            </template>
          </el-dropdown>
        </nav>
        <button
          v-if="tabsOverflow"
          type="button"
          class="tab-arrow"
          :disabled="!canScrollTabsRight"
          aria-label="向右滚动页签"
          @click="scrollTabsBy(1)"
        >
          <el-icon><ArrowRight /></el-icon>
        </button>
      </div>

      <el-main ref="contentRef" class="layout-content" @scroll.passive="onContentScroll">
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
        <router-view v-slot="{ Component, route: viewRoute }">
          <KeepAlive v-if="viewRoute.meta.keepAlive" :include="cachedViews">
            <component
              :is="Component"
              :key="`${viewRoute.fullPath}#${refreshKeys[viewRoute.fullPath] ?? 0}`"
            />
          </KeepAlive>
          <component
            v-else
            :is="Component"
            :key="`${viewRoute.fullPath}#${refreshKeys[viewRoute.fullPath] ?? 0}`"
          />
        </router-view>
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
  position: relative;
}

.layout-aside {
  display: flex;
  flex-direction: column;
  background: var(--oc-sidebar-bg);
  transition: width 0.2s ease;
  overflow: hidden;
  flex-shrink: 0;
}

.layout-aside.is-drawer {
  position: fixed;
  top: 0;
  bottom: 0;
  left: 0;
  z-index: 1001;
  box-shadow: var(--oc-shadow-elevated);
}

.aside-backdrop {
  position: fixed;
  inset: 0;
  z-index: 1000;
  background: rgb(0 0 0 / 45%);
}

.logo {
  flex-shrink: 0;
  height: 56px;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 0 14px;
  color: #fff;
  white-space: nowrap;
  overflow: hidden;
}

.logo-mark {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  border-radius: var(--oc-radius-md);
  background: linear-gradient(135deg, var(--oc-primary), var(--oc-primary-active));
  color: #fff;
  font-size: 14px;
  font-weight: 700;
  letter-spacing: 0.5px;
  flex-shrink: 0;
}

.logo-text {
  display: flex;
  flex-direction: column;
  line-height: 1.25;
  min-width: 0;
}

.logo-name {
  font-size: 15px;
  font-weight: 600;
}

.logo-sub {
  font-size: 11px;
  color: var(--oc-sidebar-text-muted);
}

.layout-menu {
  --el-menu-item-height: 42px;
  --el-menu-sub-item-height: 42px;
  flex: 1;
  min-height: 0;
  overflow-x: hidden;
  overflow-y: auto;
  border-right: none;
  scrollbar-width: thin;
  scrollbar-color: rgb(255 255 255 / 25%) transparent;
  padding: 6px 0 12px;
}

.layout-menu::-webkit-scrollbar {
  width: 6px;
}
.layout-menu::-webkit-scrollbar-thumb {
  border-radius: 3px;
  background: rgb(255 255 255 / 25%);
}

.layout-menu :deep(.el-menu-item) {
  color: var(--oc-sidebar-text);
}

.layout-menu :deep(.el-menu-item:hover) {
  background-color: var(--oc-sidebar-bg-hover);
  color: #fff;
}

.layout-menu :deep(.el-menu-item.is-active) {
  background-color: rgb(255 255 255 / 10%);
  color: #fff;
  font-weight: 600;
}

.layout-menu :deep(.el-sub-menu__title) {
  color: var(--oc-sidebar-text);
  font-weight: 500;
}

.layout-menu :deep(.el-sub-menu__title:hover) {
  background-color: var(--oc-sidebar-bg-hover);
  color: #fff;
}

.layout-menu :deep(.el-sub-menu.is-active > .el-sub-menu__title) {
  color: var(--oc-sidebar-text);
  font-weight: 500;
}

.menu-badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 20px;
  height: 18px;
  margin-left: 8px;
  padding: 0 6px;
  border-radius: 9px;
  background: var(--oc-primary);
  color: #fff;
  font-size: 11px;
  font-weight: 600;
  line-height: 1;
  font-variant-numeric: tabular-nums;
  vertical-align: 1px;
}

.menu-badge--danger {
  background: var(--oc-danger);
}

.header-left {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.breadcrumb {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: var(--oc-fs-sm);
  color: var(--oc-text-3);
  white-space: nowrap;
}

.breadcrumb-current {
  color: var(--oc-text-1);
  font-weight: 500;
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
  background: var(--oc-text-3);
}

.status-dot--success {
  background: var(--oc-success);
  animation: status-dot-pulse 2s ease-in-out infinite;
}

.status-dot--warning {
  background: var(--oc-warning);
}

.status-dot--danger {
  background: var(--oc-danger);
}

@keyframes status-dot-pulse {
  0%,
  100% {
    opacity: 1;
  }
  50% {
    opacity: 0.4;
  }
}

@media (prefers-reduced-motion: reduce) {
  .status-dot--success {
    animation: none;
  }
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
  background: var(--oc-surface);
  position: relative;
  z-index: 2;
  flex-shrink: 0;
}

.header-right {
  display: flex;
  align-items: center;
  gap: 12px;
  flex-shrink: 0;
}

.theme-check {
  margin-left: 12px;
  color: var(--oc-primary);
}

.user-trigger {
  display: inline-flex;
  align-items: center;
  cursor: pointer;
  color: var(--oc-text-1);
}

.avatar {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 30px;
  height: 30px;
  border-radius: 50%;
  background: var(--oc-primary-soft);
  color: var(--oc-primary-text);
  font-size: 13px;
  font-weight: 600;
  flex-shrink: 0;
}

.avatar--lg {
  width: 36px;
  height: 36px;
  font-size: 15px;
}

.user-menu-head {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 180px;
  padding: 10px 16px 12px;
  border-bottom: 1px solid var(--oc-border);
}

.user-menu-text {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.user-menu-name-row {
  display: flex;
  align-items: center;
  gap: 8px;
}

.user-menu-name {
  font-size: 14px;
  font-weight: 600;
  color: var(--oc-text-1);
  white-space: nowrap;
}

.user-menu-account {
  font-size: 12px;
  color: var(--oc-text-3);
  white-space: nowrap;
}

.layout-content {
  padding: 0;
  overflow: auto;
  background: var(--oc-bg-page);
}

/* 已打开页面页签条外壳：箭头固定在两侧，中间为可横滚的胶囊页签区（原生滚动条隐藏）。
   页签条与 header 同为 surface 白底、无边线，两者连成一个整体工具区；整体与下方 body 的隔离靠页签条底部的一层阴影，
   阴影须压在内容区背景之上，故本壳层需 positioned + z-index（header 同理）。 */
.tabs-shell {
  display: flex;
  align-items: center;
  height: 36px;
  background: var(--oc-surface);
  box-shadow: var(--oc-shadow-elevated);
  position: relative;
  z-index: 2;
  flex-shrink: 0;
}

.tab-arrow {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 26px;
  height: 26px;
  flex-shrink: 0;
  margin: 0 2px;
  padding: 0;
  border: 0;
  border-radius: 999px;
  background: transparent;
  color: var(--oc-text-2);
  font-size: 12px;
  cursor: pointer;
}

.tab-arrow:hover:not(:disabled) {
  background: var(--oc-surface-hover);
  color: var(--oc-text-1);
}

.tab-arrow:disabled {
  opacity: 0.35;
  cursor: default;
}

.tabs-bar {
  display: flex;
  align-items: center;
  gap: 4px;
  flex: 1;
  min-width: 0;
  padding: 0 8px;
  overflow-x: auto;
  overflow-y: hidden;
  /* 隐藏原生滚动条（避免占用高度/各 OS 样式不一），溢出时靠箭头与滚轮横移 */
  scrollbar-width: none;
}

.tabs-bar::-webkit-scrollbar {
  display: none;
}

.tab-item {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex: 0 1 auto;
  /* 收缩下限：窄于此值不再压标题，改为页签条横向滚动（含关闭按钮与左右间距约 46px） */
  min-width: 84px;
  height: 26px;
  padding: 0 12px;
  border: 1px solid transparent;
  border-radius: 999px;
  background: transparent;
  color: var(--oc-text-2);
  font-size: var(--oc-fs-sm);
  font-family: inherit;
  white-space: nowrap;
  cursor: pointer;
}

/* 页签多时标题截断省略，先收缩页签再触发横向滚动 */
.tab-title {
  max-width: 140px;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.tab-item:hover {
  background: var(--oc-surface-hover);
  color: var(--oc-text-1);
}

.tab-item.is-active {
  background: var(--oc-primary-soft);
  color: var(--oc-primary-text);
  font-weight: 600;
}

.tab-close {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 16px;
  height: 16px;
  border-radius: 999px;
  font-size: 11px;
  color: var(--oc-text-3);
}

.tab-close:hover {
  color: var(--oc-danger);
  background: var(--oc-danger-soft);
}

@media (max-width: 767px) {
  .breadcrumb-group,
  .breadcrumb-sep {
    display: none;
  }
}
</style>

<style>
.sidebar-menu-popper.el-popper {
  border: none;
}

.sidebar-menu-popper .el-menu--popup {
  min-width: 168px;
  padding: 6px 0;
  border-radius: var(--oc-radius-sm);
  background: var(--oc-sidebar-bg);
}

.sidebar-menu-popper .el-menu-item {
  color: var(--oc-sidebar-text);
}

.sidebar-menu-popper .el-menu-item.is-active {
  background-color: rgb(255 255 255 / 10%);
  color: #fff;
  font-weight: 600;
}
</style>
