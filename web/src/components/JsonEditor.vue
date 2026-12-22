<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { basicSetup } from 'codemirror'
import { json, jsonParseLinter } from '@codemirror/lang-json'
import { lintGutter, linter } from '@codemirror/lint'
import { HighlightStyle, syntaxHighlighting } from '@codemirror/language'
import { Compartment, EditorState } from '@codemirror/state'
import { EditorView } from '@codemirror/view'
import { tags as t } from '@lezer/highlight'

import { useThemeStore } from '@/stores/theme'

const theme = useThemeStore()
const themeCompartment = new Compartment()

function editorTheme(dark: boolean) {
  const palette = dark
    ? {
        bg: '#11161d',
        text: '#b8c2cc',
        comment: '#8b98a8',
        string: '#4ade80',
        keyword: '#93c5fd',
        property: '#93c5fd',
        number: '#fbbf24',
        gutterBg: '#171e27',
        gutterText: '#8b98a8',
        activeLine: 'rgb(59 130 246 / 10%)',
        selection: 'rgb(59 130 246 / 28%)',
        cursor: '#93c5fd',
      }
    : {
        bg: '#ffffff',
        text: '#475569',
        comment: '#64748b',
        string: '#166534',
        keyword: '#1e4fbc',
        property: '#1e4fbc',
        number: '#92400e',
        gutterBg: '#f8fafc',
        gutterText: '#64748b',
        activeLine: 'rgb(37 99 235 / 6%)',
        selection: 'rgb(37 99 235 / 16%)',
        cursor: '#2563eb',
      }
  const highlight = HighlightStyle.define([
    { tag: t.comment, color: palette.comment, fontStyle: 'italic' },
    { tag: t.string, color: palette.string },
    { tag: t.keyword, color: palette.keyword },
    { tag: t.propertyName, color: palette.property },
    { tag: t.number, color: palette.number },
    { tag: t.bool, color: palette.number },
    { tag: t.null, color: palette.number },
    { tag: t.punctuation, color: palette.text },
  ])
  return [
    syntaxHighlighting(highlight),
    EditorView.theme(
      {
        '&': { backgroundColor: palette.bg, color: palette.text },
        '.cm-content': { caretColor: palette.cursor },
        '.cm-cursor, .cm-dropCursor': { borderLeftColor: palette.cursor },
        '&.cm-focused .cm-selectionBackground, .cm-selectionBackground, .cm-content ::selection': {
          backgroundColor: palette.selection,
        },
        '.cm-activeLine': { backgroundColor: palette.activeLine },
        '.cm-gutters': { backgroundColor: palette.gutterBg, color: palette.gutterText, border: 'none' },
        '.cm-lineNumbers .cm-gutterElement': { color: palette.gutterText },
      },
      { dark },
    ),
  ]
}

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
      themeCompartment.of(editorTheme(theme.resolved === 'dark')),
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

watch(
  () => theme.resolved,
  (resolved) => {
    view?.dispatch({
      effects: themeCompartment.reconfigure(editorTheme(resolved === 'dark')),
    })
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
  border: 1px solid var(--oc-border-strong);
  border-radius: 4px;
  overflow: hidden;
  background: var(--oc-surface);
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
