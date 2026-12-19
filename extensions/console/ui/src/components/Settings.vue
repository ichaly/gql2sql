<script setup lang="ts">
import { computed, ref } from 'vue'
import FieldHelp from './FieldHelp.vue'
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
const bindingFields = [
  {
    key: 'policy',
    options: 'policies',
    label: '权限策略',
    usage:
      '在后端基础权限上增加访问限制。例如，销售人员只能查看自己负责的订单。选「默认」时只沿用基础策略。',
    empty: '后端尚未注册额外策略，基础权限仍然生效。',
  },
  {
    key: 'cacheStore',
    options: 'cacheStores',
    label: '结果缓存存储',
    usage: '选择已登记的缓存实例。宿主管理连接和容量。仅选择存储不会启用缓存。',
    empty: '默认使用宿主配置，未指定存储时使用本地内存。',
  },
  {
    key: 'revisionSource',
    options: 'revisionSources',
    label: '数据版本源',
    usage: '每次查询核对全部依赖表的版本。版本缺失时直接查库。',
    empty: '没有版本源时，仅普通数据可以按资源的有效期缓存。',
  },
  {
    key: 'errorSink',
    options: 'errors',
    label: '错误接收器',
    usage:
      '选择由哪个服务接收数据库或外部服务的错误详情，例如把查询失败的原因发送到日志系统。详情不会直接返回给客户端。',
    empty: '后端尚未注册可选接收器，默认沿用后端的错误处理方式。',
  },
] as const
const cacheable = computed(() =>
  props.tables.filter(
    (name) =>
      !props.scope.hidden.includes(name) &&
      (props.bindings.cacheTables == null || props.bindings.cacheTables.includes(name)),
  ),
)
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
    <div class="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
      <h2>
        <UIcon name="i-lucide-sliders-horizontal" />
        模块配置
      </h2>
      <div class="ms-auto flex items-center gap-3">
        <FieldHelp
          class="min-h-8"
          label="数据源只读"
          usage="开启并发布后，所有用户都无法通过此数据源新增、修改或删除业务数据，也无法执行业务动作。"
          note="查询、订阅和配置管理仍可使用。" />
        <span v-if="hostReadOnly" class="text-xs text-muted">宿主已锁定</span>
        <USwitch
          aria-label="数据源只读"
          :model-value="hostReadOnly || !!doc.readOnly"
          :disabled="hostReadOnly"
          @update:model-value="emit('patch', { readOnly: $event || undefined })" />
      </div>
    </div>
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
      <label class="expanded">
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
      <div v-for="b in bindingFields" :key="b.key" class="help-field">
        <FieldHelp
          :label="b.label"
          :usage="b.usage"
          :note="
            bindings[b.options]?.length ? '选择后发布生效，选「默认」可恢复后端配置。' : b.empty
          " />
        <USelect
          :aria-label="b.label"
          :disabled="!bindings[b.options]?.length && !doc[b.key]"
          :model-value="doc[b.key] || 0"
          :items="[
            { label: '默认', value: 0 },
            ...(bindings[b.options] ?? []).map((v) => ({ label: v, value: v })),
          ]"
          @update:model-value="
            emit('patch', { [b.key]: typeof $event === 'string' ? $event : '' })
          " />
      </div>
      <div class="expanded help-field">
        <div class="flex items-center justify-between gap-2">
          <FieldHelp
            label="结果缓存范围"
            usage="仅指定表作为查询入口时可缓存。清空列表关闭全部结果缓存。未指定时沿用宿主范围。"
            note="可在资源规则中设置有效期。普通主键点查始终直读。" />
          <USwitch
            aria-label="指定缓存表"
            label="指定缓存表"
            :model-value="doc.cacheTables != null"
            @update:model-value="emit('patch', { cacheTables: $event ? [] : undefined })" />
        </div>
        <USelectMenu
          v-if="doc.cacheTables != null"
          aria-label="缓存表"
          multiple
          placeholder="全部直读"
          :items="cacheable"
          :model-value="doc.cacheTables"
          @update:model-value="emit('patch', { cacheTables: $event })">
          <template v-if="doc.cacheTables.length" #default>
            <SelectionTags :items="doc.cacheTables" />
          </template>
        </USelectMenu>
      </div>
      <div class="help-field">
        <label for="refresh-ms" class="font-medium">订阅刷新间隔（毫秒）</label>
        <UInputNumber
          id="refresh-ms"
          :min="0"
          :max="86400000"
          :format-options="{ useGrouping: false }"
          disable-wheel-change
          :model-value="doc.refreshMs ?? null"
          placeholder="默认"
          @update:model-value="emit('patch', { refreshMs: $event ?? undefined })" />
      </div>
      <div class="expanded help-field">
        <FieldHelp
          label="业务动作绑定"
          usage="勾选要通过 GraphQL 提供的自定义操作，例如取消订单或审批退款。可以多选，发布后生效。"
          :note="
            bindings.actions?.length
              ? '取消勾选可移除对应绑定。数据源只读时不能执行业务动作。'
              : '后端尚未注册可绑定的动作。需要先在后端实现并注册，再回到这里选择。'
          " />
        <USelectMenu
          multiple
          aria-label="业务动作绑定"
          :disabled="!bindings.actions?.length && !doc.actions?.length"
          :placeholder="bindings.actions?.length ? '选择业务动作' : '暂无可用动作'"
          :model-value="doc.actions ?? []"
          :items="bindings.actions ?? []"
          @update:model-value="emit('patch', { actions: $event })" />
      </div>
    </div>
  </section>
  <section class="panel secondary">
    <h2>
      <UIcon name="i-lucide-file-code-2" />
      GraphQL 操作白名单
    </h2>
    <p>粘贴客户端发送的 GraphQL 原文。白名单生效后，只有列入清单的业务查询、写入和订阅才能执行。</p>
    <details v-if="loadedDocuments.length" class="mb-4">
      <summary class="cursor-pointer">当前生效的白名单 · {{ loadedDocuments.length }}</summary>
      <DocumentSignatures :documents="loadedDocuments" />
    </details>
    <div class="entry removable" v-for="(d, i) in doc.documents">
      <code>{{ d }}</code>
      <RemoveAction
        subject="白名单条目"
        :label="'白名单第 ' + (i + 1) + ' 条操作'"
        @confirm="emit('patch', { documents: doc.documents?.filter((_, j) => i !== j) })" />
    </div>
    <form class="mt-4" @submit.prevent="addDocument">
      <UTextarea
        class="w-full"
        :ui="{ base: 'font-mono bg-(--canvas) leading-6' }"
        :rows="3"
        v-model="clientDoc"
        required
        placeholder="query GetProducts { products { id name } }"
        aria-label="GraphQL 操作原文" />
      <div class="action-bar mt-4">
        <UButton
          variant="outline"
          color="neutral"
          type="submit"
          icon="i-lucide-plus"
          label="加入白名单" />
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
  .module-grid .expanded {
    grid-column: span 2;
  }
}
@container (600px < width < 56rem) {
  .module-grid .expanded:last-child {
    grid-column: 1 / -1;
  }
}
</style>
