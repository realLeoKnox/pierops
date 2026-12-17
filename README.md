# 栈桥 · PierOps

> **Built for Agents. Governed by Humans.**　为智能体而生，由人类掌控。
>
> **The infrastructure trust layer for the Agent era.**　AI Agent 时代的基础设施信任层。

## 产品定位与目标架构

栈桥的目标定位是 **AI Agent 时代的下一代堡垒机**（Agent-native Bastion / Agent-native Infrastructure Control Plane）：过去的堡垒机解决如何让人安全地操作机器，栈桥解决如何让智能体安全地操作机器。

> **边界提示**：本节为栈桥的概念定位与目标架构，并非当前已实现功能清单。当前已实现能力与实机验收边界见下文「当前状态与下一步」与验收归档。

传统堡垒机的设计前提是操作服务器的是人类；栈桥的设计前提是操作服务器的可能是人类，也可能是具备自主决策能力的 AI Agent。

### 传统堡垒机 vs 栈桥的设计方向

| 维度 | 传统堡垒机 | 栈桥的设计方向 |
| --- | --- | --- |
| 管理主体 | 人类运维人员 | 人类与 AI Agent |
| 接入方式 | SSH、RDP | Agent、API、任务接口 |
| 权限管理 | 用户、角色、主机 | 身份、能力、任务、节点 |
| 操作方式 | 交互式命令 | 自主规划与任务执行 |
| 审批对象 | 登录、命令 | 执行计划、源码、部署产物 |
| 审计方式 | 命令记录、会话录像 | 决策、执行、产物审计链 |
| 网络管理 | 访问目标主机 | 动态组网与拓扑管理 |
| 安全边界 | 访问控制 | 节点本地强制权限约束 |
| 核心目标 | 管理人的操作 | 约束机器的自主行为 |

### 三层职责

- **AI Agent** 负责思考、规划，并提出操作。
- **栈桥** 负责判断这些操作是否被允许、如何安全执行，以及如何证明执行过程符合预期。
- **底层节点** 负责强制落实本地权限边界，是最后一道约束。

AI 拥有决策能力，但不天然拥有执行权限。

### 架构原则

下面这些原则单看组网容易显得过度工程化；一旦接受「操作者可能是自主智能体」这个前提，它们就成为必需——面对的不是每次操作都由人类明确决定的 SSH 客户端，而是一个可能自主生成命令、修改代码、安装依赖、部署服务，甚至受提示词注入影响的智能体。

- **审批不扩大节点本地权限**：控制平面的批准不能替代、也不能放宽节点自身的本地策略。
- **Hub 不是最终安全边界，节点才是**：节点本地的身份、策略与执行沙箱才是最终约束。
- **Agent 先建立 mTLS 信任，再下发敏感密钥**：身份先于密钥，密钥只交给已确认的机器身份。
- **源码与部署产物可信绑定**：通过输入摘要、依赖锁文件、工具链版本和环境白名单，把审查过的源码与真正部署的产物绑定起来。
- **工作目录与部署目录解耦**：执行位置与部署位置分离，限制 Agent 的操作落点。
- **Fabric 可控组网**：基础设施网络与拓扑本身也纳入受控编排与审计。

长期看，栈桥的目标范围横跨 Bastion/PAM、Agent Governance、Infrastructure Orchestration、Zero Trust、Software Supply Chain Security 与 Network Fabric，`Agent-native Infrastructure Control Plane`（面向 AI 智能体的基础设施安全控制平面）是更完整的描述。这是基于既有架构得出的产品定位，不代表当前代码已实现全部能力，也不意味着市场上没有类似探索。

2026-12-04 实机发现的后续修复与复验要求见 [下一轮验收指南](docs/ACCEPTANCE-RETEST-2026-12-04.md)。[12 月 17 日复验](docs/acceptance/2026-12-17-5node-18dac64.md)记录了部分升级和未验项。

Agent 主动连接 Hub 的轻量可控运维平台。已实现受控运维、Fabric 私网编排、PKI/Enrollment 与 mTLS；Hub 支持 Docker。最近的单节点升级及验证边界见 [实机验收记录](docs/ACCEPTANCE-2026-11-29.md)。

2026-12-04 已完成基于 `940abe8` 的公网五节点实机部署与联合验收，结论为**有条件通过**：身份与 mTLS、运维操作、Fabric 组网、Provisioning 签名配置下发与故障恢复五大主流程在真实公网节点上实测通过，安全边界未被负面测试绕过；两项中高发现（`F-FABRIC-02` 密钥轮换后 IPAM 公钥不更新、`F-FABRIC-03` 成员/分配无删除路径）需在 Fabric 用于生产组网前处理。报告与逐项证据见 [验收报告](docs/acceptance/2026-12-04-5node-940abe8/PIEROPS-LIVE-ACCEPTANCE-REPORT.pdf)、[测试矩阵](docs/acceptance/2026-12-04-5node-940abe8/PIEROPS-LIVE-TEST-MATRIX.md)、[发现清单](docs/acceptance/2026-12-04-5node-940abe8/PIEROPS-LIVE-FINDINGS.md) 与 [性能记录](docs/acceptance/2026-12-04-5node-940abe8/PIEROPS-LIVE-PERFORMANCE.md)。未测与受阻项如实保留：管理 UI 浏览器实测（`T-DEP-06`）、允许根外上传的完成阶段（`T-OPS-09`）、Fabric 吞吐（`T-FAB-14`）、证书 72 小时自动续期观察（`T-ID-11`），以及部署前快照的程序性欠账。本轮为受控测试环境验收，不代表生产部署已获批准。

后续框架从 [P10.5 期望配置](docs/PROVISIONING.md) 接到 [P10.6 安装交付](docs/DELIVERY.md)。目前已有签名配置、事务存储、mTLS 候选接收/补版/回执闭环、候选与活动观察面板，以及显式密钥装载、外部水位框架和 [离线配置工具](docs/CONFIG-TOOL.md)。配置服务默认关闭，可通过本地受保护清单接入正式 Hub/Agent；Linux Agent 可选应用两项监控参数，独立报告候选与活动状态；P10.6 仅提供 `plan-install` 计划预演，尚无自动安装。

2026-12-01 · P10.5-F 开发收尾：新增独立离线配置信任更新（active/overlap/retired/revoked）、精确跨钥历史、有界长期离线恢复、人工向前复核及 Identity Center 草稿→预演→二次验证→发布。历史参数回退会生成新 revision，两个监控参数以外的本机能力保持不变。使用前阅读 [运维流程](docs/CONFIG-TOOL.md)、[性能与边界](docs/PROVISIONING-PERFORMANCE-2026-12-01.md)；最终实现、CI 和真实部署边界统一列入 [F 阶段交接](docs/HANDOFF-P10.5-F.md)。默认关闭，生产部署须先完成独立审查；本轮不访问真实 VPS，不推进 P10.6-B/Executor/P11/P12。

## 目录

```text
pierops/
├── hub/                  Hub/API/状态存储/终端与文件转发
├── agent/                节点采集与操作执行
├── frontend/             构建时获取的固定版本 Web UI（本地目录，不入公开 Git）
├── docs/                 架构、来源与实施记录
├── scripts/              本地构建及运行入口
├── Makefile              统一构建/测试
└── go.work               双 Go 模块工作区
```

Hub 与 Agent 暂时保留上游 Go 模块名和主要接口，避免架构基线阶段引入大规模改名。来源见 [来源记录](docs/UPSTREAM.md)。`hub/` 和 `agent/` 是原仓库的独立快照；Web UI 在构建时按固定 commit 获取，不纳入公开 Git 历史。

每个开发步骤的改动、验证和未完成事项记录在 [开发日志](docs/DEVLOG.md)；项目级记录规则见 [AGENTS.md](AGENTS.md)。

后续实施顺序、阶段产物和验收条件见 [开发路线](docs/ROADMAP.md)；WireGuard 私有网络编排子系统（P7–P12 规划草案）见 [PierOps Fabric 规划](docs/FABRIC-ROADMAP.md)。

## 本地构建

需要 Go 1.26+、Node.js 22+、npm、zstd。首次运行 npm 会安装前端依赖。

```bash
make all
./scripts/dev-hub.sh
```

`make test` 运行 Hub 与 Agent 的全部测试，不需要 Node.js：尚未构建前端时会先生成一个仅供测试的占位前端包（`hub/internal/stubfrontend`，不覆盖已有的真实构建，不得用于发布）。需要真实外网和原始 ICMP socket 的 ping 测试默认跳过，设置 `PIEROPS_NETWORK_TESTS=1` 后运行；命令执行测试在 root 下跳过。`make vet`、`make fmt-check`、`make protocol-check`、`make vuln` 分别做静态检查、格式检查、双端票据代码一致性检查和已知漏洞扫描；推送和 PR 由 `.github/workflows/ci.yml` 自动执行。

## Docker 运行 Hub

需要 Docker Engine 与 Compose。第一次构建会获取固定版本的上游 Web UI；Hub 镜像由多阶段构建生成，不依赖本机已安装的 Go 或 Node.js。

```bash
docker compose build hub
docker compose up -d hub
docker compose ps
```

默认将容器端口映射到主机 `127.0.0.1:25774`，数据保存在 Compose 命名卷 `pierops-data`。浏览器打开 `http://127.0.0.1:25774/install` 完成首次安装。需要给局域网或反向代理访问时，设置 `PIEROPS_BIND_HOST`、`PIEROPS_PORT` 后重新创建容器；公网访问应在反向代理处启用 HTTPS。Hub 容器不挂载 Docker socket。

隔离测试可使用独立 Compose 项目和端口，例如：

```bash
PIEROPS_PORT=25785 docker compose -p pierops-test up -d --build hub
PIEROPS_PORT=25785 docker compose -p pierops-test down
```

`down` 不带 `-v`，测试数据卷会保留，便于检查重启持久化。正式使用前先运行 `make check-public` 检查可达 Git 历史和当前跟踪文件中的常见凭据模式；该检查不能替代人工审阅。

本地脚本启动时，Hub 默认只监听 `127.0.0.1:25774`，数据位于 `hub/data/`；Compose 使用上文所述的数据卷。浏览器完成初始化后，在 Hub 内创建节点并获取 Agent token。在另一终端运行：

```bash
AGENT_TOKEN='从 Hub 创建的节点 token' ./scripts/dev-agent.sh
```

Agent 禁止上游自动更新/远程版本替换；运维能力默认关闭，设置 `AGENT_DISABLE_WEB_SSH=0` 后仍需按本机策略单独开启。开启时必须填写节点 UUID；文件能力需配置允许目录，终端/命令需指定非 root 执行用户。见 [Agent 本地策略](docs/AGENT-POLICY.md)。其他机器连接需设置 `PIEROPS_LISTEN`、`AGENT_ENDPOINT` 并使用 HTTPS/WSS。完整会话审计与 Legacy token 路径的实机验收待后续完成（mTLS 路径见上方五节点验收）。

## 当前状态与下一步

- 已集成上游 Hub、Agent，并提供按固定版本获取 Web UI 的构建入口及 Hub Docker 运行入口。
- 已加入 M1 授权核心：账户角色、具体节点/动作授权、拒绝与策略变更审计。入口及边界见 [授权说明](docs/ACCESS.md)。
- owner 登录后打开 `/api/admin/access/ui`，可创建受限账户、分配节点动作和查看授权审计。
- 已实现 M2：Agent 能力默认关闭、文件允许目录、非 root 执行身份、单次签名票据与断线队列重新授权。
- 已实现 P0–P3：全量 CI 与依赖漏洞清零（Go 1.26+）、Debian 13 M2 实机验收（含 `basic_info` 白名单修复）、操作票据升级为 Ed25519（Hub 私钥 + Agent 固定公钥）、默认构建裁剪插件运行时（`pkg/jsruntime`）及 OAuth/Webhook 通知渠道（如需启用，可通过 Go 构建标签 `-tags 'pierops_plugins pierops_oauth pierops_notifications'` 按需开启）。
- 已实现 P4（原 M3）Docker 只读能力：Agent 本机 `enable_docker_read`（默认关闭）+ Unix socket 只读适配器，Hub 不挂载 Docker socket，管理员及获授 `docker.read` 的账户可通过 `/api/admin/docker/ui` 只读查看容器、详情、指标与有限日志。
- 已实现 P5（原 M4）审计与交付：独立自研页面 `/api/admin/audit/ui`（操作审计检索与终端会话录制/回放，仅录输出流与缩放、不录原始键盘输入）及 `/api/admin/ops/ui`（受限账户运维工作台）；备份恢复与升级说明见 [运维与升级](docs/OPERATIONS.md)。
- 已实现 P6（原 M5）受控写操作：在 `/api/admin/docker/ui` 与 `/api/admin/access/ui` 增加 `docker.write` 受控容器启停/重启（仅可逆 `start`/`stop`/`restart`，强制容器短 ID 二次确认、Ed25519 票据、Agent 本机 `enable_docker_write` 默认关闭、全量审计）。
- 已实现 P7（PierOps Fabric 只读发现）：新增 `network.read` 节点权限、`agent.fabric` Ed25519 票据链路、Agent 本机 `enable_network_read`（默认关闭）WireGuard 只读发现（严格丢弃私钥与 PSK）及自研只读界面 `/api/admin/fabric/ui`；详见 [Fabric 说明](docs/FABRIC.md) 与 [Fabric 安全模型](docs/FABRIC-SECURITY.md)。
- 已实现 P8（PierOps Fabric 基础执行与 IPAM）：新增 Hub 并发安全 IPAM 与 revision CAS（`hub/internal/fabric`）、独立特权进程 `pierops-net-helper`（`agent/cmd/net-helper`，`SO_PEERCRED` 校验 + 独立 Ed25519 票据验证 + 本机 `0600` X25519 密钥生成 + 专属 `pf0..pf99` 接口 / `51800..51899` 路由表 / `inet pierops_fabric` 最小防火墙隔离 + 超时/重启自动回滚与失败隔离）。
- 已实现 P9（PierOps Fabric 星型自动组网）：新增声明式 IPv4 星型拓扑规划器、双向 Peer 编译与幂等同步、`base_revision` + `plan_digest` CAS 二次确认、分阶段协调（Stage → Apply → Commit / 失败逆序补偿回滚 / 部分提交追踪）及 `/api/admin/fabric/ui` 完整星型编排控制台。
- 已实现 P10（PierOps Fabric 安全策略与隔离）：新增默认拒绝细粒度 ACL（`network.acl.write`，按接口隔离 `inet pierops_fabric_<iface>` nftables 表、跨网络引用拒绝）、Peer 反源地址欺骗与 `AllowedIPs` 重叠拒绝、本地 X25519 密钥轮换（`network.key.rotate` + `enable_network_key_rotate` + `ROTATE` 二次确认与 `0600` 旧钥备份），并通过 **P10.1** 完成内核资源所有权显式证明、全量内核状态收敛核验与 GitHub Actions 3 节点真实 Linux Network Namespace 集成测试。
- 已实现 **P10.2（PierOps Identity PKI 证书基础设施）**：交付离线 Ed25519 Root CA（默认 10 年）+ 槽位化在线 Issuing CA（默认 1 年，`MaxPathLen=0`）+ 短期 Agent `ClientAuth` 证书（默认 72 小时，SPIFFE URI SAN `spiffe://<trust_domain>/node/<uuid>`）、严格 CSR 校验、SQLite 正向登记/撤销持久化（`hub/internal/pki`）、外部撤销账本防回退、事务化槽位切换及独立 CLI 工具 `pierops-pki`（`make pki-tool`）；未配置时身份功能安全关闭，不静默生成 Root CA。操作说明见 [PKI 文档](docs/PKI.md)。
- 已实现 **P10.3（PierOps Identity 节点注册 Enrollment）**：新增 256-bit 一次性注册凭证 Grant（数据库仅存 SHA-256 摘要、原始凭证仅展示一次）、管理端自研控制台 `/api/admin/enrollment/ui`、受限 HTTPS 注册与断点恢复接口 `/api/enrollment/v1/{bootstrap,redeem,recover/challenge,recover/complete}`（单事务签发登记并原子消费 Grant，丢失响应需 Ed25519 挑战签名恢复）及 Agent 最小注册命令 `pierops-agent enroll`（stdin 读凭证、`0600` 本地生成密钥与断点恢复）。详见 [Enrollment 文档](docs/ENROLLMENT.md)。
- 已实现 **P10.4（TLS 1.3 mTLS Transport）**：独立机器 Listener、统一正式 Agent HTTP/WSS 身份、自动证书续期与本地换钥、有界旧证书退役、主动断连、旧 Token 保留 UUID 受控迁移及 owner Identity Center `/api/admin/identity/ui`。默认不启用 mTLS；Legacy 收缩为监控/诊断，敏感运维要求已确认机器身份，Ed25519 票据、本地策略和 Net-helper 边界继续保留。部署、故障恢复与验证限制见 [mTLS 文档](docs/MTLS.md) 和 [阶段交接](docs/P10.4-HANDOFF.md)。
- P10.5 已实现签名/存储及默认关闭的接口与 Agent 候选接收框架，显式活动模式仅应用两项监控间隔，密钥轮换/长期恢复/生产验收仍未完成；P10.6 仅有安装计划预演，自动安装器尚未实现；见 [Identity 开发规划](docs/IDENTITY-ROADMAP.md)。
- **2026-12-04 公网五节点联合验收（基线 `940abe8`）**：五台公网服务器完成 Hub + 四 Agent 部署、四节点 mTLS 注册、受控运维、三节点 Fabric 组网、签名配置候选/活动/回退与故障注入，结论为有条件通过。中高发现 `F-FABRIC-02`、`F-FABRIC-03` 待修；`T-DEP-06` 管理 UI 浏览器验收、`T-OPS-09` 根外上传完成阶段、`T-FAB-14` Fabric 吞吐、`T-ID-11` 证书续期观察仍未完成。记录见 [验收归档](docs/acceptance/2026-12-04-5node-940abe8/)。
- 2026-11-11 起的执行顺序：P0 接手基线 → P1 M2 实机验收 → P2 票据改 Ed25519 → P3 裁剪攻击面 → P4 Docker 只读（原 M3）→ P5 审计与交付。见 [开发路线](docs/ROADMAP.md)。
- 开发时先阅读 [架构与边界](docs/ARCHITECTURE.md) 和 [阶段计划](docs/ROADMAP.md)。

Agent 本地配置与边界见 [M2 Agent 策略](docs/AGENT-POLICY.md)。

## Linux Agent 开发包

```sh
make agent-linux
```

为 Linux amd64/arm64 交叉编译 Agent 和 Net-Helper，并在 `bin/releases/` 生成带源码提交标识的压缩包、占位配置、systemd 示例与 `SHA256SUMS`。打包要求 Agent 源码已提交，产物不进入 Git；没有真实凭据，也不会自动安装或启动服务。使用说明见 [Linux 包说明](packaging/agent/README.md)。本地交叉编译成功不代表已完成 Linux/VPS 运行验收。

### 2026-11-29 安全审计修复

密码新写统一 Argon2id、旧密码正确登录后迁移；登录/RPC 增加有界配额，上传状态限制固定根，敏感操作补齐二次验证，浏览器写操作与诊断脱敏同步加固。升级/回滚及内存预算见 [运维说明](docs/OPERATIONS.md)，逐项状态与未关闭事项见 [审计响应](docs/audit/2026-11-29-security-audit-response.md)。Fabric 平台管理保持 owner 门禁，三节点 CI 保留；后续 P10.5 框架进度见上方说明。真实 VPS 的公网多节点验收已于 2026-12-04 完成（有条件通过，见 [五节点验收归档](docs/acceptance/2026-12-04-5node-940abe8/)），生产部署仍待独立审查。

P10.5 运行时进展：E8 可选正式接线已通过 CI #62。Hub/Agent 默认关闭 provisioning，显式清单启用；E9 活动模式仅覆盖两项监控间隔，另需预初始化 Agent 独立水位。详见 [配置安全边界](docs/PROVISIONING.md) 与 [部署工具](docs/CONFIG-TOOL.md)。候选 ACK 不能作为已应用证明；Fabric 密钥轮换已在 2026-12-04 实机验收中执行，并发现待修缺陷（`F-FABRIC-02`）；生产部署验收仍未完成。

E9 已通过 [CI #63](https://github.com/realLeoKnox/pierops/actions/runs/46431318936)。E10 新增独立活动报告与 Identity Center 状态卡片，始终按节点自报展示；未知/陈旧/过期不能当成当前成功。合成性能数据见 [测量报告](docs/PROVISIONING-PERFORMANCE-2026-11-30.md)，50节点长历史建议先用60秒以上同步周期。E10 d812562 已通过 [CI #65](https://github.com/realLeoKnox/pierops/actions/runs/46436663794)，正式程序执行249.13秒。见 [阶段交接](docs/HANDOFF-P10.5-E8-E10-2026-11-30.md)；目前停止推进，等待独立审查。受控环境下的真实部署验收已在 2026-12-04 五节点实机完成（活动模式 rev3 生效并观测），生产部署仍待审查。
