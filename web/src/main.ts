import { createApp } from 'vue'
import { createPinia } from 'pinia'
import ElementPlus from 'element-plus'
import zhCn from 'element-plus/es/locale/lang/zh-cn'
import 'element-plus/dist/index.css'
import 'element-plus/theme-chalk/dark/css-vars.css'

import './styles/tokens.css'
import './styles/element-overrides.css'
import './styles/main.css'
import { initThemeEarly } from './utils/theme'
import App from './App.vue'
import router from './router'
import { setAuthExpiredHandler, setPermissionDeniedHandler } from './apis/request'
import { useAuthStore } from './stores/auth'

initThemeEarly()

const app = createApp(App)
const pinia = createPinia()

app.use(pinia)
app.use(router)
app.use(ElementPlus, { locale: zhCn })

const auth = useAuthStore(pinia)
setAuthExpiredHandler(() => {
  auth.clearLocalSession()
  if (router.currentRoute.value.name !== 'login') {
    void router.replace({
      name: 'login',
      query: { redirect: router.currentRoute.value.fullPath },
    })
  }
})

setPermissionDeniedHandler(async () => {
  try {
    await auth.refreshMe()
  } catch {
    return
  }
  const current = router.currentRoute.value
  const page = typeof current.meta.page === 'string' ? current.meta.page : ''
  if (page && !auth.canView(page) && current.name !== 'forbidden') {
    await router.replace({ name: 'forbidden' })
  }
})

app.mount('#app')
