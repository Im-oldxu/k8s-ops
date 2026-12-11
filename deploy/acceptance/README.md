# DLV-04 / DLV-05 验证工具

## 五个并发成员的容量测量

在管理主机上运行。准备当前平台二进制、`kubectl`、Python 3.9 及以上、`requests`、`psutil`、`cryptography`。Python 的 SQLite 需支持 `STRICT` 表（3.37 及以上）。旧版系统可在虚拟环境安装 `pysqlite3-binary`。容器模式需本机 Docker、cgroup v2、可读的容器进程与本地 Docker 卷。

为每个已确认的非生产集群显式提供一份 kubeconfig。使用内嵌 CA 及令牌或内嵌客户端证书和私钥。若同一文件有多个上下文，可额外填写 `context`。接入身份需要能读取命名空间、节点、Pod、巡检资源、Metrics API、聚合 APIService 及其后端 Service 和 Pod。`businessNamespaces` 只列本次计数的业务空间。搜索词应对应这些空间内已有的工作负载。

```json
{
  "clusters": [
    {"kubeconfig": "cluster-1/kubeconfig.json", "nonProduction": true, "businessNamespaces": ["dlv-capacity"]},
    {"kubeconfig": "cluster-2/kubeconfig.json", "nonProduction": true, "businessNamespaces": ["dlv-capacity"]},
    {"kubeconfig": "cluster-3/kubeconfig.json", "nonProduction": true, "businessNamespaces": ["dlv-capacity"]}
  ]
}
```

在项目根目录执行，下面命令使用 Linux 本地的已缓存镜像。将参数换成实际文件，输出目录须尚不存在。

```sh
python3 -B deploy/acceptance/capacity.py \
  --inventory .artifacts/lab/inventory.json --binary .artifacts/lab/kubeatlas \
  --docker-image debian:bookworm-slim --query orders-api \
  --seconds 120 --out .artifacts/lab/capacity-run-01
```

去掉 `--docker-image` 可测 Windows 或 Linux 原生平台进程。脚本创建独立的 HTTPS 平台、SQLite、组授权及五个成员，会话 Cookie 分开保存。容器模式从内核读取 2 核和 4 GiB 配额，SQLite 放在本次容器的独立本地匿名卷。退出会关闭本次平台，清理凭据和临时数据库。集群侧只执行接入认证检查与巡检读取。

封版镜像可将 `--docker-image` 指定为已加载的镜像摘要并加 `--packaged`，直接以镜像原用户启动 `/kubeatlas`，用 `/proc/PID/exe` 与 `--binary` 比对 SHA-256。`--wait-ready 1200` 可在开始前等待 20 分钟。测量期间每 15 秒重新读取拓扑，报告保存每轮实际返回的结果。

| 观测 | 口径与证据 |
| --- | --- |
| 并发与搜索 | 用五个真实账号登录，验证范围、身份和 Cookie 独立。每人每 0.5 秒搜索一次，每 5 秒读取首页总览和告警。`requests.jsonl` 留存各账号请求区间、命中数和结果。按成功搜索的实际起止时间计算最高重叠会话数。 |
| CPU 与内存 | 每秒用 CPU 时间差除以单调时钟经过秒数，单位为核。容器模式采 `cpu.stat`，原生模式采平台进程。内存记录窗口内采样 RSS 和系统记录的进程生命周期高水位。后者包含登录预热。容器另列包含页缓存等开销的 `memory.peak`。 |
| SQLite 与 WAL | 每秒在本次数据库的独立连接实测 `BEGIN IMMEDIATE` 获锁耗时，随即 `ROLLBACK`。达到 250 ms 超时的样本保留等待下界。上下界足以确定 P95 时报告实测分位数，否则只给下界。另列超时次数、观测到其他连接提交的间隔数和 WAL 的起始、P95、峰值、结束字节数。 |
| P95 | 对原始样本升序取第 `ceil(0.95 × N)` 项。搜索耗时包含 HTTPS 往返和客户端解码。每秒资源与数据库样本保存至 `samples.jsonl`。 |
| 拓扑与路径 | 在负载前、期间每 15 秒和结束后核对独立的三个集群，以及 2+1+1 个就绪节点。每个集群须有 10 个 Running 且 Ready 的业务 Pod。通过 Metrics Server 后端检查和实际 API 读取，核对每个节点及每个业务容器 90 秒内的 CPU、内存与源时间。通过平台 HTTPS 首页、搜索、工作负载和重启 Pod 读取上一次日志，记录帧结束原因及字节数。 |

`load-start.json` 记录负载启动时的管理端、账号及实际拓扑。`report.json` 的 `capacityNumericVerdict` 给出容量判定，`diagnosticPath` 保留 HTTPS 排障路径的实际结果。两者通过时退出 `0`，测量完成但有缺项时退出 `2`，运行中断时退出 `1`。Docker 配额作用于管理容器，报告同时列出实际宿主机资源。浏览器、安装升级和两小时趋势分别在各自的专项验证。

## 独立 API Server 与 etcd

准备对应系统的官方 envtest 二进制。在官方 `kubernetes-sigs/controller-tools` 的 `envtest-releases.yaml` 中找到所选版本及平台的 SHA-512，核对下载归档，解压后将含 `kube-apiserver`、`etcd`、`kubectl` 的目录传给 `--assets`。

```powershell
python -B deploy/acceptance/envtest.py --assets .artifacts/lab/bin --run .artifacts/lab/controlplanes --seed-search
```

命令保持前台运行。`ready.json` 出现时，三个回环 API 已通过各自的 CA 验证，可从其记录取得独立 kubeconfig 路径。每个控制面单独使用 etcd，`--seed-search` 在各自的新空间创建一个真实可搜索的 `orders-api` Deployment，并生成 `inventory.json`。这些独立控制面没有 kubelet、控制器或 Metrics Server，报告会如实记录 Pod 数和上一次日志的可达步骤。`fixture.json`、kubeconfig 和运行目录含测试凭据，仅在本次私密环境中使用。完成共享联调后，在本次 `--run` 目录创建空文件 `STOP`，等进程退出后回收该目录。

## 回收共享验收环境

在 Docker 所在的 Linux 主机，从项目根目录查看本次回收计划。

```sh
python3 -B deploy/acceptance/cleanup_lab.py --runtime .artifacts/dlv-acceptance/k3s-01/runtime.json
```

完成使用这些集群的验收后，在同一命令末尾加 `--apply`。工具核对四个完整容器 ID、三个完整网络 ID、每个对象的 `dlv.run` 标签及网络内全部成员，回收匹配的容器、匿名卷和网络，并按运行记录恢复临时 WSL 内核配额。Windows envtest 独立运行，所有使用它的验收进程退出后，在 Windows 项目目录执行下列命令。

```powershell
New-Item -ItemType File -Path .artifacts/dlv-acceptance/envtest-03/STOP
```
