# PierOps RC1 补测 R7：三节点 Linux netns 回归

- 基线：`929e07dd7f93a5c58a87a4526f14eb5e1e9d0cbd`（本地检出 HEAD 一致，`git status` 干净，未改代码、未提交）
- 时间：2026-12-28 16:57–17:01 UTC
- 判定：**PASS**（在候选环境 (2) hkstu 上原样执行脚本，退出码 0，无跳过项）
- 背景：`RC1-FINAL-2026-12-28.md` R7 行记 netns 回归现场 BLOCKED（本地缺 wg/内核模块，候选节点无 Go）；本补测关闭该子项。R7 其余未测项（C2 浏览器、改坏后 patrol disable）不在本子项范围。

## 入口核对

- `repo/scripts/test-fabric-netns.sh`：`cd agent && GOWORK=off go test -tags=integration -v -count=1 ./internal/nethelper -run TestLinuxNetnsThreeNodeStarFabric`；注释要求 root（CAP_NET_ADMIN）、iproute2、wireguard-tools、nftables、python3、Go 1.26+。
- `Makefile` 无 netns/fabric 专用 target（仅 test-race/ui-check 等涉及 fabric 包名），脚本即唯一入口。
- 测试本体 `agent/internal/nethelper/linux_netns_integration_test.go`：非 root 或缺 `ip`/`wg`/`nft`/`ping` 时 `t.Skip`，故判定须确认无 SKIP。

## 候选环境 (1) 本地 VM：BLOCKED（证据）

- uid=0，Go 1.26.0 在 `~/workspace/tools/go/bin`；`ip`/`nft`/`ping`/`python3` 有，`wg` 缺失。
- `ip netns add p101-probe` → `setns: Operation not permitted`（exit 1）；`ip link add … type bridge` → `RTNETLINK answers: Operation not permitted`。
- `unshare -Urn` 下 bridge 与 wireguard 均 `Error: Unknown device type`；`unshare -Urnmpf` 可 mount tmpfs 到 `/run/netns`，但命名 netns 仍 setns EPERM。
- 无 `/lib/modules` 目录，`modprobe wireguard` → `Module wireguard not found`。内核模块面缺失，用户态装 wg 工具也无法补，故本地不可跑，未做系统配置改动。探针 netns 已删除。

## 候选环境 (2) hkstu：执行环境

- Debian 12，内核 6.1.0-54-cloud-amd64，2 vCPU，内存 853MB（可用约 234–247MB）+ swap 1023MB，磁盘可用约 57GB；sudo 免密。
- 已有：iproute2 6.1.0、`wg`（wireguard-tools 1.0.20210914）、`/usr/sbin/nft`（nftables 1.0.6，包已装，只是普通用户 PATH 无 sbin）、ping、python3；`wireguard`、`nf_tables` 内核模块已加载。缺 Go（apt 最高 1.23 < 要求的 1.26）。
- 探针（root，事后全删）：`ip netns add/exec`、netns 内 lo up、wireguard 设备、bridge、veth peer 入 netns 均成功；`bridge`/`veth` 模块因此自动加载。
- 准备方式（零 apt 安装）：本地 tar 经 SSH（unset 全部代理变量）传仓库副本（排除 `.git`）与本地 Go 1.26.0 工具链到 hkstu 用户目录 `~/p101-retest/` 解压；模块依赖由 `go test` 按 go.mod 在线下载到该目录内缓存。
- 一致性：远端 `scripts/test-fabric-netns.sh` SHA-256 `ce4eb35e…f947e4`、`linux_netns_integration_test.go` SHA-256 `8e7f85a5…bad2`，与本地基线逐字一致。

## 执行命令与结果

```sh
# hkstu，~/p101-retest/repo 内
sudo env HOME=~/p101-retest/home GOPATH=~/p101-retest/home/go \
  GOCACHE=~/p101-retest/home/.cache/go-build GOMODCACHE=~/p101-retest/home/go/pkg/mod \
  CGO_ENABLED=0 GOMEMLIMIT=600MiB \
  PATH=~/p101-retest/goroot-parent/go/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
  timeout 840 sh scripts/test-fabric-netns.sh
```

脚本与判定逻辑未改；环境变量仅定位工具链/缓存并限内存（CGO 关与候选包构建一致）。单次运行，墙钟约 49s（含编译与模块下载）。

- 退出码：**0**
- 关键输出：`--- PASS: TestLinuxNetnsThreeNodeStarFabric (23.89s)` / `PASS` / `ok github.com/komari-monitor/komari-agent/internal/nethelper 23.898s`
- 跳过项：无（日志 36 行，SKIP 计数 0；root 与四件套二进制齐备，未触发 `t.Skip`）
- 全量日志（测试公钥已脱敏）：`evidence/RETEST-R7-NETNS.log`

PASS 实际覆盖（测试内断言全过）：三 netns + bridge underlay 连通；三节点本地 keygen 且私钥 0600；预置未托管 `pf1` 的 stage/apply/rollback 均被拒且原接口无损；rev1 空 ACL 默认拒绝 ICMP、策略路由表 51820 就位且 main 表无污染、managed inspection（revision/peers/forwarding）正确；rev2 ACL 放行后 spoke→core 与 spoke→spoke ICMP、TCP 18080、UDP 18081 通，hub 侧两 spoke 真实 WireGuard 握手；TCP 18082 活监听下 ACL 拒绝（rev2）→放行（rev3）→撤销（rev4）→再放行（rev5）；rev6 移除 sp2 peer 后 hub 无该 peer 且不可达；sp1 密钥轮换 rev7 后握手与 ICMP 恢复；rev8 未确认 apply 后 helper 崩溃、等 11s 超时重启自动回滚到已提交地址且连通恢复；hub nftables 表 `inet pierops_fabric_pf0` 规则与 ACL 一致（日志留存）。

## 清理与残留（供 R9）

- 测试自清理复查：`ip netns list` 空，无 `br-p101`/`veth-*`/`pf0` 链路，宿主无 `inet pierops_fabric_pf0` 表，无 `/tmp/p101-*`。
- `~/p101-retest`（仓库副本、Go 工具链、模块/构建缓存、日志）已 `sudo rm -rf` 删除并复查不存在；磁盘用量回到补测前（3.8G/63G）。
- **未安装任何 apt 包**，R9 无包清理项。
- 唯一残留：探针触发自动加载的 `bridge`、`veth` 内核模块仍在加载状态（探针时引用计数 0），未卸载；属无害常驻，如 R9 要极致还原可 `rmmod`（若届时仍无人引用）。
- 未触碰 hk2/alice-hkg（hkstu 已成功，无需顺延），未碰 M01/M02/M04/hk1/M03/M05，未动任何现网服务。

## 结论

R7 netns 三节点回归子项：**PASS**。基线 929e07d 的 Fabric net-helper 在真实内核 netns/WireGuard/nftables 下完成星型三节点全生命周期断言，退出码 0、零跳过。RC1 报告中该子项 BLOCKED 可关闭；CORE-PILOT 第一关其余阻塞（R8、C2、M03/M05 清理等）不受本补测影响。
