<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { basicSetup } from 'codemirror'
import { json, jsonParseLinter } from '@codemirror/lang-json'
import { lintGutter, linter } from '@codemirror/lint'
import { EditorState } from '@codemirror/state'
import { EditorView } from '@codemirror/view'

const props = withDefaults(
  defineProps<{
    modelValue: string
    readonly?: boolean
    minHeight?: string
    ariaLabel?: string
  }>(),
  {
    readonly: false,
    minHeight: '420px',
    ariaLabel: 'JSON 编辑器',
  },
)

const emit = defineEmits<{
  (event: 'update:modelValue', value: string): void
}>()

const host = ref<HTMLDivElement | null>(null)
let view: EditorView | null = null

function buildState(value: string): EditorState {
  return EditorState.create({
    doc: value,
    extensions: [
      basicSetup,
      json(),
      linter(jsonParseLinter()),
      lintGutter(),
      EditorView.editable.of(!props.readonly),
      EditorState.readOnly.of(props.readonly),
      EditorView.updateListener.of((update) => {
        if (update.docChanged) {
          emit('update:modelValue', update.state.doc.toString())
        }
      }),
      EditorView.contentAttributes.of({ 'aria-label': props.ariaLabel }),
    ],
  })
}

onMounted(() => {
  if (!host.value) return
  view = new EditorView({
    state: buildState(props.modelValue),
    parent: host.value,
  })
})

watch(
  () => props.modelValue,
  (value) => {
    if (!view) return
    const current = view.state.doc.toString()
    if (current === value) return
    view.dispatch({
      changes: { from: 0, to: current.length, insert: value },
    })
  },
)

watch(
  () => props.readonly,
  () => {
    if (!view) return
    view.setState(buildState(view.state.doc.toString()))
  },
)

onBeforeUnmount(() => {
  view?.destroy()
  view = null
})
</script>

<template>
  <div ref="host" class="json-editor" :style="{ minHeight }"></div>
</template>

<style scoped>
.json-editor {
  border: 1px solid #dcdfe6;
  border-radius: 4px;
  overflow: hidden;
  background: #fff;
  width: 100%;
}

.json-editor :deep(.cm-editor) {
  height: 100%;
  min-height: inherit;
  font-size: 13px;
}

.json-editor :deep(.cm-scroller) {
  overflow: auto;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
}
</style>
