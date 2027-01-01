# 栈桥 · PierOps

**Built for Agents. Governed by Humans.**　为智能体而生，由人类掌控。

PierOps 是一套自托管的服务器监控与受控运维平台。安装在 Linux 节点上的 **PierOps Agent** 主动连接 **Hub**。维护者通过浏览器查看节点状态、执行获准的操作、管理 WireGuard 私网，并从审计记录追查操作结果。

> **Clarity 候选 dc321e8 已固定，尚未批准生产上线。** 旧版现场发现已有修复，仍需用新候选复验。默认 Docker 配置只启动 Hub 管理入口，完整运维需要单独配置机器身份和节点策略。

[Clarity 前端开发指南](docs/CLARITY-FRONTEND.md) · [快速开始](#快速开始) · [安全接入](#安全接入) · [核心审查报告](docs/acceptance/RC1-REVIEW.md) · [Muse 实机复验任务书](docs/acceptance/CLARITY-RC-MUSE.md) · [开发路线](docs/ROADMAP.md)

## 当前能做什么

| 场景 | 已实现能力 | 使用边界 |
|---|---|---|
| 服务器监控 | 查看节点在线状态、资源指标和基础信息 | Agent 默认只开监控。旧 Token 接入仅保留监控与诊断 |
| 命令与终端 | 向授权节点派发命令、读取任务结果、打开交互终端 | 执行与结果读取分别授权，命令和终端使用指定的非 root 账户 |
| 文件与 Docker | 浏览、传输文件，查看容器状态、指标和有限日志 | 文件限于允许目录。读写分别开启，容器控制限于启动、停止和重启 |
| 操作审计 | 检索操作记录，回放终端输出和窗口缩放事件 | 不记录原始键盘输入。录制失败会中止转发，等待回执中断时需复核节点状态 |
| 机器身份 | 一次性注册、双向 TLS、证书续期与撤销、旧节点迁移 | 敏感运维要求已确认的机器身份，注册和日常通信使用不同入口 |
| Fabric 私网 | WireGuard 单核心星型组网、地址分配、ACL、成员移除与换钥 | 网络变更由独立特权助手执行。计划配置与内核实际状态分别核对 |
| Fabric 巡检 | 批量核对成员、保存快照、查看异常和恢复状态 | 现场仍需验证后台巡检、页面隐藏后的停检行为及代理侧请求计数 |
| 签名配置 | 下发候选配置、查看活动报告、过期回退 | 默认关闭。活动模式仅调整监控上报和基础信息刷新间隔，候选确认不代表已生效 |

<!-- 前端重写并完成验收后，在此加入使用脱敏数据的工作台和 Fabric 截图。 -->

## 系统架构

```mermaid
flowchart TB
    User["维护者浏览器"] -->|HTTPS| Web
    subgraph Hub["PierOps Hub"]
        Web["管理与注册入口"] --> Auth["节点授权与操作签票"]
        Auth --> Machine["独立机器入口"]
        Auth --> Audit["操作审计与终端录制"]
        Machine --> Audit
    end
    subgraph Node["受管 Linux 节点"]
        Agent["PierOps Agent"] --> Policy["验票与本地策略"]
        Policy --> Ops["命令、终端、文件与 Docker"]
        Policy -->|Unix Socket| Helper["pierops-net-helper"]
        Helper --> WG["WireGuard、路由与 nftables"]
    end
    Agent -->|首次注册 HTTPS| Web
    Agent <-->|TLS 1.3 mTLS| Machine
```

正式连接由节点发起，建立后可双向通信。一次运维操作需要经过三层检查。

1. **识别节点。** Hub 校验客户端证书、节点 UUID、登记和撤销状态。Agent 校验 Hub 服务端身份。
2. **授权操作。** Hub 按用户、目标节点和操作类型检查权限，为获准的操作签发短期 Ed25519 票据。
3. **限制执行。** Agent 验票并执行本地策略。即使 Hub 已授权，节点仍可拒绝操作。文件根只限制文件管理接口，终端与命令仍受执行账户的系统权限约束。网络助手还会独立检查调用进程身份和票据。

详见 [架构](docs/ARCHITECTURE.md)、[访问控制](docs/ACCESS.md)、[Agent 本地策略](docs/AGENT-POLICY.md)和 [Fabric 安全边界](docs/FABRIC-SECURITY.md)。

## 快速开始

### Clarity 前端（可选）

使用 `PIEROPS_FRONTEND=clarity make hub` 构建。默认主题仍为 legacy。Clarity 已覆盖公开状态、登录、私有监控、分屏工具、Fabric 管理与巡检、机器身份、注册迁移、授权、账户安全和审计。命令执行、网络下发、配置发布和录制清理仍有独立入口。隐藏页面会关闭终端连接。

构建后可用 `CHROME_BIN="/path/to/chrome" make clarity-check` 核对归档、离线交互和 Hub 路由契约。依赖准备、前端选项与候选清单见 [Clarity 开发指南](docs/CLARITY-FRONTEND.md#9-候选冻结清单)。已固定本轮构建输入，未完成实机复验。

### 选择版本

GitHub 默认分支为 `main`。本轮代码和任务书在 `feature/fabric-batch-inspection`。按 [Muse 任务书](docs/acceptance/CLARITY-RC-MUSE.md)取得完整证据要求，运行代码独立检出 [dc321e8](https://github.com/realLeoKnox/pierops/commit/dc321e80aa207f716fb11f2dfeb8efcc5a453992)。文档提交、旧候选 dcccca4 和旧标签 v0.10.0-rc1 均不用于本轮构建。

以下命令用于在本机体验开发分支。需要 Git、Docker Engine 和 Docker Compose，首次构建需要联网获取固定版本的上游 Web UI 和构建依赖。

```sh
git clone --branch feature/fabric-batch-inspection https://github.com/realLeoKnox/pierops.git
cd pierops
PIEROPS_FABRIC_PAUSED=true docker compose -p pierops-demo up -d --build hub
docker compose -p pierops-demo ps
```

在 Docker 主机上打开 [首次安装页面](http://127.0.0.1:25774/install)，按提示初始化管理员。默认仅将管理端口映射到本机回环地址，Hub 无需挂载 Docker Socket。示例显式暂停 Fabric 后台巡检，重新创建容器时也要保留该环境变量。默认构建关闭通知支持。

下列命令会停止示例并保留数据卷。

```sh
docker compose -p pierops-demo down
```

初始化页面只适合本机体验。远程接入前请配置可信 HTTPS，并按[运维说明](docs/OPERATIONS.md)规划数据、密钥、独立账本和恢复水位的备份。

### 构建 Linux Agent

准备好 Go 1.26、Make 和 Python 3 后，在仓库根目录运行打包命令。

```sh
make agent-linux
```

在 `bin/releases/` 下按提交生成 Linux amd64 和 arm64 压缩包，包含 Agent、网络助手、示例配置、systemd 模板、构建清单和校验和。先核对目标架构及归档和包内摘要。打包不会安装或启动服务，见 [Linux 包说明](packaging/agent/README.md)。

## 安全接入

**网页登录** 使用 PierOps 用户名和密码。已启用双因素认证时，在同一页填写验证器的当前动态码，其余账户留空。登录失败时重新输入最新动态码。敏感操作可能要求再次验证。节点注册凭证仅供 Agent 使用。

可选的 [Caddy HTTPS 网关](deploy/gateway/README.md) 直接转发到 Hub，不再要求 HTTP Basic Auth，默认只绑定本机。旧实例升级前请核对访问范围与绑定地址。

以“允许维护者查看一台节点上的容器”为例，先建立机器身份，再只开放 Docker 读取能力。

1. **准备信任。** 按 [PKI 指南](docs/PKI.md)配置离线根 CA 和在线签发 CA。根私钥离线保存。按 [mTLS 部署指南](docs/MTLS.md)另配服务端证书和机器监听入口，默认 Compose 未发布该端口。
2. **注册节点。** 管理员在 `/api/admin/enrollment/ui` 创建一次性凭证。节点运行 `pierops-agent enroll`，用 `--endpoint` 指定管理入口，用 `--state-dir` 指定私有身份目录，通过 `--token-stdin` 从标准输入读取凭证，经可信 HTTPS 注册。私钥在节点本地生成。完整参数与中断恢复见[注册协议](docs/ENROLLMENT.md)。
3. **确认连接。** Agent 使用 `--auth-mode mtls` 和私有身份目录，将 `--endpoint` 指向机器入口。到 `/api/admin/identity/ui` 核对节点身份、确认状态和首次上报。已有节点按 [旧 Token 迁移流程](docs/MTLS.md)保留 UUID。
4. **最小授权。** 按[本地策略](docs/AGENT-POLICY.md)配置运维总开关和 `enable_docker_read`，保持写入关闭。管理员在 `/api/admin/access/ui` 为受限账户勾选该节点的 `node.read`（在列表中选择节点）和 `docker.read`（查询容器）。
5. **验证结果。** 维护者在 `/api/admin/docker/ui` 查看容器，核对其他未授权节点不可访问。由有权查看审计的人员在 `/api/admin/audit/ui` 复核操作记录。

## 验收状态与下一步

**Clarity 候选 dc321e8** 的开发侧交付记录、产物摘要和未测项见 [Muse 任务书](docs/acceptance/CLARITY-RC-MUSE.md)。在 [前端指南](docs/CLARITY-FRONTEND.md) 核对 19 页接口、构建与回退。[隔离复验审批书](docs/acceptance/CLARITY-RC-APPROVAL.md)待 Leo 决定。本轮未部署或签收，试运行需另行批准。

以下证据和 RC1.1 隔离任务书对应原候选 **dcccca4**，见[本地验证与交付摘要](docs/acceptance/RC1.1-MUSE.md#本地交付记录)。[现场验收归档](https://github.com/realLeoKnox/pierops/tree/c7e7e9f/docs/acceptance/2026-12-29-rc1-929e07d) 对应旧版 **929e07d**。新版已修正登录、身份状态、文件拒绝响应和终端账户检查，新增网络助手 UID 预检，仍需独立复验。

| 范围 | 当前证据 |
|---|---|
| 本地回归 | Hub 与 Agent 测试、竞态检测、静态检查及界面模拟回归通过。两个 Go 模块的 govulncheck 扫描未报告可达漏洞 |
| Linux 构建 | 已构建 arm64 Hub 镜像及 amd64、arm64 Agent 和网络助手。目标机器仍需核对架构、实际启动版本与健康状态 |
| 隔离 Linux 测试 | 正式进程测试覆盖签名配置、重启恢复和过期回退。三节点网络命名空间测试覆盖 ACL、撤权、换钥和崩溃回滚 |
| 现场待验 | 目标环境接入、浏览器日常运维、权限拒绝、撤权断连、Fabric 巡检、备份恢复和清理 |

历史对照见 [RC1 审查与 Linux 补验](docs/acceptance/RC1-REVIEW.md)和[此前五节点复验](docs/acceptance/2026-12-17-5node-18dac64.md)。前端可先用夹具开发。实机复验另行安排，届时须重新固定实际交付版本并覆盖新增差异，再评估[小规模试运行](docs/acceptance/CORE-PILOT.md)。

## 开发与文档

`hub/` 和 `agent/` 是独立的 Go 模块。完整本地构建还需要 Git、Make、C 编译工具链、Node.js 22+、npm 和 zstd。以下方式与上面的 Docker 示例默认使用同一端口，请先停止示例。

```sh
make all
./scripts/dev-hub.sh
```

本地脚本默认监听 `127.0.0.1:25774`，数据保存在 `hub/data/`，与 Compose 命名卷分开。开发检查包括 `make test`、`make test-race`、`make vet`、`make fmt-check`、`make protocol-check` 和 `make ui-check`。测试生成的占位主题仅供测试，发布构建必须使用真实前端。

| 我想了解 | 从这里开始 |
|---|---|
| 部署、升级与恢复 | [运维说明](docs/OPERATIONS.md) · [配置工具](docs/CONFIG-TOOL.md) · [签名配置](docs/PROVISIONING.md) |
| 私网编排与巡检 | [Fabric](docs/FABRIC.md) · [巡检验收](docs/acceptance/FABRIC-MONITORING.md) · [网络规划](docs/FABRIC-ROADMAP.md) |
| 参与开发 | [协作规则](AGENTS.md) · [开发路线](docs/ROADMAP.md) · [逐步开发记录](docs/DEVLOG.md) |

## 长期愿景

**The infrastructure trust layer for the Agent era.**　AI Agent 时代的基础设施信任层。

今天的 PierOps Agent 是部署在服务器上的节点程序。未来希望让 AI 智能体提出操作计划，由人类设定授权和审批边界，再由节点强制执行本地限制。自主任务审批、源码与部署产物的可信绑定、多核心组网和 Gateway 仍属于规划范围。

## 上游项目与许可

感谢 [Komari](https://github.com/komari-monitor/komari)、[Komari Agent](https://github.com/komari-monitor/komari-agent) 和 [Komari Web](https://github.com/komari-monitor/komari-web)。Hub 与 Agent 保留上游模块名和 MIT 许可文件，见 [Hub LICENSE](hub/LICENSE)、[Hub NOTICE](hub/NOTICE) 和 [Agent LICENSE](agent/LICENSE)。

默认 Web UI 在构建时按固定提交获取，其上游源码未纳入本仓库。公开分发包含该前端的二进制或镜像前仍需确认授权。组件版本与来源见[上游记录](docs/UPSTREAM.md)。
