# KubeAtlas HTTP API 契约

## 通用约定

页面和接口使用同一 HTTPS 来源。状态与身份响应使用 `Cache-Control: no-store`。JSON 内容采用 UTF-8。

浏览器先请求会话状态，保留服务端设置的 Cookie，在同源写请求中发送 `Origin`、`Content-Type: application/json` 和 `X-CSRF-Token`。该令牌取自最近一次会话响应，并与当前浏览器身份绑定。登录成功后使用新令牌，退出后重新读取匿名会话。会话 Cookie 为 `__Host-kubeatlas-session`，带 `HttpOnly`、`Secure`、`SameSite=Strict` 和 `Path=/`，有效期为 12 小时。

写请求的 JSON 正文上限默认为 16 KiB，提交接入凭据为 256 KiB，提交 kubeconfig 或发布请求为 2 MiB。内容或正文长度无效时返回 400，媒体类型错误时返回 415，来源或 CSRF 校验失败时返回 403。身份存储暂不可用时返回 503。上述错误均返回只含 `error` 字符串的 JSON。管理接口要求启用的平台管理员账号。写请求通过来源和 CSRF 校验后，匿名或已失效会话返回 401。发布、巡检和共享历史按账号的组授权校验。空列表用 `[]` 表示，响应使用 `no-store`。

## 接口目录

| 方法与路径 | 用途 |
| --- | --- |
| `GET /api/status` | 从本机 SQLite 读回平台首次初始化时间。 |
| `GET /api/auth/session` | 判断是否需要初始化，取得当前身份及写请求令牌。 |
| `POST /api/auth/bootstrap` | 用一次性令牌创建首个管理员并登录。 |
| `POST /api/auth/login` | 使用本地账号和密码登录。 |
| `POST /api/auth/logout` | 撤销当前登录会话。 |
| `POST /api/accounts/{id}/disable` | 管理员停用账号并撤销该账号的全部会话。 |
| `GET /api/accounts`、`POST /api/accounts` | 查询本地账号、创建普通账号。 |
| `GET /api/groups`、`POST /api/groups` | 查询用户组及成员、创建空组。 |
| `PUT /api/groups/{groupID}/members/{accountID}`、`DELETE /api/groups/{groupID}/members/{accountID}` | 添加或移除一个已有账号。 |
| `GET /api/groups/{groupID}/scopes` | 管理员读取候选集群及该组的显式授权。 |
| `PUT /api/groups/{groupID}/scopes/{clusterID}`、`DELETE /api/groups/{groupID}/scopes/{clusterID}` | 授予或收回一项整集群或命名空间权限。 |
| `GET /api/me/scopes`、`GET /api/me/scopes/{clusterID}` | 登录账号查询自己当前的全部范围或某个集群的范围。 |
| `GET /api/resources` | 按集群、资源类型和可选命名空间查询控制台表格及命名空间选项。 |
| `GET /api/overview` | 查询当前授权范围内的资源数量、同步状态和最近事件，可筛选单个集群。 |
| `GET /api/diagnostics/search`、`GET /api/diagnostics/resource` | 搜索已授权工作负载，按对象 UID 打开诊断详情。 |
| `GET /api/inspection/clusters/{id}/namespaces/{namespace}/pods/{name}/logs` | 读取指定 Pod 实例中一个容器的当前或上次运行日志。 |
| `GET /api/inspection/clusters/{id}/namespaces/{namespace}/secrets/{name}`、`POST …/secrets/{name}/reveal` | 读取一个已知 Secret 的键名，按键查看当前值。 |
| `GET /api/inspection/metrics` | 查询授权范围内的节点或容器用量与最近 24 小时实际样本。 |
| `GET /api/alerts`、`POST /api/alerts/{id}/ack` | 查询可见告警、计数、证据和个人确认状态，确认某次告警。 |
| `POST /api/releases/preview`、`POST /api/releases` | 解析目标冲突、生成资源计划及受理幂等发布或回滚批次。 |
| `GET /api/releases`、`GET /api/releases/{id}` | 分页查询共享历史，读取可见项的提交回执、清单和运行进度。 |
| `GET /api/releases/revisions` | 读取一个 Deployment 实例当前可选的回滚修订。 |
| `GET /api/delegations/{clusterID}/groups`、`GET /api/delegations/{clusterID}/groups/{groupID}` | 集群负责人选择已有组、读取该组在本集群的命名空间及可维护的名册。 |
| `PUT`、`DELETE /api/delegations/{clusterID}/groups/{groupID}/namespaces` | 负责人授予或收回本集群的一项命名空间授权。 |
| `PUT`、`DELETE /api/delegations/{clusterID}/groups/{groupID}/members` | 负责人按账号名维护仅获本集群命名空间授权的组成员。 |
| `GET /api/clusters`、`POST /api/clusters` | 查询集群登记、提交一次手工接入。 |
| `POST /api/clusters/import/preview`、`POST /api/clusters/import/context` | 预览上传或粘贴的配置，逐项登记选定上下文。 |
| `PUT /api/clusters/{id}/credentials` | 修正待接入项或轮换已接入集群的凭据。 |
| `POST /api/clusters/{id}/check` | 用当前已保存的凭据重新验证连接。 |

## 平台状态

`GET /api/status` 无需账号、请求体或参数。`HEAD` 也可检查响应状态及响应头。

| 状态 | 响应 |
| --- | --- |
| `200 OK` | `initializedAt` 为字符串，使用带 `Z` 的 RFC 3339 UTC 时间，可含小数秒。每次请求均从数据库读取。 |
| `503 Service Unavailable` | 数据库中的实例记录读取失败或时间格式无效。错误响应为 `{"error":"平台状态暂不可用"}`。 |
| `405 Method Not Allowed` | 使用不支持的方法时，HTTP 路由返回纯文本错误及 `Allow` 响应头。 |

成功响应示例

```json
{"initializedAt":"2026-12-10T02:15:30.123456Z"}
```

## 查询会话

`GET /api/auth/session` 接受匿名和已登录请求，无需请求体。正常返回 200。已过期、已注销或已停用的会话按匿名身份返回。`HEAD` 可检查响应头。

| 响应字段 | 类型 | 含义 |
| --- | --- | --- |
| `setupRequired` | 布尔值 | 是否仍可领取首个管理员初始化资格。 |
| `user` | 对象或 `null` | 登录时包含整数 `id`、字符串 `username`、布尔值 `isAdmin`。匿名时为 `null`。 |
| `csrfToken` | 字符串 | 当前浏览器写请求的令牌。匿名时服务会按需设置匿名 Cookie。 |

## 创建首个管理员

`POST /api/auth/bootstrap` 需要匿名会话的 CSRF 令牌和部署时提供的独立初始化令牌。

| 请求字段 | 类型 | 必填 | 含义 |
| --- | --- | --- | --- |
| `username` | 字符串 | 是 | 1～64 个 Unicode 字符，保留大小写，排除空白和控制字符。 |
| `password` | 字符串 | 是 | 12～128 个 Unicode 字符，作为新账号的密码。 |
| `bootstrapToken` | 字符串 | 是 | 私密初始化令牌文件中的单行文本。 |

成功时返回 200，签发登录 Cookie 并返回已登录会话对象。初始化令牌错误返回 403。账号或密码格式不符合要求返回 400。已有管理员或并发请求先完成了初始化时返回 409。密码计算繁忙时返回 429。

## 本地登录

`POST /api/auth/login` 需要匿名会话的 CSRF 令牌。

| 请求字段 | 类型 | 必填 | 含义 |
| --- | --- | --- | --- |
| `username` | 字符串 | 是 | 已有的本地账号名。 |
| `password` | 字符串 | 是 | 账号密码。 |

成功时返回 200、登录 Cookie 和已登录会话对象。未知账号、错误密码或停用账号统一返回 401。浏览器已经登录时返回 409。密码计算繁忙时返回 429。

## 账号、用户组与成员

本组接口均采用上文的管理员鉴权。`Account` 含整数 `id`、字符串 `username`、布尔值 `isAdmin` 和 `enabled`。`Group` 含整数 `id`、字符串 `name` 及整数数组 `memberIds`。

| 方法与路径 | 参数 | 成功响应 | 业务错误 |
| --- | --- | --- | --- |
| `GET /api/accounts` | 无 | 200，`accounts` 数组包含启用及停用的 `Account` | 存储读取失败 503 |
| `POST /api/accounts` | 正文 `username`、`password` 均为必填字符串，格式同创建首个管理员 | 201，返回新 `Account`，角色为普通账号 | 格式错误 400，重名 409，密码计算繁忙 429 |
| `GET /api/groups` | 无 | 200，`groups` 数组包含每个 `Group` | 存储读取失败 503 |
| `POST /api/groups` | 正文 `name` 为必填字符串，去除首尾空白后为 1～64 个字符，不含控制字符 | 201，新 `Group` 的 `memberIds` 为空 | 格式错误 400，重名 409 |
| `PUT /api/groups/{groupID}/members/{accountID}` | 两个正整数路径参数均必填，正文 `{}` | 204，成员关系已建立 | 编号无效 400，组或账号不存在 404，关系已存在 409 |
| `DELETE /api/groups/{groupID}/members/{accountID}` | 同上 | 204，移除该组内的一条关系 | 编号无效 400，组、账号或关系不存在 404 |

## 集群登记与凭据

本组接口均要求管理员。`GET /api/clusters` 无参数，返回 200 和 `clusters` 数组，按登记 ID 倒序，包含待接入项。数组元素的 `id`、`revision` 为整数，其余字段为字符串。`name` 和 `endpoint` 标识登记项，`status` 为 `pending` 或 `connected`。`version` 为已验证的 Kubernetes 版本，`metricsVersion` 为可用指标版本，未取得时为空字符串。`message` 是脱敏的验证结果，`checkedAt` 为最近一次已保存的验证时间（RFC 3339 UTC）。`revision` 随每次保存递增。

| 字段与位置 | 类型 | 必填 | 约束 |
| --- | --- | --- | --- |
| `id`（路径） | 正整数 | 更新与重验必填 | 使用列表返回的登记 ID |
| `name`（正文） | 字符串 | 新建必填 | 去除首尾空白后为 1～64 个可显示字符 |
| `endpoint`（正文） | 字符串 | 新建必填，修正待接入项时可选 | HTTPS 主机及可选端口。同一规范地址只能登记一次，已连接项绑定原地址和集群身份 |
| `ca`（正文） | 字符串 | 新建、修正或轮换时必填 | PEM CA，最多 64 KiB |
| `token`（正文） | 字符串 | 令牌认证必填 | 单行 Bearer 令牌，最多 16 KiB |
| `clientCert`、`clientKey`（正文） | 字符串 | 客户端证书认证均必填 | PEM 证书和私钥，各最多 64 KiB。与非空 `token` 互斥 |
| `revision`（正文） | 正整数 | 更新与重验必填 | 最近读取的登记修订号 |

| 方法与路径 | 成功响应 | 业务错误 |
| --- | --- | --- |
| `POST /api/clusters` | 201，返回单条登记。地址与表单校验通过后，上游连接或认证失败会保存为 `pending`，可按 ID 重试 | 表单无效 400，地址重复 409 |
| `PUT /api/clusters/{id}/credentials` | 200，返回同一登记。待接入项首次验证成功后转为 `connected`，再次失败则更新原因 | 表单无效 400，无此项 404，修订过期、地址冲突或已接入集群身份变化 409。已接入项的新凭据验证失败返回 422，原凭据继续生效 |
| `POST /api/clusters/{id}/check` | 200，返回用已保存凭据重验后的登记 | 修订无效 400，无此项 404，过期修订、待接入状态或目标身份变化 409，已接入项验证失败 422 |

Metrics API 单独不可用时，核心资源验证成功的记录为 `connected`，指标版本为空，原因见 `message`。

## kubeconfig 导入

两条接口均要求管理员、同源 POST 和 CSRF 令牌。文件上传和粘贴使用相同的 JSON 请求。配置中的原始凭据仅作为输入。

| 正文字段 | 类型 | 必填 | 含义 |
| --- | --- | --- | --- |
| `kubeconfig` | 字符串 | 两个接口均必填 | 一份 YAML 或 JSON 格式的 `v1` `Config`，解码后的源文本最多 1 MiB，至少含一个上下文 |
| `index` | 从 0 开始的整数 | 单项导入必填 | 预览返回的上下文位置，与同一份配置搭配使用 |
| `requestId` | 字符串 | 单项导入必填 | 每个选中项单独使用一个标准小写、非零 UUID，重复提交复用该值 |

| 方法与路径 | 成功响应 | 业务错误 |
| --- | --- | --- |
| `POST /api/clusters/import/preview` | 200，`contexts` 数组按原顺序返回 `index`、上下文 `name`、规范化 `endpoint`、`authType`（`token`、`certificate` 或空字符串）及 `message`。预览只解析配置，逐项提示缺失资料 | 文件格式无效、多文档或缺少上下文 400，源文本超过 1 MiB 且正文可解码时 413 |
| `POST /api/clusters/import/context` | 201，返回一条集群登记。每个选中项独立验证和提交。连接或资料无效的项为 `pending`，无法解析的地址保存为空，可按 ID 补充后重试 | 预览的格式与大小错误同上，索引或请求标识无效 400，规范地址或请求标识已登记 409 |

登记显示名取上下文名的前 64 个字符，连接身份仍由集群验证决定。待接入项可通过 `PUT /api/clusters/{id}/credentials` 改用令牌或客户端证书。

## 用户组授权与我的范围

授权同时包含查看和发布。查询返回的范围对象包含 `clusterId`（整数）、`clusterName`（字符串）、`wholeCluster`（布尔值）和 `namespaces`（字符串数组）。除路径中的正整数编号外，GET 接口无必填参数。

| 方法与路径 | 认证与用途 | 成功响应 | 业务错误 |
| --- | --- | --- | --- |
| `GET /api/groups/{groupID}/scopes` | 管理员查询指定组 | 200，`clusters` 含所有已接入集群。各项列出该组实际授予的整集群标志及命名空间，包括被整集群覆盖的显式授权 | 编号无效 400，组不存在 404 |
| `PUT /api/groups/{groupID}/scopes/{clusterID}` | 管理员授予正文指定范围 | 204，空响应体 | 编号或正文无效 400，组或已接入集群不存在 404，已有该项授权 409 |
| `DELETE /api/groups/{groupID}/scopes/{clusterID}` | 管理员收回正文指定范围 | 204，空响应体，其他组或其他范围的授权各自生效 | 编号或正文无效 400，组、已接入集群或该项授权不存在 404 |
| `GET /api/me/scopes` | 任意登录账号查询当前组授权并集 | 200，`clusters` 仅含有权识别的集群。整集群授权用 `wholeCluster: true` 和空数组表示，命名空间按名称去重 | 会话无效 401 |
| `GET /api/me/scopes/{clusterID}` | 任意登录账号查询一个可见集群的范围 | 200，一个范围对象 | 会话无效 401，编号无效 400，无权、待接入或未知目标均为 404 |

| 授权写请求字段 | 类型 | 必填 | 含义 |
| --- | --- | --- | --- |
| `scope` | 字符串 | 是 | `cluster` 或 `namespace`，必须明确选择 |
| `namespace` | 字符串 | `namespace` 时必填 | 1～63 个小写字母、数字或连字符，首尾为字母或数字。`cluster` 时省略或为空 |

## 集群负责人委派

本组接口要求当前账号通过用户组取得目标集群的整集群授权。路径中的 `clusterID`、`groupID` 均为正整数。写入沿用同源、CSRF 和 JSON 约定，成功返回 204 和空响应体。服务端在同一事务内验证负责人资格、执行变更及写入成功审计。

| 方法与路径 | 请求参数 | 成功响应与业务行为 |
| --- | --- | --- |
| `GET /api/delegations/{clusterID}/groups` | 必填路径 `clusterID` | 200，`groups` 按编号升序列出已有组，每项只含整数 `id` 和字符串 `name`。 |
| `GET /api/delegations/{clusterID}/groups/{groupID}` | 两个路径编号均必填 | 200，返回 `id`、`name`、`namespaces`（本集群显式授权的命名空间名数组）、`canManageMembers`（布尔值）和 `members`。有成员维护权时 `members` 为账号名数组，空组返回 `[]`。成员由管理员维护时返回 `null`。 |
| `PUT /api/delegations/{clusterID}/groups/{groupID}/namespaces` | 必填字符串 `namespace`，规则同组授权接口 | 授予指定命名空间的查看与发布权。重复授权返回 409。 |
| `DELETE /api/delegations/{clusterID}/groups/{groupID}/namespaces` | 同上 | 收回该组在本集群的这一项授权。该项未生效时返回 404。 |
| `PUT /api/delegations/{clusterID}/groups/{groupID}/members` | 必填字符串 `username`，已有本地账号的完整名称 | 添加成员。账号不存在返回 404，已经在组内返回 409。 |
| `DELETE /api/delegations/{clusterID}/groups/{groupID}/members` | 同上 | 移除成员。账号不存在或不在该组中返回 404。 |

会话失效返回 401。路径编号或正文格式无效返回 400。有整集群授权的负责人查询未知组会收到 404。对无负责人权限、待接入或不存在的集群，委派接口统一返回 404。在成员写入前再次核对组的全部生效授权，跨集群组、含整集群授权的组及空授权组均返回 403。负责人仍可给已有组授予本集群的命名空间权限。

## Kubernetes 资源列表

`GET /api/resources?clusterId=11&kind=Pod&namespace=orders` 使用当前 HTTPS 登录会话，无请求体。平台管理员也需要目标集群的组授权。所有响应使用 `Cache-Control: no-store`。

| 查询参数 | 类型 | 必填 | 含义 |
| --- | --- | --- | --- |
| `clusterId` | 正整数 | 是 | 单个已登记集群的编号。 |
| `kind` | 字符串 | 是 | 下表中的 Kubernetes Kind，区分大小写。 |
| `namespace` | 字符串 | 否 | 合法的 Kubernetes 命名空间名称。省略或传空串表示本次授权范围内的全部对象。集群级类型只接受省略或空串。 |

整集群成员查询全部对象时读取目标 Kind 的集群集合。指定命名空间时只读取其集合。仅获命名空间授权的成员按有效组授权取并集，逐个读取选定空间。每个分页请求与最终响应均复核会话、组权限及登记 client 代次。平台还在读取前后核对 `kube-system` 的 UID。

| 作用域 | Kind | `columns` 的顺序 |
| --- | --- | --- |
| 命名空间 | Pod | 就绪、重启、节点、Pod IP |
| 命名空间 | Deployment | 就绪、可用副本、镜像 |
| 命名空间 | StatefulSet | 就绪、已更新副本、镜像 |
| 命名空间 | DaemonSet | 就绪、可用节点、镜像 |
| 命名空间 | Job | 完成数、就绪 Pod、活跃 Pod、镜像 |
| 命名空间 | CronJob | 调度、活跃任务、上次调度、镜像 |
| 命名空间 | Service | 类型、集群 IP、端口 |
| 命名空间 | Ingress | 入口类、主机 |
| 命名空间 | NetworkPolicy | 策略类型、入站规则数、出站规则数 |
| 命名空间 | PersistentVolumeClaim | 容量、访问模式、存储类 |
| 命名空间 | ConfigMap | 文本项数、二进制项数、不可变 |
| 整集群 | Node | Kubelet 版本、操作系统、架构 |
| 整集群 | Namespace | 终结器数 |
| 整集群 | IngressClass | 控制器 |
| 整集群 | PersistentVolume | 容量、访问模式、回收策略、存储类 |
| 整集群 | StorageClass | 供应器、回收策略、绑定模式、允许扩容 |

成功返回 `200`。示例为一个已就绪的 Pod。

```json
{
  "items": [{
    "name": "orders-api", "namespace": "orders", "uid": "b8afde30-35e3-48be-b845-3bdaa70fe69b",
    "createdAt": "2026-12-11T03:00:00Z", "status": "Running", "tone": "ok",
    "cells": ["1/1", "0", "worker-1", "10.42.0.8"],
    "fields": [{"label": "镜像", "value": "registry.example/team/orders:2.1"}]
  }],
  "columns": ["就绪", "重启", "节点", "Pod IP"],
  "namespaces": ["orders", "shared"]
}
```

- `items` 按命名空间、名称升序。每行必含字符串 `name`、`namespace`、`uid`、`status`、`tone` 和字符串数组 `cells`。集群级对象的 `namespace` 为 `""`。`createdAt` 为可选 RFC 3339 UTC 时间。`tone` 取 `ok`、`warn`、`error`、`neutral`。`fields` 是可选的 `{label,value}` 字符串对数组，Pod 有镜像时提供。
- `cells[i]` 对应 `columns[i]`。名称、命名空间、状态和创建时间由固定字段提供。缺少的展示值用 `—`。即使没有资源，`columns` 仍完整，`items` 为 `[]`。
- `namespaces` 已排序。受限成员取得该集群的全部授权空间，包含空空间。整集群成员取得完整 Namespace 列表。仅用于生成选项的 Namespace 查询被上游拒绝列举时，已获准读取的资源照常返回，选项为 `[]`。直接请求 `kind=Namespace` 仍向调用方报告上游限权。
- 每行只含该 Kind 的展示字段。ConfigMap 只显示项数和不可变标记。已知名称的 Secret 沿用[具名键名与单键查看接口](#容器日志与-secret)。
- 上游默认每页 50 项，跟随 `continue` 直至完整，并核对分页资源版本、对象类型与作用域。单页超过 8 MiB 时缩小页长重试。资源行和命名空间选项各限 5,000 项，单次读取的上游列表正文累计限 64 MiB，成功响应限 8 MiB，查询时限 30 秒。资源超限或中途失败会丢弃已收集的行。

| HTTP 状态 | 错误行为 |
| --- | --- |
| 400 | 参数缺失、重复、未知或无效，Kind 不支持（含 Secret），或集群级资源携带非空命名空间。 |
| 401 | 平台会话缺失、过期、被注销或账号已停用。 |
| 403 | Kubernetes 拒绝登记凭据，或凭据缺少读取目标集合、核实集群身份的权限。 |
| 404 | 集群或请求范围对该成员不可见，或 Kubernetes 未提供请求的集合或命名空间。 |
| 409 / 410 | 查询期间有效授权范围发生变化但目标仍可见，或上游分页快照过期。可重新发起完整查询。 |
| 413 / 429 | 达到数量或字节上限，或 Kubernetes 正在限流。 |
| 502 / 503 | 上游列表类型、作用域、分页或内容无效，或连接、登记身份、当前代客户端、存储或时限使读取无法完成。 |

接口错误正文只含 `error` 字符串，例如 `{"error":"集群接入凭据缺少该资源的 Kubernetes list 权限"}`。

## 巡检总览

`GET /api/overview` 需要有效登录会话。每次请求重新合并当前组权限，管理员查看业务资源也需相应组授权。响应使用 `Cache-Control: no-store`。

| 查询参数 | 类型 | 必填 | 含义 |
| --- | --- | --- | --- |
| `clusterId` | 正整数 | 否 | 省略时汇总全部可见集群。指定时只返回该集群的摘要和事件。 |

| 200 响应字段 | 类型 | 含义 |
| --- | --- | --- |
| `choices` | 对象数组 | 当前用户全部可见集群的 `id`、`name`，供切换筛选使用。 |
| `clusters` | 对象数组 | 每项含 `clusterId`、`clusterName`、`wholeCluster`、`namespaces` 和 `resources`。只有整集群视图含 `connection`，取 `checking`、`connected` 或 `unavailable`。有未就绪节点时另含名称数组 `unreadyNodes`。 |
| `clusters[].resources[]` | 对象 | `kind` 为五类工作负载、Pod、Event，整集群视图另含 Node。`count` 为范围内的对象数，尚无完整快照时为 `null`。有数据时 Pod、Node 提供就绪数 `ready`，Event 提供 `type=Warning` 的事件对象数 `warnings`。 |
| `clusters[].resources[].state` | 字符串 | `syncing` 为等待首次同步，`current` 为已同步，`stale` 为暂用上次数据，`unavailable` 为数据不可用。存在快照时 `dataAt` 为该类型在可见范围内的最近观测时间，使用 RFC 3339 UTC。 |
| `events` | 对象数组 | 按当前授权及集群筛选后取最近 12 条，时间倒序。每项含 `clusterId`、事件 `uid`、关联对象 `kind` 和 `name`、可选 `namespace`、事件 `type`（`Normal`、`Warning` 或 `Other`）、`reason` 和 UTC 时间 `time`。 |

命名空间成员仅收到所授权空间的数量和可判定属于该空间的事件。保存在 `default` 的节点事件按集群权限展示。事件数统计当前保留的事件对象，每个对象只计一次。没有任何授权的账号查询全部范围时仍返回 200。

```json
{"choices":[],"clusters":[],"events":[]}
```

筛选编号格式错误返回 400。无有效会话返回 401。指定的集群不可见或不存在时均返回 404。平台读取授权存储失败返回 503。单个目标集群断连时仍返回 200，数据新鲜度由各资源的 `state` 和 `dataAt` 表达。

## 应用搜索与对象诊断

以下接口均为需要登录的同源 GET，按请求时的组授权裁剪结果。搜索参数在查询字符串中传递。

| 接口 | 参数 | 类型与要求 |
| --- | --- | --- |
| `GET /api/diagnostics/search` | `q`、`kind`、`namespace` | 可选字符串。`q` 按名称进行不区分大小写的子串匹配。`kind` 可限定 Deployment、StatefulSet、DaemonSet、Job 或 CronJob。 |
| 同上 | `clusterId`、`page`、`pageSize` | 可选正整数。省略集群时跨授权范围查询。页码从 1 开始，默认每页 20 条，最多 100 条。 |
| `GET /api/diagnostics/resource` | `clusterId`、`kind`、`name`、`uid` | 必填。正整数集群 ID，资源类型、名称和实例 UID 为字符串。诊断支持上述五类工作负载、Pod 和 Node。 |
| 同上 | `namespace` | 命名空间资源必须提供。Node 的命名空间为空，要求整集群授权。 |

搜索成功返回 200。`items` 每项含 `clusterId`、`clusterName`、`kind`、`namespace`、`name` 和 `uid`。同一范围内的结果先排序再分页，`total` 为分页前的可见总数，`page` 和 `pageSize` 回显当前分页。`issues` 列出可见范围内尚未同步或仅有旧数据的来源。

详情成功返回 200。除对象标识外，`instance` 取 `observed`、`replaced`、`missing` 或 `unconfirmed`，分别表示有该实例、同名新实例、已不在当前集合或尚无法确认。`status` 按类型提供状态和计数。`pods` 列出通过控制器 UID 关联的 Pod，`containers` 列出容器名、类型、当前状态及可用的退出码、就绪和重启次数。`events` 仅含属于指定实例的事件，`sources` 提供参考数据的同步状态和时间。对象重建时仍可核对旧实例的已保留事件。

参数错误返回 400，会话失效返回 401。指定集群或对象超出授权返回 404。已确认不存在且无保留事件的对象也返回 404。存储故障返回 503。

## 容器日志与 Secret

路径前缀为 `/api/inspection/clusters/{id}/namespaces/{namespace}`。`id` 是必填正整数，`namespace` 和 `name` 为必填 Kubernetes 名称。三个接口都校验当前成员可访问指定命名空间、集群身份与当前代客户端，响应采用 `no-store`。

| 方法与相对路径 | 参数 | 成功响应 |
| --- | --- | --- |
| `GET /pods/{name}/logs` | 必填查询字符串 `uid`、`container`。可选布尔查询参数 `previous`、`follow`，默认均为 `false`。上次运行日志不接受跟随模式。 | 200，`application/x-ndjson`。第一帧为 `{"type":"open"}`。`data` 帧的 `data` 字段是 Base64 日志字节。`end` 帧标明终止原因。 |
| `GET /secrets/{name}` | 无查询参数和请求体。 | 200，`{"keys":[...]}`，键名排序。 |
| `POST /secrets/{name}/reveal` | 同源及 CSRF 校验。JSON 必填字符串 `key` 和布尔值 `confirm`，明确选定单键时传 `true`。 | 200，`application/octet-stream`，正文为当前键的原始字节。空值为零字节。成功审计仅记录操作者、动作、集群编号、结果及时间。 |

日志每次最多请求末尾 500 行、256 KiB，最长 30 秒。流已开始时，`end.reason` 区分正常结束 `eof`、达到大小或时间限制 `size_limit` / `time_limit`、实例变化 `pod_changed`、授权或会话变化 `access_changed` / `session_expired` 以及连接中断 `disconnected`。

参数错误、无会话、目标凭据权限不足分别返回 400、401、403。不可见或缺少资源、容器或键返回 404。Pod 被替换、容器尚无上次运行等情况可返回 409。上游已无法提供上次日志时返回 410。超过并发读取上限返回 429。上游资源格式无效或超长返回 502，连接、身份复核或平台存储故障返回 503。单键读取还适用通用写请求的同源、CSRF 和媒体类型错误约定。

## 资源指标

`GET /api/inspection/metrics` 需要登录，无请求体。每个对象按 UID 区分实例，Pod 用量细分到容器。响应使用 `no-store`。

| 查询参数 | 类型 | 必填 | 用途 |
| --- | --- | --- | --- |
| `kind` | 字符串 | 否 | `Pod`（默认）查询容器，`Node` 查询已获整集群权限的节点。两类用量分别汇总。 |
| `clusterId` | 正整数 | 否 | 缩小可见集群范围。 |
| `targetClusterId`、`namespace` | 正整数、字符串 | 按目标 | 选择某集群内的命名空间或对象时指定目标集群。容器指定其命名空间，节点省略命名空间。 |
| `uid`、`container` | 字符串 | 按目标 | 精确选择容器时两者都提供。精确选择节点只提供 UID。 |

200 响应含 `asOf`、`kind`、`canViewNodes`、`liveSources`、`objects`、`cpu` 和 `memory`。可选对象带集群、命名空间、名称、UID、容器及当前是否仍在已同步集合中的 `live`。每种指标的 `current` 为当前有效点或 `null`，`points` 是最近 24 小时实际点。点的 `value` 使用 CPU 核或内存字节，`firstAt` 和 `at` 为贡献样本的起止来源时刻，`sources` 表示贡献数。`breakBefore` 提示与前一点之间存在缺口。单对象点可含采样窗口秒数 `windowSeconds` 和当时的分母 `capacity`。无法确认当前对象数量时 `liveSources` 为 `null`。

参数组合错误返回 400，会话失效返回 401，指定范围不可见、无权访问节点或找不到所选对象返回 404，存储故障返回 503。

## 站内告警

| 方法与路径 | 认证与参数 | 成功响应 |
| --- | --- | --- |
| `GET /api/alerts` | 需要有效会话。可选查询参数 `clusterId` 为正整数，`status` 可取 `all`（默认）、`active`、`unacknowledged`、`recovered`。`limit` 默认 20，范围 1～100。`offset` 为从 0 开始的偏移。 | 200，`items` 为当前页，`total` 为当前状态筛选后的可见总数。`counts` 提供 `active`、`unacknowledged`、`recovered` 三类数量，`choices` 为全部可见集群。 |
| `POST /api/alerts/{id}/ack` | 已登录、同源及 CSRF 校验，路径 `id` 为告警实例正整数编号，JSON 请求体 `{}`。 | 204。重复确认同一实例仍成功。确认时间按成员单独保存，活动告警持续到恢复。 |

`items` 含实例编号、集群、对象标识和容器、`source`（`metric` 或 `condition`）、`rule`、`summary`、`status`、开始、触发、最近观察、恢复及个人确认时间。`observationInterrupted` 表示活动告警缺少新观测。`evidence` 为该实例关联的事件摘要。告警确认与恢复时间分别用 `acknowledgedAt`、`recoveredAt` 表达，缺少时省略字段。

编号、分页或筛选错误返回 400。会话失效返回 401。指定的集群或告警不可见时返回 404。存储故障返回 503。确认还适用同源、CSRF 和 JSON 媒体类型错误约定。

## 发布计划与批次受理

`POST /api/releases/preview` 和 `POST /api/releases` 使用相同 JSON 请求。均需有效会话、同源及 CSRF 校验。一个批次最多展开为 512 个目标资源项。

| 参数 | 类型 | 必填 | 含义 |
| --- | --- | --- | --- |
| `requestId` | 字符串 | 是 | 1～128 位英文字母、数字、点、下划线或连字符。预览与提交使用同一值。 |
| `targets` | 对象数组 | 发布清单时 | 每个 `{clusterId,namespace}` 表示一个目标和默认命名空间。集群编号为正整数，省略命名空间时取 `default`。 |
| `documents` | 对象数组 | 提交清单时 | `yaml` 是单个或多个 YAML 文档的文本，也接受 JSON。`form:true` 使用表单局部更新语义。`createOnly:true` 对具名清单仅允许新建，重发自动生成名称的历史项时沿用此约束。可选 `clusterIds` 将该文档限制到所选目标的子集。 |
| `choices` | 对象数组 | 有冲突时 | `{clusterId,ordinal,namespace}`。`ordinal` 按全部文档的输入顺序从 0 计。`namespace` 须为该集群的默认值或该项的显式值。 |
| `rollbacks` | 对象数组 | 提交回滚时 | 每项含 `clusterId`、`namespace`、`name`、`uid`、`resourceVersion` 和字符串 `revision`。同批可为每个目标选不同修订。单独回滚时可省略 `targets`。 |

```json
{
  "requestId": "orders-config-01",
  "targets": [{"clusterId": 3, "namespace": "orders"}],
  "documents": [{"yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: orders-config\ndata:\n  mode: test"}]
}
```

- **预览返回 200。** `items` 逐项列出 `clusterId`、`ordinal`、`kind`、`name`、`namespace`、`defaultNamespace`、`explicitNamespace`、`conflict`、`issue`、`allowed` 和 `action`。`action` 可为 `create`、`update`、`rollback` 或 `unknown`。冲突及越权项的动作留空。Ingress 缺少可识别的目标 Service 时提供原因。
- **受理返回 202。** `{id,skipped}` 中 `id` 是已经持久化的批次编号。`skipped` 仅回显发起人输入中无权发布的目标、资源序号、类型、名称、命名空间及原因。其余项由后台独立处理。同一账号重复提交同标识、同内容返回原批次。
- 终态批次的历史过期后，后台删除目标、条目和历史清单，留下提交标识、内容摘要与原批次编号供防重。迟到的相同请求返回原 `id` 和空 `skipped`，查看已过期的批次返回 404。
- 格式、资源类型、目标、作用域选择或批次大小无效返回 400。存在未解决的命名空间冲突或幂等标识已用于其他内容时返回 409。存储错误返回 503。集群在受理后拒绝某一项时，原因写入该项回执。

## 发布历史、结果与修订

下列读取均需有效会话。共享批次的条目和计数按当前组授权计算。完全不可见、找不到的批次均返回 404。

| 方法与路径 | 参数 | 成功响应 |
| --- | --- | --- |
| `GET /api/releases` | 可选查询 `limit` 为 1～100，默认 30。`before` 为上一页返回的正整数游标。 | 200，`batches` 按编号倒序，每条含 `id`、`createdAt`、`total`、`submitted`、`failed`、`pending`。`nextBefore` 为 0 时已到末页。 |
| `GET /api/releases/{id}` | 必填正整数路径参数 `id`。 | 200，批次摘要和 `items`。各项含 `id`、`clusterId`、`clusterName`、`ordinal`、`kind`、`name`、`namespace`、`mode`、`status`、`reason`、`uid`、`manifest`、`progress`。 |
| `GET /api/releases/revisions` | 必填查询 `clusterId`（正整数）、`namespace`、`name`、`uid`（字符串）。 | 200，`{uid,resourceVersion,revisions}`。选项只取受该实例控制的 ReplicaSet，元素含字符串 `revision` 和 `image`。 |

`status` 的值为 `pending`、`sending`、`submitted`、`failed`、`denied` 或 `uncertain`。`failed` 计数包含拒绝项，`pending` 计数包含待核实项。`progress` 是当前工作负载或 PVC 状态，`submitted` 记录 API 已接受变更。请求已发送但证据不足时保留 `uncertain`，后续只读核对。`manifest` 是历史投影，Secret 仅含资源标识、键名及遮盖值。重发走新的 `requestId`，Secret 需要重新提供值。

查询参数无效返回 400，会话失效返回 401。修订读取还可能返回 403（集群未授权读取）、404（不可见或对象已删除）、409（对象重建、删除中）、502（集群响应缺少身份数据）、503（连接或存储不可用）。

## 退出与停用

| 方法与路径 | 参数及权限 | 成功与业务错误 |
| --- | --- | --- |
| `POST /api/auth/logout` | 当前登录会话、CSRF 令牌及空 JSON 对象 `{}`。 | 204，无响应体，服务端撤销该会话并清除浏览器 Cookie。已通过来源及 CSRF 校验的匿名请求返回 401。 |
| `POST /api/accounts/{id}/disable` | 当前管理员会话、CSRF 令牌及 `{}`。必填路径参数 `id` 是目标账号的正整数 ID。 | 204，无响应体，目标账号的所有会话同时失效。无有效登录返回 401，非管理员返回 403，ID 格式错误返回 400，目标不存在返回 404，尝试停用最后一位启用的管理员返回 409。 |
