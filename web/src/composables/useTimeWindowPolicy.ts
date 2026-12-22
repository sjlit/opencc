import { computed } from 'vue'

import type { QueryPolicy } from '@/apis/types'
import { useQueryPolicyStore, type QueryPolicyKey } from '@/stores/queryPolicy'

export function useTimeWindowPolicy(key: QueryPolicyKey) {
  const store = useQueryPolicyStore()
  const policy = computed<QueryPolicy | undefined>(() => store.getPolicy(key))
  const policyLoading = computed(() => store.loading)
  const policyError = computed(() => store.errorMessage)

  async function ensurePolicy(): Promise<QueryPolicy | null> {
    await store.load()
    return policy.value ?? null
  }

  async function retryPolicy(): Promise<QueryPolicy | null> {
    await store.load(true)
    return policy.value ?? null
  }

  return { policy, policyLoading, policyError, ensurePolicy, retryPolicy }
}
