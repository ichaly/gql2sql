<script setup lang="ts">
import { onUnmounted, ref } from 'vue'
import { request, type Row } from './api'
import { tr, message } from './locale'
import ExtensionDetails from './ExtensionDetails.vue'
const { allowAll } = defineProps<{ installed?: Row[]; allowAll: boolean }>()
defineEmits<{ install: [item: Row] }>()
const selected = ref('')
function browse(id: string) {
  search.value = kind.value = selected.value = ''
  by.value = id
  sandbox.value = false
  void load()
}
const limit = 12
const search = ref('')
const by = ref('')
const kind = ref('')
const sort = ref('popular')
const sandbox = ref(false)
const total = ref<number>()
const rows = ref<Row[]>([])
const offset = ref(0)
const loading = ref(false)
const error = ref('')
const controller = new AbortController()
onUnmounted(() => controller.abort())
let filters: Row
async function load(start?: number) {
  if (loading.value) return
  if (start === undefined) {
    filters = {
      search: search.value.trim() || undefined,
      by: by.value.trim() || undefined,
      type: kind.value || undefined,
      sort: sort.value,
      sandbox: sandbox.value || undefined,
    }
  }
  loading.value = true
  error.value = ''
  try {
    const { registryExtensions: result } = await request(
      `query Registry($limit:Int!,$offset:Int,$search:String,$type:String,$by:String,$sort:String${allowAll ? ', $sandbox:Boolean' : ''}){
        registryExtensions(limit:$limit,offset:$offset,search:$search,type:$type,by:$by,sort:$sort${allowAll ? ', sandbox:$sandbox' : ''}){
          meta{filterCount}
          data{id name type description totalDownloads verified sandbox license hostVersion lastUpdated publisher{username verified}}
        }
      }`,
      { ...filters, limit, offset: start || undefined },
      controller.signal,
    )
    rows.value = result.data
    total.value = result.meta.filterCount
    offset.value = start ?? 0
  } catch (e) {
    error.value = message(e)
    total.value = undefined
    rows.value = []
  } finally {
    loading.value = false
  }
}
</script>
<template>
  <ExtensionDetails
    v-if="selected"
    :id="selected"
    :installed="installed"
    @install="$emit('install', $event)"
    @back="selected = ''"
    @browse="browse" />
  <section v-else class="mt-4">
    <form class="flex flex-wrap items-center gap-3" @submit.prevent="load()">
      <UInput
        v-model="search"
        :placeholder="tr('搜索扩展', 'Search extensions')"
        icon="i-lucide-search" />
      <UInput v-model="by" :placeholder="tr('发布者', 'Publisher')" />
      <select v-model="kind" :aria-label="tr('扩展类型', 'Extension type')">
        <option value="">{{ tr('全部类型', 'All types') }}</option>
        <option
          v-for="k in [
            'interface',
            'display',
            'layout',
            'module',
            'panel',
            'hook',
            'endpoint',
            'operation',
            'bundle',
          ]"
          :key="k">
          {{ k }}
        </option>
      </select>
      <select v-model="sort" :aria-label="tr('扩展排序', 'Sort extensions')">
        <option value="popular">{{ tr('热门', 'Popular') }}</option>
        <option value="recent">{{ tr('最近更新', 'Recently updated') }}</option>
        <option value="downloads">{{ tr('下载量', 'Downloads') }}</option>
      </select>
      <span v-if="!allowAll" class="text-muted">
        {{ tr('市场仅提供沙箱扩展', 'Sandboxed extensions only') }}
      </span>
      <UCheckbox v-else v-model="sandbox" :label="tr('仅沙箱扩展', 'Sandboxed only')" />
      <UButton type="submit" :loading="loading">{{ tr('搜索市场', 'Search marketplace') }}</UButton>
    </form>
    <p v-if="error" role="alert">{{ error }}</p>
    <p class="my-4 text-sm text-muted" v-else-if="total === undefined">
      {{
        tr(
          '搜索条件会发送到 Directus 公开扩展市场。',
          'Search filters are sent to the public Directus registry.',
        )
      }}
    </p>
    <template v-else>
      <p class="my-4 text-sm text-muted">{{ tr('匹配扩展', 'Matches') }} ({{ total }})</p>
      <div class="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
        <article
          v-for="item in rows"
          :key="item.id"
          class="rounded-lg border border-default p-4 wrap-anywhere">
          <div class="flex items-center gap-2">
            <button
              class="text-left font-semibold hover:underline"
              :disabled="loading"
              @click="selected = item.id">
              {{ item.name }}
            </button>
            <UBadge v-if="item.verified" variant="subtle">{{ tr('已验证', 'Verified') }}</UBadge>
          </div>
          <p class="mt-1 text-sm text-muted">
            {{ item.publisher.username }} {{ item.publisher.verified ? '✓' : '' }} ·
            {{ item.type }} · {{ item.totalDownloads }} {{ tr('次下载', 'downloads') }}
          </p>
          <p class="my-2">{{ item.description }}</p>
          <p class="text-xs text-muted">
            {{
              [
                item.sandbox ? 'Sandbox' : '',
                item.license,
                item.hostVersion,
                item.lastUpdated?.slice(0, 10),
              ]
                .filter(Boolean)
                .join(' · ')
            }}
          </p>
        </article>
      </div>
      <div class="actions mt-4">
        <UButton :disabled="loading || !offset" variant="ghost" @click="load(offset - limit)">
          {{ tr('上一页', 'Previous') }}
        </UButton>
        <UButton :disabled="loading || offset + limit >= total" @click="load(offset + limit)">
          {{ tr('下一页', 'Next') }}
        </UButton>
      </div>
    </template>
  </section>
</template>
