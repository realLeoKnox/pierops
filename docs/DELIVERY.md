# P10.6 · 安装与可信交付框架

状态：2026-11-29 首轮骨架。新增 `agent/internal/delivery` 安装计划和 `agent/cmd/plan_install.go` 命令，只生成 JSON。没有下载、安装、注册、读取凭证、写服务或更新运行中 Agent 的执行器。

```sh
# 在项目根目录；只预演指定目标，不判断当前电脑是否可安装。
cd agent
GOWORK=off go run . plan-install --arch amd64
GOWORK=off go run . plan-install --arch arm64 --with-net-helper
```

默认目标 Linux amd64；支持显式 Linux arm64，拒绝其他目标。输出 `mode=plan_only`、`execution_supported=false`、`profile=monitoring_only`，以及组件、步骤和待实现清单。选择 helper 仅把它加入未来交付计划，不开启网络写能力。

## 后续模块与顺序

```text
agent/internal/delivery/
  plan.go              已实现：纯计划，无宿主副作用
  manifest/            后续：独立可信发布清单与签名验证
  preflight/           后续：发行版、权限、已有身份/服务和依赖检查
  staging/             后续：下载限额、摘要校验、安全解包、版本下限
  service/             后续：Agent/helper 分离的本地服务模板与安装
  recovery/            后续：升级确认、幂等恢复、保留身份的可信版本回退
packaging/agent/       复用现有开发包模板，不误称为已审查的最终服务隔离
scripts/package-agent.sh  保留现有开发打包；尚非签名 Release 流水线
```

以上未出现的目录为设计位置，不是已实现模块。首次交付链依次为：发布验签 → 宿主预检 → 安全暂存 → 复用或注册身份 → 服务安装 → mTLS 确认。任一步缺实现都不能报告安装成功。

| 切片 | 交付 | 验收重点 |
| --- | --- | --- |
| P10.6-A（本轮） | 安装计划 CLI | 零宿主变更、明确目标、默认仅监控 |
| P10.6-B | Release manifest、签名验证与本地校验入口 | 独立发布公钥固定；签名私钥不与配置/票据/CA 共用；摘要清单不能单独证明来源 |
| P10.6-C | 预检与安装执行器 | 识别已有身份；不覆盖本地策略；凭证仅隐藏 stdin；未知包不执行 |
| P10.6-D | 服务隔离和可选 helper | 不授予无约束 sudo/Docker 组；helper 保留 Unix socket、SO_PEERCRED 和票据边界 |
| P10.6-E | 升级/恢复与包验证 | Debian 13 amd64/arm64；失败可恢复、不回退旧 Token、不删除网络和身份状态 |

P10.6 的执行器在 P10.5 的可信配置边界确定后接入。既有手工 `enroll` 和部署方法不变；不要把 `plan-install` 改名伪装成安装完成，也不生成虚构的发布签名或 provenance。

P11 多核心/复杂拓扑、P12 Gateway 继续保留在 [Fabric 规划](FABRIC-ROADMAP.md)。本轮不新增网络控制器、Gateway 监听器或公开服务规则；它们分别等待 Identity 交付及多节点故障/数据平面验收。
