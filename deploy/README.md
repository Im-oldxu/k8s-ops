# KubeAtlas 部署与运维

## 快速开始

**准备。** 管理主机使用 Linux、本机 Docker Engine、Compose 和支持文件锁、SQLite WAL 的本地文件系统。以下命令在项目根目录用 Bash 执行，使用 Python 3 读取交付的镜像信息。本次容器验收平台为 `linux/amd64`。首次安装使用一个空目录、独立的主密钥和一套覆盖访问域名的 PEM 证书。使用方已确认以实际源码包的 SHA-256 和运行平台的 OCI manifest digest 验收来源。

```bash
docker version
docker compose version
python3 --version
export COMPOSE_FILE="$PWD/deploy/compose.yaml"
export COMPOSE_PROJECT_NAME=kubeatlas
export KUBEATLAS_HOME=/srv/kubeatlas
```

**执行。** 使用本次交付的镜像归档时，直接在管理主机载入。成功后 Docker 会显示 `Loaded image: kubeatlas:src-…`。

```bash
BUILD_DIR="$PWD/test-results/resource-console/build"
docker image load --input "$BUILD_DIR/image.oci.tar"
```

需要自行从源码构建时，可用下方命令准备镜像。编译主机需安装 Buildx、Python 3.9+，并可使用 Node 24 构建镜像及锁定的 npm 依赖。新目录中的 `source.tar` 是实际传入 BuildKit 的源码，`source.json` 记录逐文件摘要。

```bash
docker buildx version
BUILD_DIR="$(mktemp -d)/candidate"
python3 deploy/build.py "$BUILD_DIR" --local-go
```

载入或构建完成后，从交付清单读取镜像名并核对平台和摘要。清单同时记录源码 SHA-256、镜像配置 ID 和 manifest digest。Git 提交仅在工作树干净且构建文件字节与该提交一致时登记。无 Git 的副本使用 `src-<源码 SHA-256>` 标签和空的 `gitCommit`。

```bash
export KUBEATLAS_IMAGE="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["image"])' "$BUILD_DIR/image.json")"
docker image inspect "$KUBEATLAS_IMAGE" --format '{{.Os}}/{{.Architecture}} {{.Id}}'
```

`--local-go` 在同一固定源码包上执行 Dockerfile 的前端构建和最终 OCI 运行层，本机使用 `go.mod` 声明的 Go 1.27.3 将程序交叉编译为 Linux amd64。此步要求已缓存 `go.sum` 对应的模块，可在有网络的编译主机提前执行 `go mod download`。编译时关闭 Go 模块代理，同时执行 `go mod verify`。Windows 编译主机使用 WSL 的 Docker 时可执行 `python deploy/build.py 新的产物目录 --local-go --docker-wsl rockylinux9.6`。省略 `--local-go` 则使用 Dockerfile 的 `golang:1.27.3-bookworm` 编译阶段。两种路径及具体实测状态见本页的来源验收记录。

跨主机交付可用 `docker image save -o kubeatlas-image.tar "$KUBEATLAS_IMAGE"` 导出，并在目标主机执行 `docker image load -i kubeatlas-image.tar`。同交付方核对 `image.json` 后设置对应的 `KUBEATLAS_IMAGE`。保存该文件、已上线镜像与旧镜像。使用已核验的仓库镜像时可指定完整的 `仓库@sha256:摘要` 并先拉取到本机。

以下为首次安装命令。`CERT_CHAIN`、`TLS_PRIVATE_KEY` 分别替换为现有证书链和配套私钥。容器以 UID/GID `65532:65532` 运行，主密钥、TLS 材料和初始化令牌在服务内只读。首次运行 `-init-secrets` 后立即将 `master.key` 单独备份到受控位置。

```bash
set -eu
read -r -p 'TLS 证书链绝对路径：' CERT_CHAIN
read -r -p 'TLS 私钥绝对路径：' TLS_PRIVATE_KEY
test -f "$CERT_CHAIN" && test -f "$TLS_PRIVATE_KEY"
test ! -e "$KUBEATLAS_HOME"
sudo install -d -m 0700 -o 65532 -g 65532 "$KUBEATLAS_HOME" "$KUBEATLAS_HOME"/{data,private,backups,restores}
sudo install -m 0444 -o 65532 -g 65532 "$CERT_CHAIN" "$KUBEATLAS_HOME/private/tls.crt"
sudo install -m 0400 -o 65532 -g 65532 "$TLS_PRIVATE_KEY" "$KUBEATLAS_HOME/private/tls.key"
docker run --rm --network none --read-only \
  --mount "type=bind,src=$KUBEATLAS_HOME/private,dst=/private" "$KUBEATLAS_IMAGE" -init-secrets /private
docker compose up -d --no-deps app
```

**确认。** 默认监听主机回环 `127.0.0.1:8443`。使用受信任的 HTTPS 主机名，在首次界面输入 `private/bootstrap.token` 的内容并设置管理员密码。保存 `COMPOSE_FILE`、项目名、部署目录、镜像、地址及后续自定义参数，以便在同一配置下执行维护。

### 来源验收记录

2026 年 12 月 11 日的资源控制台 `linux/amd64` 镜像以 Pods 为首页，包含按类型浏览对象的只读接口。构建产物位于 `test-results/resource-console/build/`，源码来自无 Git 元数据的工作副本。

| 对象 | 实际摘要 |
| --- | --- |
| `source.tar` 和从当前文件重新生成的 104 个构建输入 | `1f15fab583c0aba1397a5163f82a215d01b4bb36fb800d43bc0f5a735acd6ead` |
| `image.oci.tar` 内的 OCI manifest | `sha256:41145f7d88ab79a776f21cdd24e794c51441cd8200d70b83abfdb81be05ba774` |
| 镜像内 `/kubeatlas` 程序的 SHA-256 | `795a5075ef7acfd31c69c54261665a1539a6a6d76a142dbe78bc610e3ceff208` |
| 镜像配置 | `sha256:2eae61c1b2747be0a0156f77ae5d66a37e8801a2db9c1ee714befdc152da75c7` |

**复验。** 在项目根目录执行以下命令。源码摘要只覆盖 `source.json` 列出的实际构建输入。OCI 归档中的运行层只含 `/kubeatlas`。

```bash
BUILD=test-results/resource-console/build
SOURCE=1f15fab583c0aba1397a5163f82a215d01b4bb36fb800d43bc0f5a735acd6ead
MANIFEST=41145f7d88ab79a776f21cdd24e794c51441cd8200d70b83abfdb81be05ba774
printf '%s  %s\n' "$SOURCE" "$BUILD/source.tar" | sha256sum --check
test "$(python3 deploy/build.py "$(mktemp -d)/inputs" --context-only)" = "$SOURCE"
test "$(tar -xOf "$BUILD/image.oci.tar" "blobs/sha256/$MANIFEST" | sha256sum | cut -d ' ' -f 1)" = "$MANIFEST"
export KUBEATLAS_IMAGE="kubeatlas:src-$SOURCE"
docker image inspect "$KUBEATLAS_IMAGE" --format '{{.Os}}/{{.Architecture}} {{.Id}}'
```

`build/image.json` 和 `build/buildkit.json` 记录资源控制台镜像的构建来源。使用上一版镜像升级到本版的容器验收记录在 `test-results/resource-console/container.json`。

上一版镜像和验收证据位于 `test-results/dlv-20261211/`。其中 `final-build/` 保存升级起点，`final-container.json` 保存当次恢复验收，`maintenance-tests.jsonl` 记录 Windows Go 离线测试，包括已提交 WAL、v5→v6 迁移和同号缺列检测。

实测构建使用 `deploy/build.py --local-go`、Dockerfile 前端构建、已校验的本机 Go 1.27.3 模块和 Dockerfile 最终 OCI 运行层。默认全容器编译路径在下载 `golang:1.27.3-bookworm` 层时遭遇 registry 连接重置，完整多阶段构建仍待网络可用时复验。

## 日常更新

**准备。** 把候选镜像导入本机，核对交付摘要并保留原镜像。维护人员需要访问 Docker、读取挂载路径和 HTTPS 状态端点。隔离外部写入口，等待进行中的发布完成。`KUBEATLAS_URL` 指向当前实例的 HTTPS 入口；内部 CA 签发时设置 `KUBEATLAS_CA` 指向主机上的 CA PEM。受系统信任时可省略 CA 变量。

```bash
export KUBEATLAS_URL=https://localhost:8443
read -r -p '已验证的候选镜像引用：' NEW_IMAGE
docker image inspect "$NEW_IMAGE" --format '{{.Id}}'
python3 deploy/upgrade.py "$NEW_IMAGE"
```

**执行与确认。** 工具先检查原实例的真实挂载、候选镜像和 TLS 就绪状态，再停止服务。原镜像执行离线备份，候选镜像在独立副本上演练迁移。检查通过后，候选程序打开原数据卷；工具核对实际运行镜像 ID 和升级前后的实例初始化时间。保存输出的备份与演练位置，执行运行检查后恢复入口，并将 `KUBEATLAS_IMAGE` 改为本次成功的镜像。存在待派发、发送中或仍在调度的未决项时，升级停在备份阶段。先在原版本核对任务或完成恢复决策。

## 运行检查

**准备。** 使用安装时的环境变量、签发方的信任链和已知有效账号。

```bash
docker compose ps app
docker inspect --format '{{.Image}} {{.State.Status}}' "$(docker compose ps -q app)"
curl --fail --show-error --silent "${KUBEATLAS_URL:-https://localhost:8443}/api/status"
```

**确认。** 内部 CA 可向 curl 添加 `--cacert "$KUBEATLAS_CA"`。响应中的 `initializedAt` 应与变更前一致。打开首页、登录并检查自己的组与可见集群。重启验收可在维护窗口执行 `docker compose restart app`，再用原账号登录并核对初始化时间。恢复切换还需要确认旧浏览器会话要求重新登录。

## 数据备份

**准备。** 确认独立主密钥可读、备份父目录可写且空间足够。隔离入口、暂停外部调用与调度器、等待在途请求结束，再执行 `docker compose stop app`。确认 `docker compose ps -a app` 显示进程正常退出。旧程序或第三方 SQLite 工具需要由运维人员确认已全部停机。

**执行。** 默认备份命令使用已配置的数据目录和独立密钥。

```bash
docker compose run --rm --no-deps backup
```

**确认。** `backup_verified` 表示 `KUBEATLAS_HOME/backups/backup-*/` 已生成 `snapshot.sqlite` 和带 HMAC 的 `backup.json`。输出包含文件 SHA-256、数据库模式、密钥版本、实例时间、账号组授权摘要、加密凭据与清单数量、未决批次数及 `pending/sending/uncertain` 数量。备份从 SQLite 一致性视图读取已提交的 WAL 数据，验证数据库完整性、外键和全部密文认证。密钥本身、TLS 文件和 Kubernetes 对象需分别管理。备份命令只持有离线运行锁，不管理服务生命周期。若本次只做备份，执行 `docker compose start app`，通过运行检查后再恢复入口。

## 数据恢复

**准备。** 使用原主密钥、受信任的备份目录和兼容的候选镜像。`recovery` 容器禁用网络，只挂载只读备份、只读主密钥和独立的恢复目录。可以在原服务之外先执行演练。提供备份输出的容器内路径。

```bash
read -r -p '备份输出的 /backups/backup-… 路径：' BACKUP
docker compose run --rm --no-deps recovery maintenance restore -from "$BACKUP"
```

**确认。** `isolated_review_required` 表示已完成密钥、SHA-256、HMAC、SQLite 完整性、外键及候选程序模式迁移检查。新目录 `KUBEATLAS_HOME/restores/restore-*/` 内的 `isolated.sqlite` 可以离线复核。维护进程不启动 HTTP 或后台任务，正常服务入口拒绝打开待复核目录。每次恢复使用新目录，失败时原数据与备份均保留。

| 核对对象 | 隔离副本中的结果 |
| --- | --- |
| 身份与授权 | 保留账号、组、成员、撤销记录、集群 UID 与授权范围；复核前后统计及逐行摘要。旧会话全部撤销。 |
| 集群凭据 | 用原主密钥逐条验证 AES-GCM 并检查已接入集群具有凭据。核对原始密文摘要，保留凭据版本和同一集群身份。 |
| 发布与回滚 | 保留批次、脱敏历史、操作标记及仍在有效期内的加密清单。备份中的 `pending`、`sending`、`uncertain` 均记为 `uncertain`。隔离期间所有 `next_check_ns` 清空。 |
| 过期与恢复调度 | 恢复和批准时按原 TTL 清理已过期的临时清单。批准只为仍有有效清单的 `uncertain` 项安排只读核对。缺少有效清单的记录供人工核实。 |

**复核与切换。** 将输出的目录、`record.databaseSHA256` 和授权摘要与预期实例核对，检查备份时间之后的账号停用、撤权、集群凭据轮换以及各项远端结果。已轮换的凭据以目标集群当前有效版本为准。仅在已确认维护授权、停止原服务、隔离外部入口并选定目标后执行以下命令。`approve-restore` 会在隔离目录下新建 `approved/` 可切换数据目录；已存在的目标会被拒绝。

```bash
set -eu
read -r -p '已复核的 /restores/restore-… 路径：' REVIEW
read -r -p '隔离数据库的完整 SHA-256：' REVIEW_SHA
docker compose stop app
docker compose run --rm --no-deps recovery maintenance approve-restore \
  -data-dir "$REVIEW" -review-sha256 "$REVIEW_SHA"
export KUBEATLAS_DATA="$KUBEATLAS_HOME$REVIEW/approved"
docker compose up -d --no-deps app
```

`approved_offline` 只表示数据已就绪。服务切换由最后一条命令执行。保留原 `KUBEATLAS_DATA`、原镜像和原卷，核验旧会话失效、重新登录、组授权、目标集群和发布历史。重新联通目标后，worker 以当前权限和原操作标记核实已恢复的未决项。证据不足时维持「结果待核实」。确认需再次发布时由成员显式创建新批次。切换及以上核验通过后恢复入口。

## 高级运维

- `KUBEATLAS_BIND`、`KUBEATLAS_PORT` 控制主机入口；`KUBEATLAS_DATA` 可指定单独的本机绝对路径。各维护命令沿用同一 Compose 项目、挂载及密钥。SELinux 环境需为专用挂载路径配置容器可访问的文件标签。
- `KUBEATLAS_CLUSTER_CIDRS` 配置允许访问的集群网段。`KUBEATLAS_AUDIT_RETENTION` 只控制审计；`KUBEATLAS_RELEASE_RETENTION` 对应 `-release-retention`，独立控制已结束批次保留期。两者默认 `0`，持续保留。
- 已停机的旧二进制没有 `.kubeatlas-owner.lock` 时，先确认所有旧进程、计划任务与外部写入方已退出，再运行 `docker compose run --rm --no-deps backup maintenance backup -data-dir /data -out /backups -legacy-offline`。运行锁由系统在进程退出时释放，保留锁文件便于后续进程锁定同一对象。
- 程序回退可把已保留的旧镜像作为候选，使用日常更新命令演练当前数据库模式。旧程序拒绝较新模式时，改用变更前的备份、匹配密钥和兼容镜像执行隔离恢复。需要恢复数据时单独确认备份点后的授权和集群变更。
- 更新失败时先运行 `docker compose ps -a app` 和 `docker compose logs --tail=50 app`。候选程序打开原卷之前，仍可在隔离入口下用 `docker start 原容器ID` 恢复原程序。候选已经打开原卷时先核实模式及迁移状态。备份校验失败时核对独立密钥、已签名清单与原备份介质；选择另一份已核验的备份重试。

### 离线抽查授权和发布记录

在主机以能读取恢复目录的账号执行。示例只读打开 SQLite，列出授权范围和未决发布标记。

```bash
python3 - "$KUBEATLAS_HOME$REVIEW/isolated.sqlite" <<'PY'
import pathlib, sqlite3, sys
uri = pathlib.Path(sys.argv[1]).resolve().as_uri() + "?mode=ro&immutable=1"
with sqlite3.connect(uri, uri=True) as db:
    for row in db.execute("SELECT group_id,cluster_id,namespace,active FROM group_scopes ORDER BY id"):
        print("scope", *row)
    for row in db.execute("SELECT batch_id,id,cluster_id,namespace,kind,name,marker FROM release_items WHERE status='uncertain' ORDER BY id"):
        print("review", *row)
PY
```

### 脚本索引

| 用途 | 项目根目录命令 |
| --- | --- |
| 构建并记录源码与镜像身份 | `python3 deploy/build.py 新的产物目录` |
| 升级与隔离迁移演练 | `python3 deploy/upgrade.py 已导入的新镜像` |
| 一次性容器验收，使用随机项目、临时数据和回环端口；测试主机需具备 `openssl` 及本地 `node:24-bookworm-slim` 夹具镜像 | `sudo python3 deploy/test_container.py 本次初始镜像 本次候选镜像 新的证据JSON路径` |

备份、恢复、批准由镜像内同一 Go 程序执行。独立程序也可使用 `kubeatlas maintenance backup|restore|approve-restore -help` 查看对应参数。

## 使用现有证书运行独立程序

**准备。** 以下 PowerShell 命令在项目根目录执行。需要 Go 1.27 系列、Node.js 24 LTS、npm、一套覆盖访问主机名的 PEM 证书链及私钥，以及一个可写的本机数据目录。另准备一个仅部署人员和服务账号可访问的私密目录，用于独立保存主密钥与首次初始化令牌。部署环境向服务只读提供这两个文件。示例中的证书和私密目录路径按本机实际位置替换。

**执行。**

```powershell
npm --prefix web ci
npm --prefix web run build
go build -o bin/kubeatlas.exe .
.\bin\kubeatlas.exe -init-secrets C:\KubeAtlas-private
.\bin\kubeatlas.exe -listen 127.0.0.1:8443 -data-dir .\data -tls-cert C:\certs\localhost.pem -tls-key C:\certs\localhost.key -master-key-file C:\KubeAtlas-private\master.key -bootstrap-token-file C:\KubeAtlas-private\bootstrap.token
```

**确认。** 用信任签发方的浏览器访问 `https://localhost:8443/`。在另一个 PowerShell 窗口运行 `notepad "C:\KubeAtlas-private\bootstrap.token"`，把文件里的整行文本复制到「初始化令牌」，设置账号和 12～128 个字符的密码。创建成功后进入「巡检总览」，可从「我的账号」查看身份和授权。之后用账号密码登录。

`-init-secrets` 只生成缺少的文件，文件内容不会打印到日志。单独备份 `master.key` 并为服务保留读权限。服务会在启动时验证主密钥与数据库的绑定。初始化完成后，即使再次提供原初始化令牌，数据库也只接受正常登录。此后启动可省略 `-bootstrap-token-file`。

### Windows 初始化令牌的读取权限

用自己的 Windows 账号运行 `-init-secrets` 即可直接读取生成的令牌。如果由服务账号代为生成，可指定一个已由初始化人员拥有、服务账号可写的私密目录，程序会额外授予该个人账号新令牌的只读权限。使用 `-dev-tls` 自动生成 `.local\bootstrap.token` 时，以启动工作目录的个人所有者为准。

旧实例遇到「拒绝访问」时，可由文件所有者在项目根目录运行以下命令，仅为指定账号补上读取权。独立部署请将文件路径换成实际令牌路径。完成后由该账号使用记事本打开原文件，继续初始化。

```powershell
$reader = Read-Host '输入负责初始化的 Windows 账号（计算机名\用户名或域\用户名）'
icacls.exe ".\.local\bootstrap.token" /grant "${reader}:(R)"
```

## 手工接入集群

**准备。** 使用平台管理员账号，准备 API Server 的 HTTPS 地址、与主机名匹配的 CA 证书及 Bearer 令牌。从管理主机到 API Server 的地址必须可达。令牌需要能创建 `authentication.k8s.io/v1` 的 `selfsubjectreviews`、读取 `/version` 和 `kube-system` Namespace，以及在集群范围 `list` 核心 API 的 `namespaces`、`nodes`、`pods`。接入检查只取每类资源一页元数据，最多一个对象。

默认允许管理网络 `10.0.0.0/8`、`172.16.0.0/12`、`192.168.0.0/16`、`fc00::/7`。其他网络在启动时以 `-cluster-cidrs` 指定，多个 CIDR 用逗号分隔，自定义值替代默认列表。例如，本机测试 API 只监听回环时，可在原启动命令末尾添加 `-cluster-cidrs "127.0.0.1/32"`。API Server 使用域名时，其解析地址也须属于允许的网段。

**执行。** 在「集群管理」选择「接入集群」，填写名称、HTTPS 地址、令牌及 PEM 格式的 CA。指标能力由平台单独验证。目标集群需提供 `metrics.k8s.io/v1` 或 `v1beta1`，并允许凭据创建 `selfsubjectaccessreviews` 及在集群范围 `list` 节点和 Pod 的指标，列表才会显示相应指标版本。

**确认。** 核心验证通过后，列表显示「已连接」、Kubernetes 版本和最近验证时间。失败项可从原行修正并重试。「验证连接」使用已保存的凭据。「轮换凭据」可重新提供令牌或客户端证书与私钥，并填写 CA。新凭据经验证属于同一集群后生效。指标暂不可用时，列表单独标出原因。

### 巡检采集权限与运行检查

**准备。** 为平台接入凭据授予下表中的集群范围只读权限，保留对 `kube-system` Namespace 的 `get` 权限。后台按集群共享采集，平台账号能看到的范围由自己的组授权决定。

| Kubernetes API 组 | 资源 | 动词 |
| --- | --- | --- |
| 核心 API `v1` | `nodes`、`pods`、`events` | `list`、`watch` |
| `apps/v1` | `deployments`、`statefulsets`、`daemonsets`、`replicasets` | `list`、`watch`。通过 ReplicaSet 定位 Deployment 实际控制的 Pod。 |
| `batch/v1` | `jobs`、`cronjobs` | `list`、`watch` |

资源工作区按当前选择的类型额外使用 Kubernetes `list`。需要浏览网络、配置或存储时，给接入身份授予实际需要的 `services`、`configmaps`、`persistentvolumeclaims`、`persistentvolumes`、`ingresses`、`ingressclasses`、`networkpolicies` 或 `storageclasses` 列表权限。页面选择整集群的命名空间时可使用 `list namespaces`。Secret 继续按名称使用 `get`。平台组授权仍限制每个成员可见的集群与空间。

**执行。** 在「账号与用户组」给目标成员所在的组授予整集群或指定命名空间。以该成员身份打开「巡检总览」，选择集群并展开「资源明细」。

**确认。** 首次同步成功后，每种资源显示数量、状态及数据时间，已同步的空集合显示 `0`。只有整集群负责人能看到节点和连接状态。某类资源一直显示「数据不可用」时，检查接入凭据对该 API 组和资源的 `list`、`watch` 权限。「上次数据」旁的时间可用来判断断线前的观测结果。浏览器中的刷新按钮重新读取平台缓存。

### 日志、Secret 和用量检查

**准备。** 除上表外，读取容器日志需要目标命名空间内核心 API 的 `get pods` 和 `get pods/log`。查看已知名称的 Secret 需要该命名空间的 `get secrets`。可按团队实际使用的命名空间授予接入身份这些权限。用量采集需要 Metrics API 提供节点和 Pod 的读权限，集群管理页会显示已验证的指标版本。

**执行。** 以已获授权的成员身份在首页搜索一个工作负载，进入 Pod 详情，选中容器并切换当前或上一次运行日志。通过侧栏「Secret 查看」选择授权范围并输入名称，点选要查看的键。在首页检查 CPU、内存及各自的来源时间，并从站内提醒进入告警中心。

**确认。** 首个有效指标样本到达后才有用量，满 24 小时前显示实际已积累的区间。集群暂时缺样时曲线保留缺口。只有存在上一次运行且集群仍保有日志时，才能读取该次输出。授权收回后，成员的后续读取和正在打开的日志流均重新校验范围。

## 从 kubeconfig 接入多个集群

**准备。** 使用平台管理员账号，准备一份最多 1 MiB 的 kubeconfig。目标集群的网络、TLS 和 Kubernetes 权限要求见[手工接入集群](#手工接入集群)。每个上下文需要内嵌 CA，并提供令牌或成对的内嵌客户端证书与私钥。

**执行。** 在「集群管理」选择「导入 kubeconfig」，上传文件或粘贴内容。预览会列出上下文、目标 HTTPS 地址、认证方式和需要补充的资料。勾选所需项后开始导入。

**确认。** 查看每个选中项的回执。已连接项可立即用于组授权。待接入项保留原因，从对应记录选择「修正并重试」即可补充该项的地址和凭据。已登记的相同 API 地址可从集群列表打开。导入期间离开页面后，可返回列表核对已经保存的结果。

## 审计与发布历史保留

**准备。** 使用方已确认持续保留审计与发布历史。

**执行。** 保持 `-audit-retention 0` 和 `-release-retention 0`，Compose 的两个对应变量默认均为 `0`。临时执行清单仍按自身 TTL 清理。

**确认。** 在受控环境中，以只读方式打开平台 SQLite 数据库，查看 `audit_events` 的 `actor_id`、`target_id`、`action`、`outcome` 和 `occurred_at_ns`。时间为 Unix 纳秒，身份尚未确定时编号为 0。账号 ID 可与 `accounts.id` 对照。成功的身份变更与相应审计在同一事务提交。

## 持久化与运行检查

**准备。** 确认实际使用的 `-data-dir`。相对路径以启动程序时的工作目录为准，默认是 `data`。SQLite 数据库名为 `kubeatlas.db`，WAL 相关文件也保存在该目录。

**执行。** 在「平台状态」刷新并记下初始化时间。按 `Ctrl+C` 停止服务，用同一数据目录重新启动，再次刷新。

**确认。** 初始化时间应与停机前完全一致。若程序启动失败，终端会指出证书、监听、数据目录或数据库模式错误。若运行中的数据库读取失败，状态接口返回 503，页面提供重试入口。[HTTP API 契约](../API-CONTRACT.md)
