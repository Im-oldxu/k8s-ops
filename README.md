# KubeAtlas · Kubernetes Ops 管理平台

KubeAtlas 是面向个人开发者和小型团队的 Kubernetes 图形化资源控制台。选择集群和命名空间，即可浏览对象、排查 Pod 故障、更新工作负载或回滚 Deployment。

## 当前功能

- 登录后默认打开 Pods。左侧按工作负载、网络、配置、存储、集群资源分组。表格支持切换命名空间、搜索、筛选状态和排序。从对象详情可以查看 Pod 的容器、事件和日志，或带着当前目标进入工作负载更新与 Deployment 回滚。
- 「巡检总览」显示授权范围内的五类工作负载、Pod 就绪数、警告和最近事件。顶部支持按应用名跨集群搜索，整集群负责人还能看到节点和连接状态。
- 巡检总览展示来自 Metrics API 的节点与容器用量和最近 24 小时的实测趋势。站内新提醒可在其他页面收到，告警中心支持查看关联事件、个人确认及恢复记录。
- 「Secret 查看」按集群、命名空间和名称定位对象。默认展示键名，点击单个键时从目标集群读取当前值。
- 可在 14 类资源各自的页面打开创建弹框，沿用当前集群和命名空间，填写详细配置并实时查看 YAML。创建后回到原列表。「发布应用」支持跨集群发布、组合 Service 和 Ingress、镜像更新和多文档 YAML。
- 发布结果按集群列出每项的提交回执、工作负载进度或 PVC 绑定状态。成员可在当前权限范围内查看同事的发布记录、勾选失败项重发，也可从 Deployment 详情或共享批次中选定修订回滚。
- 浏览器通过同一个 HTTPS 入口打开 React 页面、查询平台状态和刷新结果。
- 首次启动时由部署人员使用一次性令牌创建管理员。已有账号可使用本地密码登录，查看当前身份和退出登录。
- 管理员可创建账号与用户组、维护成员，并按组授予整集群或指定命名空间的查看与发布权。成员在「我的账号」查看各组授权合并后的范围。
- 整集群负责人可在「用户组授权」为已有组分配或收回本集群的命名空间。组的全部授权都限于本集群命名空间时，负责人可按已有账号名添加或移除成员。
- 管理员可用 HTTPS API 地址、令牌和 CA 手工接入集群，也可上传或粘贴 kubeconfig，勾选多个上下文。每项独立验证，失败项可单独修正和重试。支持令牌及内嵌客户端证书认证、连接复验和凭据轮换。
- 页面显示 SQLite 连接状态和本实例首次初始化的 UTC 时间。重启程序并使用相同数据目录后，该时间保持一致。

## 项目截图

下图来自本机 HTTPS 平台实际连接隔离 Kubernetes API Server 的浏览器页面。表中包含本次创建的 8 个 Service 和 API Server 自带的 `default/kubernetes` 服务。

![Services 资源表显示对象名称、命名空间、类型、Cluster IP 与端口](docs/screenshots/resource-console-live.png)

下图是在本机 HTTPS 平台的 Deployments 列表中打开的创建弹框。可直接填写 Deployment 参数，同时核对将要提交的 YAML。

![Deployments 列表上的单资源创建弹框和实时 YAML](docs/screenshots/resource-create-live.png)

双击根目录的 `index.html` 可以使用同一套前端浏览示例 Pods、切换集群与命名空间、填写创建表单和查看模拟发布回执。演示批次保存在当前页面内存中。[打开交互预览](index.html) · [Pods 首页](docs/screenshots/resource-console.png) · [异常 Pod 与上一次日志](docs/screenshots/resource-console-detail.png)

## 快速开始

Linux 管理主机可用单个 OCI 容器运行平台，将数据卷持久化并只读挂载证书和主密钥。安装、升级、备份与恢复命令见[部署与运维手册](deploy/README.md)。

源码构建使用 Go 1.27 系列、Node.js 24 LTS 和 npm。在项目根目录运行以下命令。

```shell
npm --prefix web ci
npm --prefix web run build
go run . -dev-tls
```

在本机浏览器打开 `https://127.0.0.1:8443/`。开发模式使用临时自签证书。首次启动会在当前工作目录的 `.local/` 下准备主密钥和初始化令牌。

在项目根目录另开一个 PowerShell 窗口，运行 `notepad ".\.local\bootstrap.token"`。把记事本中的一行文本复制到「初始化令牌」，设置管理员账号和 12～128 个字符的密码。之后用账号密码登录。从左侧菜单进入「平台状态」可查看 SQLite 状态和初始化时间。窄屏下点击左上角菜单按钮展开导航。

## 文档入口

- 使用指定证书、固定数据目录和运行检查见[运行说明](deploy/README.md)。
- 集群管理网段、接入凭据及排障读取所需权限见[手工接入集群](deploy/README.md#手工接入集群)和[日志、Secret 和用量检查](deploy/README.md#日志secret-和用量检查)。
- 首期范围、技术选型和实施状态见[产品需求](docs/PRODUCT.md)、[技术架构](docs/ARCHITECTURE.md)及[开发任务](docs/TASKS.md)。
- 身份、授权、集群登记、巡检、发布和回滚接口见 [HTTP API 契约](API-CONTRACT.md)。

## 技术栈

React、TypeScript、Vite、Go、Kubernetes client-go、SQLite WAL。
