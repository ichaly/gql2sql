# Directus 功能对照

[开发计划](README.md) · [CMS 验收](21-cms.md) · [浏览器回归](../../cms/tests/content.spec.ts)

对照 [Directus API 参考](https://directus.com/docs/api) 与 [官方规范包](https://www.npmjs.com/package/@directus/openapi/v/0.4.0)。基线固定为 `@directus/openapi@0.4.0` 内的 `dist/oas.json`，版本 11.17.4。按 `paths` 下各操作的首个标签分组，保留所有 247 个不同的 operationId，共 34 组。保留路径中的零宽字符以区分单条与多条。以下操作标识用于追踪行为，客户端统一调用 GraphQL。

## 验收口径

对齐 Directus 的目的是检验和完善 gql2sql。每个场景分别核对项目提供的通用能力、独立测试和示例交互。只在 CMS 内写死相同行为不能算引擎已支持。

每项核对调用者、输入、可见结果、持久化、副作用、拒绝和回滚场景。每个条目仍需逐项验证。同组存在功能不等于全部操作达标。控制台负责建模和引擎配置，CMS 负责内容和业务管理。涉及第三方服务的流程独立验证，不能把模拟返回记为在线对接完成。

接口清单还需配合 [内容指南](https://directus.com/docs/guides/content/explore) 逐页验证布局、过滤组、预览、协同编辑、快捷键、多语言与移动端。系统翻译字符串、内容译本与界面语言分开验收。[命名版本](https://directus.com/docs/guides/content/content-versioning) 与审计快照分开验收。

| 分组 | 操作数 | 当前范围及待验收项 |
|---|---:|---|
| AI | 3 | 待实现或逐项核验 |
| Access | 8 | 宿主策略授权，缺规则管理 |
| Activity | 2 | 八类内容的增改删活动流、当前记录导航及文章和译本快照。缺其余集合、操作主体、IP 和操作详情 |
| Assets | 3 | 原件、缩略图、焦点裁剪、租户 PNG/JPEG 预设、混合文件与目录 ZIP 下载，缺变换链、格式协商和大文件流式下载 |
| Authentication | 7 | 邮箱登录、动态码、注销、轮换、本机 SMTP 找回，缺自定义重置链接、独立刷新凭证和第三方登录 |
| Collections | 5 | 表发现、显式登记只读 SQL 视图与配置控制台，缺集合建模全流程 |
| Comments | 8 | 文章评论、本人修改和删除，缺通用集合、提及与富文本 |
| Dashboards | 8 | 创建、重命名、删除仪表盘，缺布局管理和复制 |
| Deployments | 15 | 待实现或逐项核验 |
| Extensions | 7 | 待实现或逐项核验 |
| Fields | 7 | 字段发现、控件、授权、JSON 顶层整数和字符串键、文本及整数数组、只读计算字段，缺字段建模全流程 |
| Files | 12 | 按内容识别文件、分片上传、缩略图、格式与尺寸提取、编辑、标签交集筛选、商品封面、下载、逐个提交的多文件队列、租户配额和 [S3 原件存储](../cms.md#s3-原件存储)、[从网址导入](../cms.md#从网址导入)，缺超大文件流式处理 |
| Flows | 10 | 文章审批事件触发、启停和成功日志，缺手动与定时触发、重试 |
| Folders | 8 | 多级文件夹、移动防环与图片归档，缺目录树分页、同名规则和批量移动 |
| Items | 10 | 通用表操作、导入导出、日历、列表、卡片、分页看板、状态流转和 PostgreSQL 全文检索，缺单例和地图 |
| MCP | 2 | 待实现或逐项核验 |
| Metrics | 1 | 待实现或逐项核验 |
| Notifications | 8 | 审批动作通知、接收人隔离，缺手动发送和提及 |
| Operations | 8 | 线性条件检查和角色通知，缺分支、数据映射与外部操作 |
| Panels | 8 | 分组和聚合指标，缺布局、时间序列和图表类型 |
| Permissions | 10 | 操作、行列、租户、分区读取约束和属性预设，缺用户权限汇总及逐项验权接口 |
| Policies | 8 | 宿主策略和配置控制台，缺多策略的账号授权验收 |
| Presets | 8 | 个人、角色和团队视图、版本校验和默认值优先级，缺批量预设管理 |
| Relations | 6 | 关联读写，缺关系建模全流程 |
| Revisions | 2 | 历史列表和载入，缺全字段关系回退 |
| Roles | 8 | 固定角色和账号分配，缺角色树与动态角色 |
| Schema | 3 | 待实现或逐项核验 |
| Server | 5 | 自省已覆盖，缺服务状态接口对照 |
| Settings | 2 | 待实现或逐项核验 |
| Shares | 10 | 文章、商品和文件分享，含明细、密码、时限、次数和撤销。缺动态角色、关联范围及批量创建与更新 |
| Translations | 8 | 界面和业务译本已有覆盖，系统翻译字符串仍需独立管理 |
| Users | 18 | 邀请激活、角色和状态管理、双因素认证，缺用户偏好和自助注册 |
| Utilities | 8 | CSV 和历史值载入，缺其余工具链 |
| Versions | 11 | 文章命名版本、标题正文差异、冲突检查及合并，缺关系版本与批量版本 |

## 跨模块验收证据

下面按行为关联[浏览器场景](../../cms/tests/content.spec.ts)与服务端检查，标识沿用官方规范。关联只证明列出的行为，其他输入、角色和边界仍需核验。直接 GraphQL 调用可复用同一操作，不需要额外的业务 REST 接口。

| Directus 操作 | gql2sql 入口 | 已核对的行为 | 仍需核验 |
|---|---|---|---|
| `getActivities`、`getActivity` | `events`、`events(id: …)`、`item` | 发布者查询与实时更新、跨集合导航、编辑者拒绝、按租户隔离、事务回滚不留日志 | 操作主体、IP、来源、全局覆盖和操作详情 |
| `invite`、`acceptInvite`、`login`、`logout` | `inviteUser`、`acceptInvite`、`login`、`logout` | 一次性激活、密码登录、注销与停用后清退 | 邀请邮件、第三方登录 |
| `refresh` | `refreshSession` | 当前会话轮换并拒绝旧凭证 | 独立刷新凭证与 Cookie 模式 |
| `generateTwoFactorSecret`、`meTfaEnable`、`meTfaDisable` | `generateTwoFactorSecret`、`enableTwoFactor`、`disableTwoFactor` | 二维码解码为有效图片，独立验证器由密钥生成动态码，拒绝重复时间片，修改后撤销旧会话 | 真机扫描、强制开启策略 |
| `passwordRequest`、`passwordReset` | 同名 mutation | 本机 SMTP 实际收信，未知邮箱返回相同提示，拒绝过期或使用过的重置码 | 自定义跳转地址、外部邮件服务 |
| `createPreset`、`updatePreset`、`deletePreset`、`getPresets` | `saveBookmark`、`deleteBookmark`、`bookmarks`、`cms.defaultView` | 创建人限制、版本校验、权限回退、跨浏览器撤销 | 批量设置、完整布局参数 |
| `createShare`、`updateShare`、`getShareInfo`、`authenticateShare`、`deleteShare` | `saveShare`、`shareInfo`、`accessShare`、`shares` | 单条行范围、密码、最大访问次数、到期、创建人撤权、访客清退 | 自定义继承角色与关联访问 |
| `downloadFiles`、`downloadFolder` | [打包下载](../cms.md#打包下载)和 `assetArchive` | ZIP 解压后比对原图与 JSON 原件、重复文件名、多级目录、空目录、混入其他租户或重复 ID 时拒绝 | 最多 200 项和 10 MiB，未做异步大包 |
| `getAsset`、`updateFile` | `assets.focalX`、`assets.focalY` 和 `assetVariant` | 保存相对焦点、按指定像素裁剪、预览与下载、只读用户、跨租户不可见、原图字节不变 | 缺格式协商、更多处理选项及变体缓存 |
| `getAsset` 预设 | `assetPresets` 和 `assetVariant(preset:)` | 管理员配置尺寸、缩放、PNG/JPEG 和质量，读者选择预设，JPEG 白边及尺寸、越权和删除后失效 | 缺变换链、预设强制策略和无损 WebP 输出 |
| `getFiles`、`updateFile` | `assets.tags` 和 `where.tags.overlaps` | 标签录入、交集筛选、移除全部标签与数据库回读 | 批量标签管理、历史标签建议 |
| `uploadFile`、`getFile`、`deleteFile` | `assets`、`products.assetId` | 文件原件比对、文本与图片双向替换、伪装扩展名、限时分享、商品封面仅允许同租户图片、替换冲突回滚、上传队列失败续传、创建响应丢失时在原表单重试、刷新后核对回执、同版本并发替换、配额争用与删除释放、S3 原件回读和孤立对象回收 | 超过 8 MiB 的文件、跨标签页恢复队列、超出白名单的格式 |
| `importFile` | `importFile(url:)` 暂存后使用 `assets` 保存 | 受信来源、拒绝重定向和凭证、按内容识别、分片归属、重复导入和回滚 | 需要显式配置来源，接口分为暂存与保存，单文件最多 8 MiB |
| `createTusUpload`、`uploadTusChunk`、`getTusUploadStatus`、`deleteTusUpload` | `uploadChunk` 首片创建、`uploadStatus`、`cancelUpload` | 丢失响应后续传、双进程争抢最后一个名额、重复首片与末片、取消与续传竞态、过期、身份隔离、错误摘要、保存回滚和清理 | 仅对齐续传行为，GraphQL 不提供 tus HTTP 协议兼容，跨设备恢复队列待实现 |
| `updateFile`、`uploadFile` | [图片编辑](../cms.md#图片上传和编辑)和 `assets` | 浏览器编辑旋转、翻转、裁剪、覆盖和另存，读回检查像素和尺寸 | [文件管理指南](https://directus.com/docs/guides/files/manage)中的 EXIF、自定义元数据和更多变体选项仍需核对 |
| `createFolder`、`getFolder`、`updateFolder` | `folders`、`walk`、`moveFolder` | 创建下级、路径导航、换上级、防环及原值检查 | 批量移动、目录树分页 |

[认证反例](../../examples/cms/accounts_test.go)覆盖重置码与邀请、会话的用途隔离、停用后旧码失效、绑定会话与持久化密钥。[引擎测试](../../cms_test.go)验证自定义订阅重新认证和默认视图按选集加载。[三库规格](22-compatibility.md#三库规格入口)单独核对 T01、T02 的语句数和结果。

## 操作索引

- **AI**　`aiChat`、`aiObject`、`aiFileUpload`
- **Access**　`getAccessRules`、`createAccessRules`、`updateAccessRules`、`deleteAccessRules`、`createAccessRule`、`getAccessRule`、`updateAccessRule`、`deleteAccessRule`
- **Activity**　`getActivities`、`getActivity`
- **Assets**　`downloadFiles`、`downloadFolder`、`getAsset`
- **Authentication**　`login`、`logout`、`oauth`、`oauthProvider`、`passwordRequest`、`passwordReset`、`refresh`
- **Collections**　`getCollections`、`createCollection`、`getCollection`、`updateCollection`、`deleteCollection`
- **Comments**　`getComments`、`createComments`、`updateComments`、`deleteComments`、`createComment`、`getComment`、`updateComment`、`deleteComment`
- **Dashboards**　`getDashboards`、`createDashboards`、`updateDashboards`、`deleteDashboards`、`createDashboard`、`getDashboard`、`updateDashboard`、`deleteDashboard`
- **Deployments**　`getDeployments`、`createDeployment`、`getDeployment`、`updateDeployment`、`deleteDeployment`、`getDeploymentDashboard`、`getDeploymentProjects`、`updateDeploymentProjects`、`getDeploymentProject`、`triggerDeployment`、`getDeploymentRuns`、`getDeploymentRunStats`、`getDeploymentRun`、`cancelDeploymentRun`、`receiveDeploymentWebhook`
- **Extensions**　`listExtensions`、`updateExtension`、`deleteExtension`、`listRegistryExtensions`、`installRegistryExtension`、`reinstallRegistryExtension`、`uninstallRegistryExtension`
- **Fields**　`getFields`、`getCollectionFields`、`createField`、`updateFields`、`getCollectionField`、`updateField`、`deleteField`
- **Files**　`getFiles`、`uploadFile`、`updateFiles`、`deleteFiles`、`importFile`、`createTusUpload`、`uploadTusChunk`、`deleteTusUpload`、`getTusUploadStatus`、`getFile`、`updateFile`、`deleteFile`
- **Flows**　`getFlows`、`createFlows`、`updateFlows`、`deleteFlows`、`createFlow`、`getFlow`、`updateFlow`、`deleteFlow`、`triggerFlowGET`、`triggerFlowPOST`
- **Folders**　`getFolders`、`createFolders`、`updateFolders`、`deleteFolders`、`createFolder`、`getFolder`、`updateFolder`、`deleteFolder`
- **Items**　`getCollectionItems`、`createItems`、`updateItems`、`deleteItems`、`createItem`、`getCollectionItem`、`updateItem`、`deleteItem`、`getSingleton`、`updateSingleton`
- **MCP**　`getMcp`、`postMcp`
- **Metrics**　`getMetrics`
- **Notifications**　`getNotifications`、`createNotifications`、`updateNotifications`、`deleteNotifications`、`createNotification`、`getNotification`、`updateNotification`、`deleteNotification`
- **Operations**　`getOperations`、`createOperations`、`updateOperations`、`deleteOperations`、`createOperation`、`getOperation`、`updateOperation`、`deleteOperation`
- **Panels**　`getPanels`、`createPanels`、`updatePanels`、`deletePanels`、`createPanel`、`getPanel`、`updatePanel`、`deletePanel`
- **Permissions**　`getPermissions`、`createPermissions`、`updatePermissions`、`deletePermissions`、`createPermission`、`getPermission`、`updatePermission`、`deletePermission`、`getUserPermissions`、`readItemPermissions`
- **Policies**　`getPolicies`、`createPolicies`、`updatePolicies`、`deletePolicies`、`createPolicy`、`getPolicy`、`updatePolicy`、`deletePolicy`
- **Presets**　`getPresets`、`createPresets`、`updatePresets`、`deletePresets`、`createPreset`、`getPreset`、`updatePreset`、`deletePreset`
- **Relations**　`getRelations`、`createRelation`、`getRelationByCollection`、`getRelation`、`updateRelation`、`deleteRelation`
- **Revisions**　`getRevisions`、`getRevision`
- **Roles**　`getRoles`、`createRoles`、`updateRoles`、`deleteRoles`、`createRole`、`getRole`、`updateRole`、`deleteRole`
- **Schema**　`schemaApply`、`schemaDiff`、`schemaSnapshot`
- **Server**　`serverInfo`、`ping`、`readGraphqlSdl`、`readOpenApiSpec`、`serverHealth`
- **Settings**　`getSettings`、`updateSettings`
- **Shares**　`getShares`、`createShares`、`updatesShares`、`deleteShares`、`createShare`、`getShare`、`updateShare`、`deleteShare`、`authenticateShare`、`getShareInfo`
- **Translations**　`getTranslations`、`createTranslations`、`updateTranslations`、`deleteTranslations`、`createTranslation`、`getTranslation`、`updateTranslation`、`deleteTranslation`
- **Users**　`getUsers`、`createUsers`、`updateUsers`、`deleteUsers`、`createUser`、`getUser`、`updateUser`、`deleteUser`、`invite`、`acceptInvite`、`getMe`、`updateMe`、`meTfaDisable`、`meTfaEnable`、`generateTwoFactorSecret`、`updateLastUsedPageMe`、`registerUser`、`registerUserVerify`
- **Utilities**　`clear-cache`、`export`、`importBatch`、`import`、`random`、`sort`、`revert`、`generateTranslations`
- **Versions**　`getContentVersions`、`createContentVersions`、`updateContentVersions`、`deleteContentVersions`、`createContentVersion`、`getContentVersion`、`updateContentVersion`、`deleteContentVersion`、`compareContentVersion`、`promoteContentVersion`、`saveContentVersion`
