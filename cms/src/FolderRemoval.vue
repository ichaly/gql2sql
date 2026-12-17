<script setup lang="ts">
import { tr } from './locale'
const recursive = defineModel<boolean>({ required: true })
</script>
<template>
  <fieldset class="grid gap-3">
    <label>
      <input type="radio" v-model="recursive" :value="false" />
      {{ tr('将内容移到上级目录', 'Move contents to the parent folder') }}
    </label>
    <label>
      <input type="radio" v-model="recursive" :value="true" />
      {{ tr('同时删除所有文件和下级目录', 'Delete all files and subfolders') }}
    </label>
  </fieldset>
</template>
