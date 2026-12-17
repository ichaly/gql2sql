<script setup lang="ts">
import { computed, ref } from 'vue'
import SelectionTags from './SelectionTags.vue'
import RemoveAction from './RemoveAction.vue'
import type { tableScope } from '../tableScope'
import DocumentSignatures from './DocumentSignatures.vue'
import type { Config, Bindings, Resource, State } from '../api'
const props = defineProps<{
  doc: Config
  hostReadOnly: boolean
  bindings: Bindings
  loadedSources: string[]
  loadedDocuments: State['loadedDocuments']
  tables: string[]
  scope: ReturnType<typeof tableScope>
}>()
const emit = defineEmits<{ patch: [value: Partial<Config>]; replace: [value: Config] }>()
const tableLabel = computed(() => (props.scope.specified ? '表清单' : '排除表清单'))
const gateway = computed(() => props.doc.gateway ?? { services: [], relations: [] })
const from = ref(''),
  to = ref(''),
  clientDoc = ref('')
const importError = ref('')
async function importFile(f: File | null | undefined) {
  try {
    if (!f) return
    if (f.size > 1048576) throw new Error('配置文件超过 1 MiB')
    const value = JSON.parse(await f.text())
    if (!value || typeof value !== 'object' || Array.isArray(value))
      throw new Error('配置应为 JSON 对象')
    if (value.joins) {
      const rows: Resource[] = value.resources ?? []
      for (const [table, joins] of Object.entries(value.joins)) {
        let row = rows.find((x) => x.table === table)
        if (!row) {
          row = { table }
          rows.push(row)
        }
        row.joins = Object.entries(joins as Record<string, { column: string; table: string }>).map(
          ([name, j]) => ({ name, ...j }),
        )
      }
      value.resources = rows
      delete value.joins
    }
    emit('replace', value)
    importError.value = ''
  } catch (e) {
    importError.value = (e as Error).message
  }
}
function addDocument() {
  emit('patch', { documents: [...(props.doc.documents ?? []), clientDoc.value] })
  clientDoc.value = ''
}
function download() {
  const url = URL.createObjectURL(
    new Blob([JSON.stringify(props.doc, null, 2)], { type: 'application/json' }),
  )
  const a = document.createElement('a')
  a.href = url
  a.download = 'engine-config.json'
  a.click()
  setTimeout(() => URL.revokeObjectURL(url), 0)
}
function link() {
  emit('patch', {
    gateway: {
      ...gateway.value,
      relations: [...(gateway.value.relations ?? []), { from: from.value, to: to.value }],
    },
  })
  from.value = to.value = ''
}
</script>
<template>
  <section class="panel">
    <h2>
      <UIcon name="i-lucide-sliders-horizontal" />
      模块配置
    </h2>
    <UCheckbox
      label="数据源只读"
      :description="
        hostReadOnly ? '宿主已锁定只读。' : '停用本数据源的业务写入，保留读取、订阅和配置管理。'
      "
      :model-value="hostReadOnly || !!doc.readOnly"
      :disabled="hostReadOnly"
      @update:model-value="emit('patch', { readOnly: $event === true || undefined })" />
    <div class="form-grid module-grid">
      <label>
        表发现模式
        <USelect
          aria-label="表发现模式"
          :model-value="scope.specified ? 'select' : 'auto'"
          :items="[
            { label: '自动发现', value: 'auto' },
            { label: '指定表清单', value: 'select' },
          ]"
          @update:model-value="emit('patch', scope.switchMode($event === 'select'))" />
      </label>
      <label>
        订阅刷新间隔（毫秒）
        <UInput
          type="number"
          min="0"
          :model-value="doc.refreshMs"
          placeholder="继承"
          @change="
            emit('patch', {
              refreshMs:
                ($event.target as HTMLInputElement).value === ''
                  ? undefined
                  : Number(($event.target as HTMLInputElement).value),
            })
          " />
      </label>
      <label
        v-for="b in [
          ['policy', '权限策略', 'policies'],
          ['cache', '缓存修订源', 'caches'],
          ['errorSink', '错误接收器', 'errors'],
        ] as const"
        :key="b[0]">
        {{ b[1] }}
        <USelect
          :aria-label="b[1]"
          :model-value="doc[b[0]] || 0"
          :items="[
            { label: '继承', value: 0 },
            ...(bindings[b[2]] ?? []).map((v) => ({ label: v, value: v })),
          ]"
          @update:model-value="
            emit('patch', { [b[0]]: typeof $event === 'string' ? $event : '' })
          " />
      </label>
      <label>
        业务动作绑定
        <USelectMenu
          multiple
          aria-label="业务动作绑定"
          :placeholder="bindings.actions?.length ? '选择业务动作' : '暂无可用动作'"
          :model-value="doc.actions ?? []"
          :items="bindings.actions ?? []"
          @update:model-value="emit('patch', { actions: $event })" />
      </label>
      <label class="wide">
        {{ tableLabel }}
        <USelectMenu
          multiple
          :aria-label="tableLabel"
          :placeholder="scope.specified ? '选择数据表' : '选择要排除的数据表'"
          :model-value="scope.selected"
          :items="tables"
          @update:model-value="emit('patch', scope.update($event))">
          <template v-if="scope.selected.length" #default>
            <SelectionTags :items="scope.selected" />
          </template>
        </USelectMenu>
      </label>
    </div>
  </section>
  <section class="panel secondary">
    <h2>
      <UIcon name="i-lucide-file-code-2" />
      GraphQL 文档
    </h2>
    <details v-if="loadedDocuments.length" class="mb-4">
      <summary class="cursor-pointer">当前生效的文档 · {{ loadedDocuments.length }}</summary>
      <DocumentSignatures :documents="loadedDocuments" />
    </details>
    <div class="entry removable" v-for="(d, i) in doc.documents">
      <code>{{ d }}</code>
      <RemoveAction
        subject="文档"
        :label="'GraphQL 文档 ' + (i + 1)"
        @confirm="emit('patch', { documents: doc.documents?.filter((_, j) => i !== j) })" />
    </div>
    <form class="mt-4" @submit.prevent="addDocument">
      <UTextarea
        class="w-full"
        :ui="{ base: 'font-mono bg-(--canvas) leading-6' }"
        :rows="3"
        v-model="clientDoc"
        required
        placeholder="query { … }"
        aria-label="注册文档" />
      <div class="action-bar mt-4">
        <UButton
          variant="outline"
          color="neutral"
          type="submit"
          icon="i-lucide-plus"
          label="添加文档" />
      </div>
    </form>
  </section>
  <section class="panel secondary">
    <h2>
      <UIcon name="i-lucide-network" />
      网关组合
    </h2>
    <p v-if="loadedSources.length">已加载的数据源 · {{ loadedSources.join('、') }}</p>
    <p v-else>当前仅配置接口可用，请检查已发布版本。</p>
    <p v-if="!bindings.services?.length">宿主尚未注册下游服务。</p>
    <div v-else class="form-grid">
      <label class="wide">
        下游服务
        <USelectMenu
          multiple
          aria-label="下游服务"
          placeholder="选择下游服务"
          :items="bindings.services"
          :model-value="gateway.services ?? []"
          @update:model-value="emit('patch', { gateway: { ...gateway, services: $event } })" />
      </label>
    </div>
    <div class="entry removable" v-for="(r, i) in gateway.relations">
      <code>
        {{ r.from }}
        <UIcon name="i-lucide-move-right" class="size-4 align-middle text-muted" />
        {{ r.to }}
      </code>
      <RemoveAction
        :label="r.from + ' 到 ' + r.to + ' 的关系'"
        @confirm="
          emit('patch', {
            gateway: { ...gateway, relations: gateway.relations?.filter((_, j) => j !== i) },
          })
        " />
    </div>
    <p v-if="bindings.services?.length">
      单条关联填写目标主键。集合关联在目标外键后加 []，例如 orders.Orders.customerId[]。
    </p>
    <form v-if="bindings.services?.length" class="form-grid" @submit.prevent="link">
      <label>
        来源字段
        <UInput required placeholder="orders.Orders.customer" v-model="from" />
      </label>
      <label>
        目标字段
        <UInput required placeholder="crm.Customers.id" v-model="to" />
      </label>
      <div class="action-bar wide">
        <UButton
          variant="outline"
          type="submit"
          color="neutral"
          icon="i-lucide-plus"
          label="添加跨模块关系" />
      </div>
    </form>
  </section>
  <section class="panel secondary">
    <div class="flex flex-wrap items-center justify-between gap-4">
      <div>
        <h2>
          <UIcon name="i-lucide-file-json" />
          配置文件
        </h2>
        <p>导入内容进入本地编辑区，发布后生效。</p>
      </div>
      <div class="action-bar ms-auto">
        <UFileUpload
          class="w-auto"
          accept="application/json,.json"
          aria-label="导入 JSON"
          reset
          @update:model-value="importFile">
          <template #default="{ open }">
            <UButton
              variant="outline"
              color="neutral"
              icon="i-lucide-upload"
              label="导入 JSON"
              @click="open()" />
          </template>
        </UFileUpload>
        <UButton
          variant="outline"
          color="neutral"
          icon="i-lucide-download"
          label="导出当前配置"
          @click="download" />
      </div>
    </div>
    <p v-if="importError" role="alert" class="alert">{{ importError }}</p>
  </section>
</template>

<style scoped>
@container (min-width: 56rem) {
  .module-grid {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
}
</style>
