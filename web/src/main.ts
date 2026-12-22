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
import { setAuthExpiredHandler } from './apis/request'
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

app.mount('#app')
