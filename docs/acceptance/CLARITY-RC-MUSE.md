# PierOps Clarity 集成候选 · Muse 实机复验任务书

**状态：待 Leo 另行批准。本文不授权部署、连接现场或更改账号。** [隔离复验审批书](CLARITY-RC-APPROVAL.md)待 Leo 决定。本轮只交付构建证据和操作清单。获批后，Muse 仅在指定的隔离试点执行。不得替换正式 CA、使用生产凭据、启动真实通知或合并分支。

## 1. 候选与交接

唯一运行代码为 `dc321e80aa207f716fb11f2dfeb8efcc5a453992`，下称 RC。文档提交不作为构建输入。因 CR-01 至 CR-03 撤回 8c4163b，拒收该批、预构建的 4cd65f3 和旧版 dcccca4。Hub 使用 Clarity，通知编译选项关闭。Agent 版本应为 `pierops-acceptance-dc321e80aa20`。Helper 与 Agent 取自同一包。

向 Leo 领取离线目录 `clarity-rc-dc321e80aa20` 和批准的目标别名、架构、维护窗口、独立救援通道、停机预算与回滚保管人。未收到原件时标记 BLOCKED。若另行批准重新构建，使用独立干净检出，固定 RC，执行 `PIEROPS_FRONTEND=clarity make hub-candidate` 和 `make agent-linux`，另立批次、镜像 ID 及摘要，禁止拼接两批证据。绝不把压缩包、数据库或完整检查输出提交到公开仓库。

### G0 · 只读核验

在可丢弃的独立源码副本执行。先确认源码 SHA 和接收包与文末摘要一致，再进行导入。示例变量指向接收目录、目标 Hub 和待核 Agent 的架构，两个架构可不同。按节点重复。Linux x86_64 对应 amd64，aarch64 对应 arm64。

```sh
set -eu
RC=dc321e80aa207f716fb11f2dfeb8efcc5a453992
test "$(git rev-parse HEAD)" = "$RC"
test -z "$(git status --porcelain)"
: "${BUNDLE:?absolute delivery directory}" "${HUB_ARCH:?amd64 or arm64}" "${AGENT_ARCH:?amd64 or arm64}"
for arch in "$HUB_ARCH" "$AGENT_ARCH"; do
  case "$arch" in amd64|arm64) ;; *) exit 2 ;; esac
done
(cd "$BUNDLE" && sha256sum -c SHA256SUMS)
hub="$BUNDLE/hub-linux-$HUB_ARCH"
pkg="pierops-acceptance-dc321e80aa20-linux-$AGENT_ARCH"
stage=$(mktemp -d)
tar -xzf "$BUNDLE/linux/$pkg.tar.gz" -C "$stage"
(cd "$stage/$pkg" && sha256sum -c SHA256SUMS && test -x pierops-agent && test -x pierops-net-helper)
```

### G1 · 获批后导入与版本对账

仅在隔离校验机导入。确认标签无冲突。下列命令不启动容器。Docker 存储后端可能显示不同的索引或配置摘要。不能匹配时停在 G1，报告格式、配置摘要、平台及标签，禁止改清单或忽略校验。

```sh
docker image load -i "$hub/hub-linux-$HUB_ARCH.tar"
python3 scripts/package-hub.py --frontend clarity --verify "$hub/BUILD.json" --agent "$stage/$pkg/BUILD.json"
```

进入下一步前必须另外核对业务目标的架构。不能依赖脚本自动推断远端 CPU。禁止替换为浮动标签、默认主题、本地旧缓存或重新拉取的开发镜像。

## 2. 现场执行顺序

沿用 [RC1.1 的 A–H 与 C2 标准](RC1.1-MUSE.md) 和 [RC1 的 R0–R9 操作细则](RC1-MUSE.md)。两份历史文档只复用场景，版本、摘要和构建参数以本文为准。每项按子场景分别给出 PASS、FAIL、BLOCKED 或 NOT TESTED。缺少可归属的证据不能通过。

1. **G2 · 安全准备。** 记录旧实例、镜像、二进制、卷、架构及配置版本。先核对独立救援和可回退的同版数据。停写并按[运维说明](../OPERATIONS.md)做同一时间点分域备份，涵盖数据库、签名与验证材料、录制、Fence、TLS、在线签发与撤销账本。只用测试 CA，不提供离线根私钥。隔离外发、限定源、使用受信 HTTPS 与独立 mTLS，显式设置 `PIEROPS_FABRIC_PAUSED=true`。确认代理不输出认证头、Cookie、查询串或请求体。
2. **G3 · 实际启动和登录。** 获批后先 Hub 再单台 Agent，核对容器实际镜像、健康、非 root、工作进程二进制摘要。检查 `/api/version` 返回的 data.hash 为完整 RC，data.version 为兼容版本号，不用版本号单独判定。核实页面实际加载 Clarity、响应 no-store、无额外 HTTP Basic 挑战。分别检查访客、私有站点、退出、受限启动、缓存及显式 legacy=1 回退。对比普通窗口和全新浏览器，旧缓存不得返回敏感内容。
3. **G4 · 账户、隔离与监控。** 在测试账户验证密码登录、动态码缺失/错误/正确、限流、绑定取消与过期、会话撤销和退出后退。检查 owner、operator、viewer、disabled 四角色，直达未授权页仍拒绝。访客与登录者的公开预览范围相同。按节点比对私有指标、无样本与零值、拨测历史、任务变更与越权查询。两编辑者保存冲突必须重读。站点信息仅提交修改字段，记录旧值后恢复。
4. **G5 · 身份和工具。** 使用独立新节点和旧节点验证注册、一次性消费、迁移、首次 mTLS、旧身份拒绝、重连、续期、冻结、撤销及账本水位。按实际续期窗口取证，不调整系统时钟。按原 B–E 场景测本地执行身份、Helper、票据和能力。双窗独立连接，关一侧不影响另一侧；隐藏、换节点、撤权时旧连接释放。验证终端短期握手、审计与录制，授权根内文件传输校验摘要，根外拒绝，Docker 只操作授权沙箱。只授文件时不出现命令入口。
5. **G6 · Fabric。** 准备至少两个测试网络，明确选择非首项。核对拓扑、健康、快照、告警和专用工作台始终是同一网络。重复、失效 network 参数不得打开其他网络的操作目标。核对 ACL 增删、旧版本拒绝、重新预览和专用入口下发，逐节点独立检查内核状态与连通性。只在批准测试网络做换钥、成员移除、恢复和超时回滚。采样不足显示未知，确认告警不等于关闭，旧快照确认应冲突。禁止为验证发送真实通知。
6. **G7 · C2 与巡检。** Clarity 只读历史页打开时不得触发巡检写请求。另在专用工作台完成两成员前台正对照及隐藏窗口。前台 inspection、snapshots 的浏览器与独立代理各为 2、1，快照采样 2/2。隐藏跨过下轮时间至少 60 秒，两端各为 0、0。迟到预览、在途采样及延迟交付分别列。后台自然两轮只在单独批准的窗口临时解除暂停，完成即恢复，禁止用快照数量替代代理计数。
7. **G8 · 备份与回退。** 在可销毁副本分别记录下列四组结果。所有检查执行前先留存停写的同时间点分域备份。
   - **升级。** 旧版到 RC 前留取旧表结构及样本，核对 upgrade 归档的属主、0600 权限及库内仍为旧结构和样本，成功迁移后才更新版本。模拟快照目的地不可用，预期不执行迁移。不得在共享卷模拟故障。
   - **标准包。** 只用同实例、同 RC 的真实管理端导出包。同一隔离时间点留取公钥指纹、账本水位、录制回放结果、主库及本地指标样本。验证包不含密钥、账本和录制。恢复后再重启一次，复核上述项目、旧旁文件未混用、节点可重连。仅返回成功不能通过。
   - **失败。** 空库、非空损坏库、无关 SQLite、缺库、缺标记、损坏 ZIP 和越界条目分别验证上传拒绝且不覆盖已有待恢复包。独立副本预放无效输入验证启动拒绝、原库与输入保留。模拟中断标志应阻止启动，停机隔离并保全现场。禁止直接删标志或反复重启。
   - **完整恢复。** 用匹配的镜像、Agent、Helper 和独立分域备份验证授权、证书、账本、录制与测试节点连接。对照旧库与新水位不一致必须拒绝，禁止降低撤销水位。记录恢复耗时、恢复点及残留。标准包与自动快照均不替代分域备份。
8. **G9 · 收尾。** 按[清理规范](FABRIC-CLEANUP.md)逐项清点，撤销测试授权、身份、临时入口，核对遗留卷、档案、宿主网络和后台暂停状态。不得清除无归属资源。现场复验通过后仍需 Leo 单独批准试运行。

## 3. 停止与回传

版本不匹配、错绑、越权、意外外发或写入、凭据暴露、关键审计缺失、救援或回滚不可用，立即停止受影响操作，隔离并报告。不要自行开端口、重设账号、变更正式 CA 或把原日志推送到公共仓库。

按下表交付。单列每次失败、重试、未测原因和遗留风险。仅提交脱敏副本，节点使用别名，真实地址、UUID、会话句柄、认证头、二维码、令牌、私钥、完整配置和录制均不进入报告。

| 编号与子项 | UTC 起止 | 架构与版本 | 别名与角色 | 预期与实测 | 状态 | 脱敏证据索引 | 恢复与责任人 |
|---|---|---|---|---|---|---|---|
| G0–G9 分项填写 | 待填 | 待填 | 待填 | 待填 | NOT TESTED | 待填 | 待填 |

## 4. 开发侧构建证据 · 2027-01-02

本地独立 Colima 引擎，Docker 29.5.2，Go 1.26.12。arm64 原生、amd64 使用启用 Rosetta 的构建机。镜像用户 pierops。两个镜像分别与两种 Agent 清单交叉核对，要求 legacy 或通知开启的负对照均被拒绝。直接从导出归档校验 OCI 内容与 ELF 字段，两份 Hub 内置完整 RC 和兼容版本 0.0.1。Clarity HTML 的 SHA-256 均为 `6ade6f843281e93f470105cef99e1e477336a64da5d312bc7d9d0f86387b6066`。未运行镜像或交付二进制。独立构建时间、平台和镜像后端会影响摘要，以下仅对应本批次。

交付外包 `clarity-rc-dc321e80aa20.tar` 的 SHA-256 为 `c0fe32d70581bed3e23fffaf32647c790ba294071a1cdbc1d4d49e9dc1d99a7b`。**解压前先与此处独立核对**，解压后再将 BUNDLE 指向同名目录。若只收到目录，先独立核对根 SHA256SUMS 的摘要 `b487164ad24af4f0a21a6f3e740723c65d41fcd5843f1a7e0a33b3b7fb9cb43a`。摘要用于比对，交付通道也须可信。

| 文件 | SHA-256 |
|---|---|
| `hub-linux-amd64/BUILD.json` | `f6e0d6dd1e983ce92252ea386d7f822b32a1aaa44ab99065a89256c375e8192a` |
| `hub-linux-amd64/hub-linux-amd64.tar` | `b58666d1b11f63f00cb14acd46da777aa2c92e38c93ef6795406743aaed7738e` |
| `hub-linux-arm64/BUILD.json` | `0bef603d624afe0af8d2330ed7bd618c41567c201b60e6d44bfd079c931cf9e2` |
| `hub-linux-arm64/hub-linux-arm64.tar` | `a9c91c94a1f84f9f14eb5623c590c151aa94c3fbd40865d5064a38665d654114` |
| `linux/SHA256SUMS` | `6a59803783161519817abc96a9905c95d11845d6d34f371e36fa2cd36e724324` |
| `linux/pierops-acceptance-dc321e80aa20-linux-amd64.tar.gz` | `bdce9b0cb7751e411c934c6e4a3e58ed5fc476916e185dd81e7a661bcb22f362` |
| `linux/pierops-acceptance-dc321e80aa20-linux-arm64.tar.gz` | `862df95d550a7e919b6dfcc5b66cfc2b5106453b4db75a3b81845d2abd1b5aa3` |

| Linux 架构 | 对象 | SHA-256 |
|---|---|---|
| amd64 | OCI 索引 | `f252603ccd0f7362a2691d2655d230f5eee3b39a837fed5747bea058a17f7989` |
| amd64 | 镜像配置 | `8e58ede928a93739144621d355c5603281a85d31ed9601c3080b4738b88395c2` |
| amd64 | Hub | `be0e874e628556da5b6a4e5af4364702ab9e79c30ebe24f00d5dcdb70483e2db` |
| amd64 | pierops-config | `e0ec0d335657d1e1250685848c0b3f11f28605f06b9e50456a179a572ce0001e` |
| amd64 | Agent | `7d0719ab79c3b6ba67aaad013792656d709bd49f6f7f9ac0b91be8885e78e28a` |
| amd64 | Helper | `61e29ce89a00d66d06c2bd8c8734fb6441988ba1884926cb08dd6442e34bc69a` |
| arm64 | OCI 索引 | `f2d278cef5eee3839646a8c93aa0332c2b163842a67f07153f6f983d7d40b7b6` |
| arm64 | 镜像配置 | `f7199ca5bd10bce28586c0f4662b38a0219e2481958e090b780fe27494b94484` |
| arm64 | Hub | `65404b0a9e9bc13983470d4990a4b08a1e3ae4fc406962353086eb2d75b67b55` |
| arm64 | pierops-config | `a58d09ff11bcbf4b7a78f75ba15583086ed4046521644c421f39d82f3d989294` |
| arm64 | Agent | `a6ab759e1508870482b5ab5a1d3ec5bce64d5ea1d23140bf022d9506cd037796` |
| arm64 | Helper | `9aeb4b8db8d9f49d0e43d817335a37870af8e3323ce5dcd6967fadd5cb53d5cb` |
