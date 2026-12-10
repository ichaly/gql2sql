import { defineAsyncComponent, type Component } from 'vue'
import type { NuxtUIOptions } from '@nuxt/ui/unplugin'
import PrimaryKey from '~icons/kubai/key'
import RequiredColumn from '~icons/kubai/asterisk'
import NullableColumn from '~icons/kubai/brackets'
import TableIcon from '~icons/kubai/layout-grid'
import SettingsIcon from '~icons/kubai/settings'
import HistoryIcon from '~icons/kubai/history'
import SearchIcon from '~icons/kubai/search'
import TableSimpleIcon from '~icons/kubai/table'
import NavigationIcon from '~icons/kubai/menu'
import DropdownIcon from '~icons/kubai/chevron-down'
import CheckIcon from '~icons/kubai/check'
import CloseIcon from '~icons/kubai/x'
import LoadingIcon from '~icons/kubai/loader-circle'
import FileIcon from '~icons/kubai/file'
import UploadIcon from '~icons/kubai/upload'
import HiddenColumn from '~icons/custom/hidden-column'

export {
  PrimaryKey,
  RequiredColumn,
  NullableColumn,
  TableIcon,
  SettingsIcon,
  HistoryIcon,
  SearchIcon,
  TableSimpleIcon,
  NavigationIcon,
  DropdownIcon,
  CheckIcon,
  CloseIcon,
  LoadingIcon,
  FileIcon,
  UploadIcon,
  HiddenColumn,
}

type ThemeIcon = keyof NonNullable<NonNullable<NuxtUIOptions['ui']>['icons']>

export const themeIcons = {
  arrowDown: defineAsyncComponent(() => import('~icons/kubai/arrow-down')),
  arrowLeft: defineAsyncComponent(() => import('~icons/kubai/arrow-left')),
  arrowRight: defineAsyncComponent(() => import('~icons/kubai/arrow-right')),
  arrowUp: defineAsyncComponent(() => import('~icons/kubai/arrow-up')),
  caution: defineAsyncComponent(() => import('~icons/kubai/circle-alert')),
  check: CheckIcon,
  chevronDoubleLeft: defineAsyncComponent(() => import('~icons/kubai/chevrons-left')),
  chevronDoubleRight: defineAsyncComponent(() => import('~icons/kubai/chevrons-right')),
  chevronDown: DropdownIcon,
  chevronLeft: defineAsyncComponent(() => import('~icons/kubai/chevron-left')),
  chevronRight: defineAsyncComponent(() => import('~icons/kubai/chevron-right')),
  chevronUp: defineAsyncComponent(() => import('~icons/kubai/chevron-up')),
  close: CloseIcon,
  copy: defineAsyncComponent(() => import('~icons/kubai/copy')),
  copyCheck: defineAsyncComponent(() => import('~icons/kubai/clipboard-check')),
  dark: defineAsyncComponent(() => import('~icons/kubai/moon')),
  drag: defineAsyncComponent(() => import('~icons/kubai/grip-vertical')),
  edit: defineAsyncComponent(() => import('~icons/kubai/pencil')),
  ellipsis: defineAsyncComponent(() => import('~icons/kubai/more-horizontal')),
  error: defineAsyncComponent(() => import('~icons/kubai/circle-x')),
  external: defineAsyncComponent(() => import('~icons/kubai/arrow-up-right')),
  eye: defineAsyncComponent(() => import('~icons/kubai/eye')),
  eyeOff: defineAsyncComponent(() => import('~icons/kubai/eye-off')),
  file: FileIcon,
  folder: defineAsyncComponent(() => import('~icons/kubai/folder')),
  folderOpen: defineAsyncComponent(() => import('~icons/kubai/folder-open')),
  hash: defineAsyncComponent(() => import('~icons/kubai/hash')),
  info: defineAsyncComponent(() => import('~icons/kubai/info')),
  light: defineAsyncComponent(() => import('~icons/kubai/sun')),
  loading: LoadingIcon,
  menu: NavigationIcon,
  minus: defineAsyncComponent(() => import('~icons/kubai/minus')),
  panelClose: defineAsyncComponent(() => import('~icons/kubai/panel-left-close')),
  panelOpen: defineAsyncComponent(() => import('~icons/kubai/panel-left-open')),
  plus: defineAsyncComponent(() => import('~icons/kubai/plus')),
  reload: defineAsyncComponent(() => import('~icons/kubai/rotate-ccw')),
  search: SearchIcon,
  stop: defineAsyncComponent(() => import('~icons/kubai/square')),
  star: defineAsyncComponent(() => import('~icons/kubai/star')),
  success: defineAsyncComponent(() => import('~icons/kubai/circle-check')),
  system: defineAsyncComponent(() => import('~icons/kubai/monitor')),
  tip: defineAsyncComponent(() => import('~icons/kubai/lightbulb')),
  trash: defineAsyncComponent(() => import('~icons/kubai/trash')),
  upload: UploadIcon,
  warning: defineAsyncComponent(() => import('~icons/kubai/triangle-alert')),
} satisfies Record<ThemeIcon, Component>
