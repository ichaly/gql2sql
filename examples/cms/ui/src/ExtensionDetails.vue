<script setup lang="ts">
import { defineAsyncComponent, computed, onUnmounted, ref, shallowRef } from 'vue'
import satisfies from 'semver/functions/satisfies'
import { request, type Row } from './api'
import { message, tr } from './locale'

const MarkdownText = defineAsyncComponent(() => import('./MarkdownText.vue'))
const { id, installed } = defineProps<{ id: string; installed?: Row[] }>()
defineEmits<{ back: []; browse: [id: string]; install: [item: Row] }>()
const controller = new AbortController()
onUnmounted(() => controller.abort())
const detail = shallowRef<Row>()
const account = shallowRef<Row>()
const selected = ref(0)
const version = computed(() => detail.value?.versions[selected.value])
const baseline = '11.17.4'
const compatible = computed(() => satisfies(baseline, version.value.hostVersion))
const limit = ref(-1)
const atLimit = computed(
  () =>
    limit.value >= 0 &&
    (installed?.filter((row) => row.kind && !row.bundle).length ?? 0) +
      (version.value?.bundled.length ?? 0) >=
      limit.value,
)
const error = ref('')
const loading = ref(false)
const downloads = computed(() => {
  const list: { date: string; count: number }[] = detail.value?.downloads ?? []
  const max = Math.max(1, ...list.map((row) => row.count))
  return list.map((row) => ({ ...row, height: (100 * row.count) / max }))
})
const info = computed(() => {
  const row = version.value
  if (!row) return []
  return [
    [tr('兼容版本', 'Host version'), row.hostVersion],
    [tr('发布日期', 'Published'), row.publishDate?.slice(0, 10)],
    [tr('解压大小', 'Unpacked size'), row.unpackedSize.toLocaleString() + ' B'],
    [tr('文件数量', 'Files'), row.fileCount],
    [tr('许可证', 'License'), row.license ?? detail.value?.license],
  ].filter(([, value]) => value != null)
})
async function read(user?: string) {
  if (loading.value) return
  loading.value = true
  error.value = ''
  try {
    const data = await request(
      user
        ? `query Publisher($id:String!){registryAccount(id:$id){id username verified githubUsername githubName githubBio githubCompany githubLocation githubBlog}}`
        : `query Details($id:String!){registryExtensionLimit registryExtension(id:$id){
      name type description readme license verified totalDownloads downloads{date count}
      versions{id version verified type hostVersion publishDate unpackedSize fileCount license
        publisher{id username verified} bundled{name type} maintainers{accountsId{id username verified}}}
    }}`,
      { id: user ?? id },
      controller.signal,
    )
    if (user) account.value = data.registryAccount
    else {
      limit.value = data.registryExtensionLimit
      detail.value = data.registryExtension
    }
  } catch (e) {
    error.value = message(e)
  } finally {
    loading.value = false
  }
}
void read()
</script>
<template>
  <section class="my-4 space-y-4 wrap-anywhere">
    <UButton
      variant="ghost"
      icon="i-lucide-arrow-left"
      @click="account ? (account = undefined) : $emit('back')">
      {{
        account ? tr('返回扩展详情', 'Back to extension') : tr('返回搜索结果', 'Back to results')
      }}
    </UButton>
    <p v-if="loading" role="status">{{ tr('正在加载…', 'Loading…') }}</p>
    <p v-if="error" role="alert">{{ error }}</p>
    <template v-if="account">
      <h2 class="text-xl font-semibold">{{ account.githubName || account.username }}</h2>
      <p>@{{ account.username }} {{ account.verified ? '✓' : '' }}</p>
      <p>{{ account.githubBio }}</p>
      <p>
        {{
          [account.githubCompany, account.githubLocation, account.githubBlog]
            .filter(Boolean)
            .join(' · ')
        }}
      </p>
      <UButton @click="$emit('browse', account.id)">
        {{ tr('查看此发布者的扩展', 'View publisher extensions') }}
      </UButton>
    </template>
    <template v-else-if="detail">
      <div class="line">
        <h2 class="text-xl font-semibold">{{ detail.name }}</h2>
        <UBadge v-if="detail.verified" variant="subtle">{{ tr('已验证', 'Verified') }}</UBadge>
        <select
          v-if="version"
          class="ml-auto"
          :aria-label="tr('扩展版本', 'Extension version')"
          v-model="selected">
          <option v-for="(v, index) in detail.versions" :key="v.id" :value="index">
            {{ v.version }}{{ v.verified ? ' ✓' : '' }}
          </option>
        </select>
      </div>
      <p>{{ detail.description }}</p>
      <div class="grid gap-5 md:grid-cols-[minmax(0,1fr)_18rem]">
        <aside class="space-y-3 rounded-lg border border-default p-4 md:order-last">
          <p>{{ detail.totalDownloads.toLocaleString() }} {{ tr('次下载', 'downloads') }}</p>
          <div
            v-if="downloads.length"
            class="flex h-14 items-end gap-px"
            role="img"
            :aria-label="tr('每日下载量', 'Daily downloads')">
            <UTooltip v-for="d in downloads" :key="d.date" :text="d.date + ' · ' + d.count">
              <div role="img" :aria-label="d.date + ' · ' + d.count"
                class="flex-1 rounded-t bg-primary"
                :style="{ height: d.height + '%' }"></div>
            </UTooltip>
          </div>
          <template v-if="version">
            <p class="text-sm" :class="compatible ? 'text-muted' : 'text-warning'">
              {{
                compatible
                  ? tr(`版本范围包含 Directus ${baseline}`, `Supports Directus ${baseline}`)
                  : tr(
                      `无法确认兼容 Directus ${baseline}`,
                      `Compatibility with Directus ${baseline} is uncertain`,
                    )
              }}
            </p>
            <p v-if="atLimit" role="status">
              {{ tr(`已达到扩展数量上限（${limit}）`, `Extension limit reached (${limit})`) }}
            </p>
            <UButton
              v-if="installed"
              :disabled="loading || atLimit || installed.some((r) => r.name === detail?.name)"
              @click="
                $emit('install', {
                  id,
                  version: version.id,
                  name: detail.name,
                  releaseTag: version.version,
                })
              ">
              {{
                installed.some((r) => r.name === detail?.name)
                  ? tr('已安装', 'Installed')
                  : tr('安装扩展包', 'Install package')
              }}
            </UButton>
            <p>{{ tr('发布者', 'Publisher') }}</p>
            <UButton
              variant="link"
              :disabled="loading || !version.publisher.id"
              @click="read(version.publisher.id)">
              {{ version.publisher.username }} {{ version.publisher.verified ? '✓' : '' }}
            </UButton>
            <div v-if="version.maintainers?.length">
              <p>{{ tr('维护者', 'Maintainers') }}</p>
              <UButton
                v-for="{ accountsId: person } in version.maintainers"
                :key="person.id"
                variant="link"
                :disabled="loading || !person.id"
                @click="read(person.id)">
                {{ person.username }}
              </UButton>
            </div>
            <dl class="space-y-2 text-sm">
              <div v-for="[key, value] in info" :key="key" class="flex justify-between gap-3">
                <dt class="text-muted">{{ key }}</dt>
                <dd>{{ value }}</dd>
              </div>
            </dl>
            <div v-for="entry in version.bundled" :key="entry.type + entry.name">
              {{ entry.name }} · {{ entry.type }}
            </div>
          </template>
        </aside>
        <MarkdownText v-if="detail.readme" :text="detail.readme" />
        <p v-else class="text-sm">{{ tr('暂无说明', 'No readme available') }}</p>
      </div>
    </template>
  </section>
</template>
