import { defineStore } from 'pinia'
import { ref } from 'vue'

import { getQueryPolicies } from '@/apis/queryPolicies'
import type { QueryPolicy } from '@/apis/types'
import { describeError } from '@/utils/errors'

export type QueryPolicyKey =
  | 'cdr_calls'
  | 'cdr_queue_attempts'
  | 'audit_logs'
  | 'flow_runs'
  | 'reports'
  | 'report_timeline'

export const useQueryPolicyStore = defineStore('queryPolicy', () => {
  const policies = ref<Record<string, QueryPolicy>>({})
  const loading = ref(false)
  const errorMessage = ref('')
  let loaded = false
  let pending: Promise<void> | null = null

  async function load(force = false): Promise<void> {
    if (loaded && !force) return
    if (pending) return pending
    loading.value = true
    pending = getQueryPolicies()
      .then((response) => {
        policies.value = response.policies
        loaded = true
        errorMessage.value = ''
      })
      .catch((error) => {
        errorMessage.value = describeError(error, '加载查询策略失败')
      })
      .finally(() => {
        loading.value = false
        pending = null
      })
    return pending
  }

  function getPolicy(key: string): QueryPolicy | undefined {
    return policies.value[key]
  }

  return { policies, loading, errorMessage, load, getPolicy }
})
