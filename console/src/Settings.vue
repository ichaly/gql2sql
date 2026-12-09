<script setup lang="ts">
import { computed, ref } from 'vue'
import type { Config, Bindings, Resource } from './api'
const props = defineProps<{ doc: Config; bindings: Bindings; tables: string[] }>()
const emit = defineEmits<{ patch: [value: Partial<Config>]; replace: [value: Config] }>()
const gateway = computed(() => props.doc.gateway ?? { services: [], relations: [] })
const from = ref(''),
  to = ref(''),
  clientDoc = ref('')
const importError = ref('')
async function importFile(event: Event) {
  const el = event.target as HTMLInputElement
  try {
    const f = el.files?.[0]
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
  } finally {
    el.value = ''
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
    <h2>模块配置</h2>
    <div class="form-grid">
      <label
        >表发现模式<select
          :value="Array.isArray(doc.tables) ? 'select' : 'auto'"
          @change="
            emit('patch', {
              tables: ($event.target as HTMLSelectElement).value === 'auto' ? undefined : [],
            })
          "
        >
          <option value="auto">自动发现</option>
          <option value="select">指定表清单</option>
        </select></label
      >
      <label v-if="Array.isArray(doc.tables)"
        >表清单<q-select
          outlined
          dense
          use-chips
          multiple
          :model-value="doc.tables"
          :options="tables"
          @update:model-value="emit('patch', { tables: $event })"
      /></label>
      <label
        >订阅刷新间隔（毫秒）<input
          type="number"
          min="0"
          :value="doc.refreshMs"
          placeholder="继承"
          @change="
            emit('patch', {
              refreshMs:
                ($event.target as HTMLInputElement).value === ''
                  ? undefined
                  : Number(($event.target as HTMLInputElement).value),
            })
          "
      /></label>
      <label
        v-for="b in [
          ['policy', '权限策略', 'policies'],
          ['cache', '缓存修订源', 'caches'],
          ['errorSink', '错误接收器', 'errors'],
        ] as const"
        :key="b[0]"
        >{{ b[1]
        }}<select
          :value="doc[b[0]] ?? ''"
          @change="emit('patch', { [b[0]]: ($event.target as HTMLSelectElement).value })"
        >
          <option value="">继承</option>
          <option v-for="v in bindings[b[2]]">{{ v }}</option>
        </select></label
      >
      <label
        >业务动作绑定<q-select
          outlined
          dense
          multiple
          use-chips
          :model-value="doc.actions ?? []"
          :options="bindings.actions ?? []"
          @update:model-value="emit('patch', { actions: $event })"
      /></label>
    </div>
    <h3>注册的 GraphQL 文档</h3>
    <div class="entry" v-for="(d, i) in doc.documents">
      <code>{{ d }}</code
      ><button @click="emit('patch', { documents: doc.documents?.filter((_, j) => i !== j) })">
        移除
      </button>
    </div>
    <form @submit.prevent="addDocument">
      <textarea v-model="clientDoc" required placeholder="query { … }" aria-label="注册文档" />
      <div class="actions"><q-btn outline color="primary" type="submit" label="添加文档" /></div>
    </form>
  </section>
  <section class="panel secondary">
    <h2>网关组合</h2>
    <p v-if="!bindings.services?.length">宿主尚未注册下游服务。</p>
    <label v-else
      >下游服务<q-select
        outlined
        dense
        use-chips
        multiple
        :options="bindings.services"
        :model-value="gateway.services ?? []"
        @update:model-value="emit('patch', { gateway: { ...gateway, services: $event } })"
    /></label>
    <div class="entry" v-for="(r, i) in gateway.relations">
      <span>{{ r.from }} → {{ r.to }}</span
      ><button
        @click="
          emit('patch', {
            gateway: { ...gateway, relations: gateway.relations?.filter((_, j) => j !== i) },
          })
        "
      >
        移除
      </button>
    </div>
    <form v-if="bindings.services?.length" class="form-grid" @submit.prevent="link">
      <label>来源字段<input required placeholder="orders.Order.customer" v-model="from" /></label
      ><label>目标主键<input required placeholder="crm.Customer.id" v-model="to" /></label>
      <div class="actions"><q-btn outline type="submit" color="primary" label="添加跨模块关系" /></div>
    </form>
  </section>
  <section class="panel secondary">
    <h2>配置文件</h2>
    <p>导入内容进入本地编辑区，发布后生效。</p>
    <label>导入 JSON<input type="file" accept="application/json,.json" @change="importFile" /></label>
    <p v-if="importError" role="alert">{{ importError }}</p>
    <div class="actions"><q-btn flat label="导出当前配置" @click="download" /></div>
  </section>
</template>
