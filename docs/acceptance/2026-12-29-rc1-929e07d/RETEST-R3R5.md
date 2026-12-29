# PierOps RC1 补测 R3 录制故障 / R5 Docker 写（脱敏）

- 基线：`929e07dd7f93a5c58a87a4526f14eb5e1e9d0cbd`
- 时间：2026-12-28 17:27–17:35 UTC
- 环境：隔离 Hub 在 M03（宿主通道改 env 重启隔离 Hub，未碰现网）；A=hk2 retest 节点；D=M05 arm64 retest 节点。凭据经安全通道使用、未落盘入日志。

## R3 录制目录故障：PASS

1. 正对照：operator 终端连接 A，marker 回显正常，审计 `terminal.open allowed`。
2. 注入：`compose.rc1.yaml` 备份后加 `PIEROPS_RECORDING_DIR=/nonexistent-rc1/rec`，以全套 compose 文件（compose.yaml + gateway + mtls + rc1）重建隔离 Hub，healthy。
3. 故障下终端：WS 握手拿到 request_id 后，marker 输入无回显、连接被关闭（WebSocketConnectionClosed）；审计 `terminal.open error recording_start_failed`（17:28:25Z）。录制失败时未继续交互，符合任务书。
4. 恢复：还原 compose.rc1.yaml 并重建 Hub，healthy；终端 marker 回显恢复正常。
注：首次仅用两份 compose 文件重建时因网关端口冲突失败，已改用全套文件；隔离 Hub 本身未受损。

## R5 Docker 一次性容器写成功路径：PASS

1. D 重新注册（新 UUID，mtls，证书至 2026-12-31），agent 本机开启 `enable_docker_write`；operator 获 D 的 docker.read/write 授权（测后恢复原授权）。
2. M05 上建可销毁容器 `rc1-disposable`（alpine sleep），Hub API 列表可见、state=running。
3. operator 带 2FA + confirm 短 ID 依次执行：stop 200（state→exited）、start 200（→running）、restart 200（→running），回执含 action/id/status=ok 与目标一致。
4. 一次性容器已删除复查无残留；业务容器未动。alpine:3.21 镜像为本轮拉取，R9 清理时可删。
