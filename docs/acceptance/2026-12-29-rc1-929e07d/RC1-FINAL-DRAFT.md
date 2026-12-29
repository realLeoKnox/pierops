# PierOps RC1 验收报告（脱敏草稿）

- 基线：929e07dd7f93a5c58a87a4526f14eb5e1e9d0cbd
- 环境：隔离 Hub（M03）+ A=hk2 / B=alice-hkg / C=hkstu / D=M05 arm64；未部署现网、未合并、未发真实通知、未碰 M01/M02/M04/hk1。
- 身份别名：rc1-owner / rc1-operator / rc1-viewer；节点只用 A/B/C/D 别名。

## 判定汇总（草稿，待巡检第二轮与收尾后定稿）

| 编号 | 判定 | 要点 |
|---|---|---|
| R0 | PASS（附偏差） | Agent amd64/arm64 包 SHA256SUMS 全过；arm64 Hub candidate 精确流程 PASS；amd64 Hub 镜像在 M03 因 967MB 内存前端构建 OOM，改用 arm64 预构建前端（架构无关）+ amd64 后端/最终阶段构建，manifest verify 过、镜像 linux/amd64、user=pierops、notifications=false、revision=929e07d。精确 `make hub-candidate` 在 M03 为 BLOCKED（OOM），不宣称其 PASS。 |
| R1 | PASS | A/B/C/D 注册、mTLS 连接、identity mtls_only/integrity_ok；已消费 token 重放 401；A 受控停启后断连/重连（connections None→mtls）。旧身份迁移/legacy 对照未测。 |
| R2 | PASS | operator 在 A 执行非 root、退出码透传；无 2FA 401；viewer 执行 403；A+B 混合与重复 A 均 403 且无部分执行；撤 command.read 后可执行不可读结果，恢复后可读；审计有拒绝记录。 |
| R3 | PASS（核心） | 终端 marker+id（uid=pierops）、resize 已发送；撤 terminal.open 后约 2.7s 断开、重连 403、viewer 403；录制列表/详情可回放且含 marker。录制目录故障、登录会话撤销、request_id 恢复未测。部署发现：执行用户需 home 且 shell 非 nologin，否则 exec/terminal 失败。 |
| R4 | PASS（附发现） | 测试根内上传/列表/下载 SHA 一致、删除仅测试文件；viewer 写拒；根外 list 拒；symlink 逃逸 list/download 均拒（path escapes）；跨节点 B list 拒；审计事件不含测试路径。发现：根外 download 与 symlink download 返回 502 而非 403（内容未泄露，状态语义待修）。 |
| R5 | PASS（只读/拒绝） | D arm64 Docker info/containers/stats/logs 只读过；viewer 写 403、无 2FA 401、错确认 400、本地 docker_write 关闭时正确确认仍 403 且未动作业务容器。一次性容器写操作未测（不在批准清单内）。 |
| R6 | PASS（本地+现场部分） | 本地 TestFormalHubAgentProvisioning PASS（241s，续期/重启/过期恢复/回滚/信任轮换）；现场 C freeze→suspended 断连、resume→mtls_only 重连；一次性身份 revoke-node 后 resume/freeze 均 409、证书 revoked。现场真实续期（72h 证书）未观察；配置下发未启用，保持关闭。 |
| R7 | 待定稿 | 单成员/未就绪 patrol 422、暂停时 423；三节点 keygen/ACL/plan ready、错 digest 409、apply committed revision 23；pf0/AllowedIPs/握手/规则表/nft 均核对；spoke→core、spoke→spoke ping 通，TCP 放行端口 200、未放行端口阻断；inspection 三成员 200、snapshot 3/3；patrol 第一轮 partial 2/3（与 C freeze 时间重叠）。第二轮、失成员后禁用、C2 浏览器证据、netns 回归待补/判定。 |
| R8 | BLOCKED | 隔离恢复执行被安全检查移除，未继续该具体操作；仅完成 API 备份快照下载（zip 含 komari.db/metrics.db，SHA 已登记在受限状态）。旧库水位不一致拒绝信任与兼容恢复未在现场证明。 |
| R9 | 待定稿 | 见收尾记录；M03/M05 根级清理受凭据通道限制可能 BLOCKED，须 Leo/父代理安排。 |

## 失败/发现复现要点

1. M03 967MB 内存跑前端构建 OOM（V8 heap），swap 与 docker memory 参数不能抬高 V8 上限。
2. 执行用户 pierops 无 home / nologin shell 时 exec 报 chdir 失败、terminal 立即退出；MOTD 文案仍称以 root 执行（实际 pierops）。
3. 文件根外/symlink download 返回 502（应为 403 类），内容未泄露。
4. patrol POST 拒绝 Authorization 头，网关 Basic Auth 与之冲突；验收改走回环直连端口。
5. helper allowed_uids 配置错误时 keygen 502 unauthorized unix socket peer，修正后正常。

## CORE-PILOT 第一关

R8 未证明、C2/netns 未完成前，不建议进入生产试点；即使其余项通过，也只提交审查，等待负责人单独批准下一阶段。
