# PierOps 开发日志

本文件按开发步骤追加，记录**实际完成**的工作、验证证据和边界。日志中的日期采用项目本地时区（Asia/Taipei）。敏感凭据和节点信息不得写入。

## 2026-09-27 · 001 · 建立独立项目基线

- **目标：** 用成熟的 Komari 组件搭出可继续开发的 Hub–Agent 项目，不改动同级原仓库。
- **改动：** 创建 `pierops/`；从本地 `komari` 复制 Hub `9812acf`，从本地 `komari-agent` 复制 Agent `828afaf`，引入 Komari Web UI `0321789`；建立 `hub/`、`agent/`、`frontend/`、`docs/`、`scripts/`、`go.work`、`Makefile` 和项目 Git 仓库。来源记录见 `docs/UPSTREAM.md`。
- **决定：** 暂时保留上游 Go 模块路径和 v2 协议结构，先验证可构建基线。前端源码的对外分发授权还需核对；仓库快照未见独立 LICENSE 文件。
- **验证：** 比对两份同级原仓库的 Git 状态，均未产生修改；项目初始提交为 `87bdde5`。
- **边界：** 此时尚未实现 PierOps 专属权限、审计或 Docker 能力。

## 2026-09-27 · 002 · 统一构建与安全默认值

- **目标：** 让项目可从统一入口构建，并避免开发版 Agent 自动被原版覆盖。
- **改动：** `scripts/build-frontend.sh` 将 Web UI 打包为 Hub 可嵌入的 `dist.tar.zst`；`Makefile` 构建 Hub 和 Agent；本地启动脚本让 Hub 默认监听 `127.0.0.1:25774`，让 Agent 默认关闭 Web 控制和上游自动更新。Agent 程序自身也默认关闭上游自动更新，并在关闭时拒绝远程版本切换；能力上报按开关调整。默认站点名、命令帮助和页面元数据改为 PierOps。
- **决定：** 在统一授权层完成前，开发启动入口默认只启用监控；终端/文件能力仅显式开启验证。保持功能开关清楚，不把它等同于已完成细粒度权限控制。
- **验证：** 前端打包成功；Hub 与 Agent 均编译成 `bin/pierops-hub`、`bin/pierops-agent`；二进制帮助输出显示 PierOps 名称；打包后的 HTML 标题为 `PierOps`。这些产物不纳入 Git。
- **对应提交：** `87bdde5`。

## 2026-09-27 · 003 · 本地验证与环境限制

- **目标：** 确认架构基线能启动，并明确测试覆盖范围。
- **验证：** 在临时目录启动 Hub，访问 `/` 和 `/ping` 均按首次安装流程重定向到 `/install`；`/install` 返回 HTTP 200 和 HTML。`make test` 的 Hub v2 协议、连接、文件传输测试通过；Agent 的本地文件、任务及终端测试通过。
- **失败与处理：** Agent 上游测试全集包含外部 ping 和原始 ICMP socket 测试，在当前环境因目标不可达或权限不足失败；项目默认 `make test` 排除了这类依赖外部网络的用例。首次运行本地监听测试时沙箱禁止端口绑定，改在允许本机监听的环境重跑。
- **边界：** 尚未用真实 VPS/Agent token 完成端到端连接；未测试生产部署、Docker 或权限隔离。
- **对应提交：** `87bdde5`。

## 2026-09-27 · 004 · 固化逐步记录规则

- **目标：** 让后续每个可审查的开发步骤都有持续记录。
- **改动：** 新增项目级 `AGENTS.md`，要求每步更新本日志，记录实际验证、问题、边界和提交；在 `README.md` 加入日志入口。
- **验证：** 检查日志已覆盖初始架构、构建和隔离验证，且不包含凭据。
- **对应提交：** 本次提交。

## 2026-09-27 · 005 · 确定后续执行路线

- **目标：** 将公开发布、Hub Docker 运行、权限、Agent 本地约束和 Docker 只读能力排成可验收阶段。
- **改动：** 新增 `docs/ROADMAP.md`，明确 M0–M5 的范围、交付物、测试关口与用户验证节点；`README.md` 加入入口。
- **决定：** M0 先处理公开仓库卫生与 Hub 容器运行；节点 Docker 信息留在 M3，由 Agent 读取，Hub 容器不接触宿主 Docker socket。
- **验证：** 对照当前项目目录、已有构建入口和用户新增的 Hub Docker 要求审阅计划；计划本身尚不代表功能完成。
- **边界：** 工期为粗估；真实 VPS 与 Docker 部署结果仍需在 M0 实施后核验。
- **对应提交：** 本次提交。

## 2026-09-27 · 006 · Hub Docker 运行与公开仓库清理

- **目标：** 让 Hub 能由 Docker/Compose 运行，并准备只含可公开内容的 Git 历史。
- **改动：** 新增 `Dockerfile.hub`、`compose.yaml`、`.dockerignore`、固定 Web UI 版本获取脚本及公开仓库检查脚本；调整构建入口、忽略规则、README 和来源记录。Web UI 本地副本继续用于开发，但不进入公开 Git；Hub 默认绑定主机回环地址，容器以 `pierops` 用户运行，数据库使用命名卷。
- **决定：** Hub 容器不挂宿主 Docker socket；节点 Docker 信息待 M3 由 Agent 本机读取。Web UI 快照未见独立许可文件，公开仓库仅记录来源和固定 commit，公开分发带前端的镜像前仍须确认授权。
- **验证：** `docker compose config --quiet`、前端构建、全新 Docker 多阶段镜像构建通过；隔离 Compose 项目 `pierops-test` 运行后容器健康，`/` 返回 307 跳转安装页，`/install` 返回 200；进程用户为 `pierops`，`/app/data/komari.db` 已生成。容器重启后数据库仍在，HTTP 短暂不可用，随后安装页恢复 200 且健康检查通过。`make check-public` 对新公开树通过。构建环境曾因隔离 Colima VM 的 DNS 配置损坏失败，仅修复该测试 VM 的解析配置后重试成功。再次执行 `make test` 时默认沙箱无法写 Go 缓存；放开缓存后依赖下载长时间无进展，停止本轮重跑。此前架构基线的相同 Go 源码测试已通过，本轮未修改 Go 源码。
- **边界：** 尚未在真实 VPS 上验证；未创建管理员账户或连接真实 Agent。公开 GitHub 仓库与推送需在历史清理、安全检查后完成。
- **对应提交：** 本次提交。

### 公开历史更正

001–005 条中的旧提交号属于本地搭建历史，其中曾收录 Web UI 快照；该历史仅保存在本机忽略目录 `.local/backups/` 的 Git 备份中，不作为公开分支发布。公开分支从经过清理的当前文件重新建立，001–005 的开发过程继续由本日志记录。

## 2026-09-27 · 007 · 发布公开 GitHub 仓库

- **目标：** 发布可供用户在 VPS 上拉取并构建的 PierOps 源码。
- **改动：** 在 `realLeoKnox` 账号下建立公开仓库 `pierops`，将清理后的本地 `main` 推送到 `origin/main`；本地远端设为 `https://github.com/realLeoKnox/pierops.git`。
- **验证：** GitHub 仓库元数据返回 `visibility=public`、默认分支 `main`；`git ls-remote --heads origin main` 与本地提交 `c17536f5f22c359f7742b65362220f2058b44a20` 一致。推送前后 `make check-public` 对当前跟踪树及可达提交通过，工作区干净。
- **边界：** 本次只发布源码，没有发布容器镜像或部署到真实 VPS；Web UI 上游源码未纳入仓库，带前端镜像的公开分发授权仍需确认。用户的上线验证结果待记录。
- **对应提交：** 本次提交。

## 2026-09-27 · 008 · 修正公开 README 导航

- **目标：** 让公开仓库读者能直接找到完整计划。
- **改动：** 将 README 中指向本机上一层目录文档的描述改为仓库内的架构与阶段计划链接。
- **验证：** 检查两个目标文件均在公开 Git 树中；`make check-public` 通过。
- **边界：** 不改变运行行为。
- **对应提交：** 本次提交。

## 2026-10-03 · 009 · M1 授权核心与运维入口

- **目标：** 按用户最新指示暂缓真实 VPS 验收，继续实现用户—节点—动作授权。
- **改动：** 新增 `hub/internal/access`、账户角色、精确节点动作授权表和结构化审计表；接入管理 REST、直接/批量 RPC、WebSocket、终端和文件入口。增加受限用户创建与完整策略替换 API，新增账户密码使用 bcrypt。保留原安装账户 owner 权限，全局 API Key 仍为 owner，受限用户不能管理平台、读取 Agent token 或修改 owner。更新授权文档、阶段状态与本地测试入口。
- **关键决定：** 批量命令在创建任务前检查全部目标；用户不能进入 Agent 的终端、文件数据和上报入口；长期 RPC 连接每次重新检查身份；终端每次输入及空闲五秒周期检查授权。上传续传绑定用户，预览令牌在下载时重新校验原身份。策略与审计快照在同一事务保存；允许操作的审计落库失败时拒绝派发。
- **验证：** Hub 本地编译通过。临时数据库和本机测试服务中的授权核心、REST/RPC/WS 入口、迁移兼容和既有上传/恢复用例通过；覆盖跨节点拒绝、viewer 写操作拒绝、策略撤销、过期会话、API Key 轮换、批量目标预检查和位置参数。`git diff --check` 通过。
- **失败与处理：** 检查发现 SQLite 中不同偏移时区的时间字符串会导致过期比较不准确，改为读取会话后由 Go 时间类型比较；WebSocket 用例首次握手因缺少同源 Origin 被拒绝，补充真实同源请求头后通过，保留 Origin 防护。
- **边界：** 用户暂缓真实 VPS/Agent 验收；未做真实远程终端与文件的端到端运行。公开监控仍由站点公开/私有配置控制，单次文件流执行中暂不撤销；受限账户的完整运维界面与 Agent 本地约束仍需继续开发。下一步加入 owner 授权管理页。
- **对应提交：** 本次提交。

## 2026-10-03 · 010 · M1 账户与节点授权管理页

- **目标：** 让 owner 在 Hub 中直接创建受限账户、配置节点动作并查看近期授权记录。
- **改动：** 新增 `hub/web/platform/` 嵌入式中文管理页，入口为 `/api/admin/access/ui`；支持 viewer/operator/disabled、逐节点动作、可选二次验证码与近期审计。页面和脚本均由 owner 权限保护。README 和授权文档增加使用入口，路线文档更新 M1 进度与 M2 实施顺序。
- **关键决定：** 页面独立嵌入 Go Hub，无新增前端构建依赖；使用文本节点渲染外部内容，限制 CSP，禁止缓存；owner 不可在此页面降权。策略尚未成功读取时禁止保存，提交使用完整授权列表；成功后清除初始密码和二次验证码。Docker 动作仅为预留权限，不表示已实现 Docker 读取。
- **验证：** Hub 编译通过，页面脚本语法检查通过；本地路由授权回归通过，新增 owner 创建 viewer、bcrypt 登录、停用后拒绝登录和账户响应无密码字段的流程检查。使用忽略目录中的临时预览服务及虚构节点检查页面外观，确认 viewer 的终端、文件写入与执行命令选项禁用；预览服务与临时浏览器页已关闭。
- **边界：** 预览使用虚构数据，不代表真实 Hub/Agent 端到端运行；本轮没有重建 Docker 镜像或执行 VPS 验收。现有 Komari 运维页面尚未按受限账户重组，完整受限操作界面后续补齐。下一阶段为 Agent 本地能力、文件目录边界和短期操作票据。
- **对应提交：** 本次提交；授权核心前序提交为 `dd3ae61`。

## 2026-10-03 · 011 · M2 Agent 本地能力、目录与执行身份

- **目标：** 独立于 Hub 用户授权，在节点本机限制可以执行的操作和文件目录。
- **改动：** 增加默认关闭的文件读/写、终端和命令能力及本机配置；所有远程文件操作改用固定 `os.Root` 句柄，包括搜索、复制、HTTP 流及上传分片。Unix 终端/命令要求非 root 执行用户，子进程只继承基础环境；远程命令日志不再输出命令内容。构建版本统一为 Go 1.25，增加 Agent 策略说明。
- **关键决定：** 拒绝文件系统根目录、逃逸符号链接、特殊文件写入、允许目录本身删除和跨根移动；禁用远程 chown。上传 ID 限制字符与长度。复制暂不保留时间戳，避免路径式时间设置的符号链接竞争。总关闭开关优先于独立能力，Hub 不能修改本机策略。环境变量支持明确的 false，修复原布尔配置只能设 true 的行为。
- **验证：** Agent 本地编译通过；隔离临时目录中的符号链接逃逸、根删除、固定句柄、执行身份/环境和既有文件传输回归通过。初次离线构建缺少 Agent 依赖，下载公开 Go 模块后编译成功。没有连接真实节点或改变本机用户。
- **边界：** 文件管理仍以 Agent 身份读写；终端/命令仅受指定执行用户的系统权限约束，不是完整进程沙箱。Windows 受控执行暂不开放。短期票据、Hub 兼容门禁和断线恢复处理为下一步；本条暂未接入。
- **对应提交：** 本次提交。

## 2026-10-03 · 012 · M2 操作票据、兼容门禁与断线队列

- **目标：** 将 Hub 授权结果绑定到 Agent 的单次请求，拒绝无票据、过期、替换参数和重放，并阻止旧 Agent 接收运维操作。
- **改动：** Hub/Agent 增加一致的签名票据协议；用节点现有 token 作为 HMAC 密钥，绑定用户、节点、动作、请求和参数摘要。Agent 统一接收入口在启动操作前消费票据。Hub 按认证报告的 M2 能力派发，终端、命令和文件全部进入签发路径；批量命令签发全部成功后才创建任务。WS 重连清除旧声明，队列重新检查身份、当前签名、节点能力，文件超时/取消清理尚未发送的操作。禁止上游自动更新及远程版本替换。
- **关键决定：** 有效期 90 秒；重放记录不淘汰未过期条目，满容量拒绝；进程重启拒绝启动前签发票据，不自动重跑。后台上传取消使用显式内部身份，外部缺失身份不会自动升级为内部调用。token 轮换及撤权使待发队列项失效。
- **验证：** Hub/Agent 编译通过；双端协议检查覆盖参数替换、错节点/错密钥、过期、未来时间、重启边界与并发重放。Agent 实际接收器配合临时目录/本机回传服务验证有效创建、重复不执行、无票据拒绝、签名有效但路径越界拒绝、能力关闭拒绝。Hub 队列检查覆盖旧节点、能力错配、撤权后重新授权不复活旧队列、取消和 token 轮换；M1 路由及文件回归通过。
- **失败与处理：** 首次 Hub 构建发现 `web/agent` 引用客户端业务包造成上游 utils 导入环，改为授权层与最小数据库模型读取；Agent 的报告原为 JSON 字节与匿名运维参数，增加一致参数类型并在现有报告中附加策略声明。重连后的排队消息改为等待新报告后发送。
- **边界：** HMAC 依赖节点 token 保密，不能抵御已控制 Hub/节点的攻击者；本机目录及能力仍独立检查。票据过期不取消已开始的操作；结果丢失需检查目标状态，不代表未执行。真实 Linux 用户切换、PTY 与 VPS 运行仍未验收，本轮未重建 Docker 镜像。
- **对应提交：** 本次提交；M2 本地策略前序提交 `23a7039`。

## 2026-10-03 · 013 · M2 重启边界补强

- **目标：** 避免节点系统时钟回拨时，仅依赖启动时间的旧票据拒绝规则失效。
- **改动：** Agent 每次启动生成随机会话标识，并在认证报告中声明；Hub 将该标识写入签名票据。Agent 消费时同时校验签名、有效期、启动时间和当前会话；Hub 也拒绝旧会话的排队票据。
- **关键决定：** 会话标识不是秘密，但必须包含在签名中，不能由未经签名的参数替换。重放保护不以磁盘凭据或缓存持久化为前提；进程重启意味着重新发起未完成操作。
- **验证：** 针对时钟回拨构造重启场景，旧会话票据仍被拒绝；双端票据、Agent 接收器与 Hub 队列检查通过。真实系统时间未修改。
- **边界：** 时钟仍需同步以保证正常有效期判断；会话标识不取消已经开始的命令。
- **对应提交：** 本次提交。

## 2026-10-03 · 014 · M2 Linux 开发包与升级说明

- **目标：** 提供可交付的 Linux Agent 产物及后续上线验收所需的配置说明，维持 Hub 的 Docker 构建支持。
- **改动：** 新增 `make agent-linux`、双架构打包脚本、纯占位配置和普通用户 systemd 示例；包内附源码提交、策略说明、MIT 许可与校验和。更新 README、架构与阶段状态。补充终端未开启/旧 Agent 的明确提示、文件能力不匹配和授权拒绝的非网关错误响应；有效期检查采用进程已观察时间的上界，防止同进程缓存清理后时钟回拨复活旧票据。
- **验证：** Linux amd64/arm64 静态交叉编译成功；检查 ELF 架构、压缩包文件集合、占位 token、SHA-256 和源码标识（Agent 源码 `29e8670`）。原生 Hub/Agent 也编译通过；同进程前进、清理缓存、回拨的重放场景被拒绝。打包脚本语法检查通过；Linux 首次离线构建缺少 numcpus 模块，下载公开依赖后完成。
- **关键决定：** 产物保存在忽略的 `bin/releases/`，不推送二进制或真实配置；打包要求 Agent 源码已提交。systemd 示例用于监控/只读文件，不自动安装、不改变当前机器的用户或服务。用户启用终端/写操作时需审查运行身份与目录权限。
- **边界：** 交叉编译和归档核查不等于真实 Linux 运行；本轮未安装服务、未连接 VPS、未重建/发布 Hub 镜像。Hub Dockerfile 继续采用 Go 1.25，数据卷和无 Docker socket 的运行方式保持兼容。下一阶段为 M3 Docker 只读适配器。
- **对应提交：** 本次提交。

## 2026-11-11 · 015 · P0 接手基线：全量测试、根目录 CI 与路线调整

- **目标：** Claude 接手开发（Codex 暂时退出）。让测试在 Linux 上可完整运行并由 CI 自动执行，记录接手后的阶段顺序。
- **改动：**
  - `Makefile`：`test` 由按名称正则挑选改为两个模块全量 `go test ./...`；新增 `stub-frontend`、`vet`、`fmt-check`、`protocol-check`、`vuln`。
  - `hub/internal/stubfrontend`：生成仅供测试和静态检查使用的占位前端包；已有前端包时不覆盖。
  - `agent/server/testenv_test.go` 及 `task_test.go`、`task_exec_test.go`：外网 ping 测试改为 `PIEROPS_NETWORK_TESTS=1` 时才运行；命令执行测试在 root 下跳过。
  - `.github/workflows/ci.yml`：推送 `main` 与 PR 时运行公开仓库检查、格式、票据一致性、vet、全量测试；漏洞扫描为独立的非阻塞任务。
  - `docs/ROADMAP.md`、`README.md`：加入 P0–P6 执行顺序和新的测试说明。
  - `.gitignore`：忽略 Hub 包测试在 `hub/web/*/data/` 生成的目录。
- **关键决定：**
  - Hub 有 24 个包因 `go:embed` 需要 `defaultTheme/dist.tar.zst` 而无法在未构建前端时编译，此前的正则挑选正是绕开了它们。用占位包解决，而不是让测试依赖 Node.js 和上游前端源码；占位包位于已被 Git 与 Docker 构建忽略的目录，发布构建仍由 `scripts/build-frontend.sh` 生成真实前端。
  - 上游有 12 个文件不符合 gofmt。为保持日后同步上游时差异可审，不重排这些文件；`fmt-check` 只覆盖 PierOps 自有的包。
  - 双端 `ticket.go` 与其测试是有意保留的两份副本，CI 用逐字节比较防止漂移。
  - 上游的 `hub/.github`、`agent/.github` 不在仓库根目录，GitHub 不会执行，本次未改动。
- **验证（Linux amd64，Go 1.25.0，云端容器，root 用户）：**
  - 修改前的全量结果：Agent `server` 包 5 项失败（3 项外网 ping；2 项命令执行因测试以 root 为执行用户被本地策略拒绝）；Hub 24 个包 setup failed（缺少嵌入的前端包）。
  - 修改后：`make test` 两个模块全部通过；`make vet`（含 Agent 的 `GOOS=windows`）无告警；`make fmt-check`、`make protocol-check`、`make check-public` 通过。
  - 另建普通用户运行 Agent `server` 与 `localpolicy` 测试二进制：全部通过，其中两项命令执行测试实际执行并通过（非跳过）。
  - CI 工作流在本条记录撰写时尚未在 GitHub 上运行过，结果待推送后确认。
- **发现但未在本步处理：**
  - `govulncheck` 报告可达的已知漏洞：Hub 8 项，来自 `golang.org/x/net@v0.41.0`、`golang.org/x/text@v0.33.0`、`github.com/klauspost/compress@v1.17.11`；Agent 2 项，来自 `golang.org/x/net@v0.38.0`、`golang.org/x/text@v0.26.0`。依赖升级作为 P0 的下一步单独提交，完成后把 CI 的漏洞扫描改为阻塞。
  - Hub `pkg/jsruntime` 的 `TestChildProcessPermissionAndExecution` 在一次全量并行运行中失败过一次，之后单独重复 8 次及两次全量运行均通过，原因未查明。该包计划在 P3 默认关闭。
  - 接手评估时提到的“票据测试一行塞满”经核对不成立：仓库内的文件已经过 gofmt，可正常审阅，未做改动。
- **边界：** 以上均为容器内验证，不是真实节点运行；root 切换到指定用户、PTY 与 systemd 行为仍属 P1 实机验收。占位前端只证明 Hub 可编译和测试，不代表真实前端已构建。
- **对应提交：** 本次提交。

## 2026-11-11 · 016 · 修复 CI 首次运行暴露的文件模式缺陷

- **目标：** 015 推送后 CI 首次运行（run 42940512673）的测试任务失败，定位并修复。
- **现象：** GitHub 运行器以普通用户执行，Hub `pkg/jsruntime` 的 `TestNodeCoreModulesAndECMAScriptBuiltins`、`TestStorageDirIsConfinedAdditionalRoot` 报 `permission denied`。015 的本地验证以 root 运行，root 不受文件权限位限制，因此没有发现。
- **原因：** 上游 `hub/pkg/jsruntime/fs/fs.go` 的 `fsMode` 把 `writeFileSync(path, data, "utf8")` 第三个参数中的编码名当作权限解析，非八进制字符串被转成整数 0，文件以权限 `0000` 创建，随后同一进程也无法读取。这是插件运行时的功能缺陷，不是权限绕过。
- **改动：** `fsMode` 遇到无法按八进制解析的字符串时返回调用方的默认权限；八进制字符串与数字的行为不变。修改处以 `PierOps:` 注释标明偏离上游。
- **验证：** 在容器内新建普通用户，复现两项失败；修复后以该用户运行 `make test`，Hub 与 Agent 共 42 个含测试的包全部通过；root 下 `pkg/jsruntime/...` 同样通过。
- **更正 015：** 015 中“修改后 `make test` 全部通过”仅在 root 下成立。此后提交前的本地验证增加一次普通用户全量运行。
- **边界：** 未向上游提交该修复；同步上游时需保留或确认上游已修。CI 结果以本次推送后的运行为准。
- **对应提交：** 本次提交；前序 `30a8b59`。

## 2026-11-25 · 017 · P0 依赖漏洞清零、最低 Go 版本升至 1.26、漏洞扫描改为阻塞

- **目标：** 完成 015 遗留的 P0 下一步：处理 `govulncheck` 报告的可达已知漏洞，并把 CI 漏洞扫描改为阻塞。
- **修改前扫描（本机，`govulncheck@latest`）：** Hub 9 项，涉及 4 个模块：`golang.org/x/net@v0.41.0`（GO-2026-5026、6603、6611、6612、6617，其中 4 项为 HTTP/2 服务端 DoS/崩溃）、`golang.org/x/text@v0.33.0`（GO-2026-5970、6629）、`github.com/klauspost/compress@v1.17.11`（GO-2026-6865）、`github.com/gorilla/websocket@v1.5.3`（GO-2026-6278，客户端帧掩码使用弱随机数）。Agent 3 项：`x/net@v0.38.0`（GO-2026-5026）、`x/text@v0.26.0`（GO-2026-5970）、`gorilla/websocket@v1.5.3`（GO-2026-6278）。与 015 记录相比新增了 compress、websocket 及多项 x/net 漏洞。
- **改动：**
  - `hub/go.mod`、`hub/go.sum`：`x/net` → v0.63.0，`x/text` → v0.44.0，`klauspost/compress` → v1.20.5，`gorilla/websocket` → `v1.5.4-0.20240701034025-d67f41855da4`；连带升级 `x/crypto` v0.59.0、`x/sys` v0.50.0、`x/sync` v0.25.0。
  - `agent/go.mod`、`agent/go.sum`：`x/net` v0.63.0、`x/text` v0.44.0、`gorilla/websocket` 同上；连带 `x/sys` v0.50.0、`x/sync` v0.25.0。
  - 两个模块及 `go.work` 的 `go` 指令 1.25.0 → 1.26.0；`Dockerfile.hub` 构建镜像改为 `golang:1.26-alpine`；`README.md`、`docs/AGENT-POLICY.md` 的版本要求同步改为 Go 1.26+。
  - `.github/workflows/ci.yml`：两项任务改用 `go-version: 1.26.x` 加 `check-latest`（此前取自 `go.mod`，会安装 x.y.0 版本）；漏洞扫描任务去掉 `continue-on-error`，改为阻塞。
- **关键决定：**
  - 修复 HTTP/2 漏洞的最低版本 `x/net@v0.60.0` 本身要求 Go 1.26.0（`x/crypto`、`x/sys` 新版同样如此），留在 1.25 就无法修复。核对 go.dev 发布列表：当前受支持的是 1.27.4 与 1.26.11，1.25 已停止维护，因此把最低版本升到仍受支持的 1.26，而不是 1.27。
  - `gorilla/websocket` 没有包含修复的正式标签，按漏洞库给出的修复提交使用伪版本。已逐文件核对与 v1.5.3 的差异：掩码改为 `crypto/rand`；代理拨号改用 `golang.org/x/net/proxy`；服务端改用 `http.NewResponseController` 劫持连接；`Upgrade` 头缺少 `websocket` 时返回 426（原为 400）；子协议改为优先客户端顺序。仓库测试不依赖 400 状态码。上游发布正式版本后应改回标签。
  - 不在 `go.mod` 中写 `toolchain` 行；CI 和 Docker 都取 1.26 的最新补丁版本。本机若用 1.26.0 运行 `make vuln`，可能报告标准库中已修复的漏洞，需要使用最新补丁版本。
- **验证（macOS arm64，`GOTOOLCHAIN=go1.26.11`，普通用户）：**
  - `make vuln`：Hub、Agent 均为 “No vulnerabilities found”。
  - `make fmt-check`、`make protocol-check`、`make vet`（含 Agent `GOOS=windows`）通过。
  - `make test`：Hub 34 个包通过，`pkg/jsruntime` 2 项失败：`TestNodeOSAndProcessMetrics`（“process metrics are unsupported on darwin”）和 `TestRequireLoadsAndCachesCommonJSModule`（macOS 临时目录 `/var` 是 `/private/var` 的符号链接，触发 “path escapes BaseDir”）。初始化工作区时在升级前的 `14070b7` 上以相同信息失败，属于 macOS 平台差异，与本次升级无关。`make test` 在 Hub 失败后停止，因此另行运行 Agent `go test ./...`，全部通过。
  - 先前沙箱内大批 “connect: operation not permitted” 失败是本机回环连接被禁止造成的；本次在允许回环的环境下，`web/router`、`web/filemanager`、`web/connection`、`web/api/client`、`internal/plugin`、`outboundhttp`、`utils/geoip`、`agent/server`、`agent/update` 均通过。
- **失败与处理：** 第一次直接 `go get x/net@latest` 时，`go` 自动把 `go` 指令改成 1.26.0。当时先恢复原文件、逐个核对修复版本对 Go 的要求，确认无法留在 1.25 后才正式升级。
- **边界：** 本轮没有 Linux 运行记录：本机 Docker 守护进程（colima）未运行，未构建 Hub 镜像，Linux 上的全量测试以推送后的 CI 结果为准。依赖升级未经真实 Agent–Hub 端到端或 VPS 运行验证；上述两项 macOS 测试失败未修复（Linux CI 上不出现）。
- **对应提交：** 本次提交；前序 `14070b7`。

## 2026-11-28 · 018 · P1 准备：公网测试网关（HTTPS + Basic 门禁）

- **目标：** P1 实机验收中，Hub 与 Agent 分别在两台公网 Debian 13 上，需要让 Hub 监听公网并加一层简单鉴权（用户要求）。
- **改动：** 新增 `deploy/gateway/`：`compose.yaml` 作为 `compose.yaml` 的叠加文件，用 `ports: !reset []` 取消 Hub 的主机端口映射，并新增 `caddy:2-alpine` 网关服务；`Caddyfile` 使用 `tls internal` 为公网地址签发证书，对 `/api/clients/*` 以外的所有路径要求 Basic 认证；`README.md` 说明 `.env`、口令哈希、根证书导出和 Agent 信任方式。
- **关键决定：**
  - Agent 不能携带 Basic 认证，所以 `/api/clients/*`（上报、v2 RPC、文件传输、终端转发）放行，交给 Hub 的节点 token 鉴权；`/api/clients` 本身（浏览器节点列表 WS）及其他所有路径仍在门禁内。`/api/clients/register` 也落在放行范围，由 Hub 的 AutoDiscovery key 控制，未配置 key 时不可用。
  - 用 Caddy 本地 CA 而不是 `--ignore-unsafe-cert`：Agent 机把根证书加入系统信任，保留证书校验，token 不以明文在公网传输。Agent 未设置该选项时使用系统根证书（`agent/cmd/root.go`、`agent/server/websocket.go`）。
  - 门禁凭据只放在服务器上被忽略的 `.env`，保存 bcrypt 哈希，不入 Git。
- **验证：** 本机 `docker compose -f compose.yaml -f deploy/gateway/compose.yaml config` 使用示例变量解析通过：Hub 无主机端口，网关映射 `0.0.0.0:25774`，哈希中的 `$` 按字面保留。Caddyfile 尚未在本机校验（本机无 Caddy、Docker 守护进程未运行），在 Hub 机部署时用 `caddy validate` 校验。
- **边界：** 证书由自建 CA 签发，浏览器会显示不受信任；这是验收用的门禁，不是正式部署方案，Hub 记录的客户端地址为网关容器地址。尚无运行结果，P1 验收结果另行记录。
- **对应提交：** 本次提交；前序 `cd3dbb8`。

## 2026-11-28 · 019 · 修复 P1 实机验收暴露的 basic_info 入库失败并增加字段白名单

- **目标：** 修复 P1 Debian 13 实机验收中发现的 `agent.basic_info` 上报报错 `no such column: capabilities`，同时防止 Agent 通过基础信息接口覆盖管理员托管列。
- **现象与原因：** 两台公网 Debian 13（x86_64，systemd 257）部署 Hub（Docker + Caddy HTTPS/Basic 门禁）与 Agent（systemd 以 root 运行、`execution_user=pierops-exec`）后，Agent 实时 WS 上报正常，但基础信息上报持续返回 400：`failed to save basic info: no such column: capabilities`，面板显示 CPU `(x0)`、内存/磁盘 `0 B`、系统/架构为空。原因是 M2 在 `agent/server/basicInfo.go` 加入了 `pierops_policy` 与 `capabilities` 字段，而 `hub/database/clients/client.go` 的 `SaveClientInfo` 直接将原始 map 传给 GORM `Updates`，既触发未知列报错，也未阻断 `token`/`name`/`hidden` 等管理列被 Agent 覆盖。
- **改动：**
  - `hub/database/clients/client.go`：`SaveClientInfo` 按白名单过滤后再执行数值校验与 `Updates`（仅允许 `cpu_name`、`cpu_cores`、`cpu_physical_cores`、`arch`、`os`、`kernel_version`、`ipv4`、`ipv6`、`region`、`mem_total`、`swap_total`、`disk_total`、`gpu_name`、`virtualization`、`version` 及服务端生成的 `updated_at`），以 `PierOps:` 注释标明偏离上游。
  - `hub/web/api/client/uploadBasicInfo_test.go`：新增 `TestV2BasicInfoIgnoresM2MetadataAndBlocksAdminColumns`，覆盖 M2 元数据忽略、有效字段落库及 `token`/`name`/`hidden` 拒绝覆盖。
- **验证：**
  - 本机（macOS arm64，Go 1.26.11）：`go -C hub test -v ./web/api/client -run TestV2BasicInfo` 2 项通过；`make fmt-check protocol-check vet` 通过。
  - P1 实机验收阶段结果（Debian 13 x86_64，两台公网机，系统时钟 NTP 已同步）：
    - 公网 Caddy HTTPS 网关 + Basic 门禁生效，Agent 机导入本地 CA 根证书后不加 `-k` 验证通过并建立 WSS v2 连接。
    - 远程命令执行切换到 `uid=1000(pierops-exec) gid=1000(pierops-exec) groups=1000(pierops-exec)`，工作目录 `/home/pierops-exec`，环境变量干净（无凭据），`ls /etc/pierops` 返回 `Permission denied`。
    - Web 终端分配 `/dev/pts/4`（`stty size` `54 239`），`nano` 交互正常且在 root 属主目录写入被内核拒绝；未执行 `exit` 仅断连时，终端进程在会话保留窗口内仍存活（`systemctl restart pierops-agent` 后由 cgroup 清理）。
    - 文件管理 `/` 仅暴露 `pierops-p1`；`hello.txt`、`sub/inside.txt` 正常读取；逃逸软链 `link-outside` 触发 `RPC Error -32041: file path is outside allowed roots`。
    - `systemctl restart pierops-agent` 与 Hub 侧 `gateway` 重启断连后，Agent 均在 1–2 秒内自动重连 v2 WS。
    - 本地配置将 `enable_exec` 改为 `false` 并重启后，Hub 面板执行命令被明确拒绝（`Agent must report PierOps M2 support and enable the requested local capability`）。
- **未完成事项与边界：** 本次修复尚未在 Debian 13 Hub 机重建镜像并复验基础信息展示；票据过期、重放与重启会话边界在 Debian 13 上的实测，以及终端 `exit` 后进程回收确认待下一轮补全。
- **对应提交：** 本次提交；前序 `e903997`。

## 2026-11-28 · 020 · P1 M2 Debian 13 实机验收完成与复验闭环

- **目标：** 复验 019 的 `basic_info` 白名单修复在 Debian 13 Hub 上的效果，并在 Debian 13 Agent 机补齐票据过期/重放、目录边界与 PTY 测试，正式完成 P1 验收。
- **改动：** 更新 `docs/ROADMAP.md` 当前进度（标记 P0、P1 完成，下一阶段为 P2 Ed25519 票据签名 / P3 裁剪攻击面）；追加本条开发日志。无业务代码改动。
- **验证：**
  - **Hub 修复复验（Debian 13 x86_64，Docker Hub `23f6140` + Caddy 网关）：** 重建 `hub` 并重启 Agent 后，面板完整展示节点基础信息（CPU 型号与 2 核、amd64、kvm、Debian GNU/Linux 13、内核版本、内存 1.93 GB、磁盘 14.69 GB、GeoIP 区域与实时监控曲线）。
  - **Debian 13 Agent 测试（`golang:1.26` 容器，uid 1000）：**
    - `protocol/v2`、`internal/localpolicy`、`terminal` 全部通过（覆盖票据过期、重放、重启 epoch 边界、`os.Root` 符号链接越界与 PTY）。
    - `server` 的 `TestFileStreamClientUsesHTTP11`、`TestFileOperationsRoundTrip`、`TestFileOperationsRejectedWhenWebControlDisabled` 与 `TestLocalReceiverRequiresTicketBeforeFileOperation` 全部通过（拒绝无票据/过期、越界路径与禁用能力）。
    - `server` 的 `TestRunTaskCommand*` 2 项在容器内因 uid 1000 在容器 `/etc/passwd` 无对应用户名而失败；对应远程命令与非 root 用户切换已在真机宿主机（`pierops-exec`）端到端实测通过。
- **验收结论与边界：** P1 验收清单逐项完成；两台 Debian 13 测试环境按用户要求保留供后续阶段验证。本轮未对终端显式 `exit` 后的即时进程回收做二次实测，也未做多账户（受限账户）真机回归（计划纳入 P5 界面与交付前验收）。
- **对应提交：** 本次提交；前序 `23f6140`。

## 2026-11-28 · 021 · P2 操作票据升级为 Ed25519 签名（Hub 持私钥、Agent 固定公钥）

- **目标：** 将 M2 的 HMAC-SHA256 操作票据升级为 Ed25519 非对称签名，使 Hub 数据库中的节点 token 泄露不足以伪造操作票据；升级票据与策略版本，拒绝旧版票据与未固定公钥的旧 Agent。
- **改动：**
  - `hub/protocol/v2/ticket.go`、`agent/protocol/v2/ticket.go`（双端逐字节一致）：
    - 升级 `TicketVersion = 2`、`ControlPolicyVersion = 3`，`ControlPolicy` 增加 `key_id`（公钥 SHA-256 前 8 字节 16 位十六进制指纹）。
    - 新增 `FormatPublicKey`（`ed25519:<raw-base64>`）、`ParsePublicKey`、`PublicKeyID`。
    - `SignOperation` / `VerifyOperation` / `TicketVerifier.Consume` 改为使用 `crypto/ed25519` 私钥签名、公钥验签，签名载荷加域分离前缀 `pierops-ticket-v2\x00`，显式拒绝 `version != 2`（含旧版 v1 HMAC 票据）。
  - `hub/web/agent/signing_key.go`、`hub/internal/server/bootstrap.go`：
    - 新增 Hub Ed25519 私钥持久化管理，默认路径 `./data/pierops-ticket-ed25519.key`（可用 `PIEROPS_TICKET_KEY_FILE` 覆盖，存放在 SQLite 数据库之外），首次启动自动生成并原子写入 PKCS#8 PEM（权限 `0600`），启动日志仅输出公钥与 `key_id`。
  - `hub/web/agent/operations.go`、`hub/web/platform/access.go`、`hub/web/router/router.go`：
    - `PrepareOperation` 与 `validCurrentTicket` 改用 Hub Ed25519 密钥对，不再读取或使用 `client.Token` 签发/验签；`CanControl` 要求 `ControlPolicy.Version == 3` 且 `KeyID` 匹配当前 Hub 公钥指纹；Hub 轮换签名密钥时自动丢弃旧队列票据。
    - 新增管理员接口 `GET /api/admin/access/signing-key` 返回当前公钥、`key_id`、`policy_version` 与 `ticket_version`。
  - `agent/cmd/flags/flag.go`、`agent/cmd/root.go`、`agent/server/websocket.go`：
    - 新增本机配置项 `hub_public_key` / `AGENT_HUB_PUBLIC_KEY` / `--hub-public-key`。开启任意运维能力时强制要求同时配置 `--node-uuid` 与合法的 `--hub-public-key`；`processV2Event` 仅使用本机固定公钥验签，不再使用 `flags.Token`。
  - 测试与文档：更新 `hub/protocol/v2/ticket_test.go`、`agent/protocol/v2/ticket_test.go`、`hub/web/agent/operations_test.go`、新增 `hub/web/agent/signing_key_test.go`、更新 `agent/server/ticket_receiver_test.go`、`packaging/agent/agent.readonly.example.json`、`docs/AGENT-POLICY.md`、`docs/ARCHITECTURE.md`、`docs/ROADMAP.md`。
- **关键决定：**
  - 签名私钥保存在数据库外的文件（`0600`）而不是 SQLite 配置表，确保数据库备份或 SQL 注入泄露节点 token 时，私钥仍与节点表隔离；运维也可通过 `PIEROPS_TICKET_KEY_FILE` 挂载只读外部密钥文件。
  - 同时升级 `TicketVersion`（1 → 2）与 `ControlPolicyVersion`（2 → 3），并在 `ControlPolicy` 附带 `key_id`：既在加密层彻底拒绝旧版 v1 HMAC 票据，也让 Hub 在派发前即可识别旧版 Agent 或公钥不匹配的 Agent，避免无效派发。
  - 节点 token 保留用于上报与 WS 连接认证，不破坏现有监控链路；未升级的旧 Agent 仍可正常上报监控。
- **验证（macOS arm64，Go 1.26.11，普通用户）：**
  - `make protocol-check`、`make fmt-check`、`make vet`（含 Agent `GOOS=windows`）、`make check-public` 全部通过。
  - `go -C hub test -v ./protocol/v2 ./web/agent ./web/router ./internal/server` 全部通过（覆盖 Ed25519 公钥编解码、密钥不符、v1 HMAC 伪造票据拒绝、未知版本拒绝、旧版 `policy v2` 与错误 `key_id` 拒绝、签名密钥轮换作废队列、密钥文件 `0600` 生成与重载）。
  - `go -C agent test ./...` 全量通过（含 `TestLocalReceiverRequiresTicketBeforeFileOperation` 覆盖错误 Ed25519 密钥拒绝与用节点 token 伪造的 v1 HMAC 票据拒绝）。
  - `go -C hub build .` 与 `go -C agent build .` 均编译通过。
- **未完成事项与边界：** P2 尚未在两台 Debian 13 测试机上做真机端到端复验（升级 Hub 后需在 Agent 机配置 `hub_public_key` 并重启）；Linux 全量 CI 测试以推送后 GitHub Actions 结果为准。
- **对应提交：** 本次提交；前序 `a2149e8`。

## 2026-11-28 · 022 · P3 裁剪攻击面：默认构建关闭插件运行时、OAuth 提供商与内置通知渠道

- **目标：** 以 Go 编译标签默认关闭 Hub 中的插件运行时（`hub/pkg/jsruntime`）、用不到的 OAuth 提供商及内置 webhook 通知渠道，确保默认构建二进制不含这些代码与路由入口，同时保持监控与核心运维链路正常。
- **改动：**
  - **插件运行时（`pierops_plugins`）：**
    - 为 `hub/internal/plugin/*.go`（全部既有实现与测试文件）及 `hub/web/rpc/jsonrpc/admin.plugin*.go` 增加 `//go:build pierops_plugins`。
    - 新增 `hub/internal/plugin/stub_disabled.go`（`//go:build !pierops_plugins`）与 `stub_disabled_test.go`：默认构建中 `Init`/`LoadAll`/`CloseAll` 为无操作，`WrapHandler`/`HTMLInjectHandler` 直接透传，`SetEnabled`/`InstallZip`/`ResolveFile`/`ResolvePublicFile` 等全部返回 `ErrDisabled`，彻底断开对 `hub/pkg/jsruntime` 与 `goja` 的依赖。
    - `hub/web/router/router.go` 拆分插件路由至 `routes_plugins_enabled.go` 与 `routes_plugins_disabled.go`，默认不注册 `/api/plugin/:short/*filepath` 与 `/api/admin/plugin/*`。
  - **OAuth 提供商（`pierops_oauth`）：**
    - 为 `hub/web/oauth/all.go` 增加 `//go:build pierops_oauth`，新增 `all_disabled.go`（`//go:build !pierops_oauth`），默认构建不链接 `web/oauth/github`、`web/oauth/qq`、`web/oauth/generic`。
    - `hub/web/router/router.go` 拆分 `/api/oauth` 与 `/api/oauth_callback` 至 `routes_oauth_enabled.go` 与 `routes_oauth_disabled.go`，默认不注册这两个入口。
  - **内置通知渠道（`pierops_notifications`）：**
    - 为 `hub/internal/notifications/notifications.go` 增加 `//go:build pierops_notifications`，新增 `notifications_disabled.go` 与 `notifications_disabled_test.go`，默认不链接或注册 `utils/messageSender/webhook`。
  - **路由回归测试与文档：** 新增 `hub/web/router/surface_disabled_test.go` 验证默认构建不含插件与 OAuth 路由且保留核心监控/登录/Agent 路由；更新 `README.md`、`docs/ARCHITECTURE.md`、`docs/ROADMAP.md`。
- **关键决定：**
  - 采用 opt-in 构建标签而非仅靠运行时开关，确保 `pkg/jsruntime`（含 `child_process`/`fs`/`net`/`fetch`）、`goja`、第三方 OAuth 与出站 webhook 代码不会进入默认发布的 Hub 二进制。
  - 保留三个独立构建标签（`pierops_plugins`、`pierops_oauth`、`pierops_notifications`），不删除上游目录，便于后续同步上游或按需开启。
- **验证（macOS arm64，Go 1.26.11，普通用户）：**
  - 依赖排除核查：`go -C hub list -deps . | grep -E 'pkg/jsruntime|dop251/goja|web/oauth/(github|qq|generic)|messageSender/webhook'` 输出为空（确认零链接）。
  - 启用标签编译检查：`go -C hub vet -tags 'pierops_plugins pierops_oauth pierops_notifications' ./...` 通过。
  - 默认构建检查：`make protocol-check fmt-check vet`、`go -C hub build` 与 `make check-public` 通过。
  - 默认构建测试：`go -C hub test` 覆盖 `internal/plugin`、`internal/notifications`、`internal/access`、`internal/server`、`internal/metricstore`、`protocol/v2`、`web/agent`、`web/api/client`、`web/api/public`、`web/api/admin`、`web/router`、`web/rpc/jsonrpc`、`web/filemanager`、`web/connection`、`web/install` 全部通过。
- **未完成事项与边界：** P2 与 P3 尚未在两台 Debian 13 测试机上重建镜像并做端到端复验；启用 `-tags pierops_plugins` 时的 `internal/plugin` 全量测试待 Linux CI 或实机验证。
- **对应提交：** 本次提交；前序 `de05b8d`。

## 2026-11-28 · 023 · P2 + P3 Debian 13 实机联合验收通过

- **目标：** 在两台公网 Debian 13（x86_64）测试机上复验 P2（Ed25519 操作票据）与 P3（默认裁剪构建）的端到端运行效果。
- **改动：** 更新 `docs/ROADMAP.md` 当前进度（标记 P2、P3 实机复验完成，进入 P4 Docker 只读）；追加本条开发日志。无业务代码改动。
- **验证（Debian 13 x86_64，提交 `1aa5590`）：**
  - **Hub 机（Docker 默认裁剪构建 + Caddy 网关）：** 首次启动自动生成 Ed25519 私钥并打印公钥与 16 位指纹；核心监控、基础信息入库与登录正常；插件路由未注册（请求命中前端 SPA 兜底而非插件处理器）。
  - **Agent 机（systemd 以 root 启动、`execution_user=pierops-exec`）：** 更新为 P2 构建并配置固定 `hub_public_key` 后，`Basic info uploaded successfully` 且建立 WSS v2 连接；`enable_exec: false` 时面板明确提示 `Agent must report PierOps Ed25519 ticket support (policy v3) matching this Hub key and enable the requested local capability` 并拒绝执行；开启 `enable_exec: true` 重启后，面板下发远程命令 `id` 经 Ed25519 票据签发/验签成功执行，返回 `uid=1000(pierops-exec) gid=1000(pierops-exec) groups=1000(pierops-exec)`（Exit Code 0）。
- **边界：** 本轮实机未单独再测“修改为错误公钥被拒绝”（该路径已由 021 的双端单元测试覆盖）；接下来进入 P4 Docker 只读能力开发。
- **对应提交：** 本次提交；前序 `1aa5590`。

## 2026-11-28 · 024 · P4（原 M3）Docker 只读能力：Agent 本机只读适配器、Hub 授权转发与只读页面

- **目标：** 落地第一条新增业务链路（Docker 只读），完全建立在 P2 的 Ed25519 操作票据与 M1 授权层之上，不引入新第三方依赖，Hub 容器不挂载 Docker socket。
- **改动：**
  - **双端协议与票据（`hub/protocol/v2/`、`agent/protocol/v2/`）：**
    - `jsonrpc.go` 新增 `agent.docker`、`agent.docker.result` 方法及 `DockerOperation`、`DockerResult` 结构。
    - `ticket.go`（双端逐字节一致）新增 `DockerAction(op)` 仅放行 `info`/`containers`/`inspect`/`logs`/`stats` → `docker.read`，所有写操作（`start`/`stop`/`restart`/`rm`/`exec`/`pull` 等）与未知操作默认拒绝；纳入 `IsControlledMethod`、`SignOperation` 与 `VerifyOperation`；`ticket_test.go` 补充测试。
  - **Agent 本机只读适配器（`agent/internal/docker/`、`agent/cmd/`、`agent/server/docker.go`、`agent/server/websocket.go`）：**
    - 新增 `agent/internal/docker/adapter.go`（纯标准库 `net/http` + Unix socket，零新增依赖）：仅允许 `GET` 访问白名单端点 `/version`、`/info`、`/containers/json`、`/containers/{id}/json`、`/containers/{id}/logs`、`/containers/{id}/stats`；容器 ID 严格校验 `^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`；`inspect` 显式剔除 `Config.Env`；`logs` 限制 `tail <= 500` 且上限 64 KiB（自动解复用 Docker 8 字节多路帧头并标注 `truncated`）；socket 不存在或无权限时返回清晰可解释错误。
    - `agent/cmd/flags/flag.go`、`agent/cmd/root.go` 新增 `enable_docker_read` / `AGENT_ENABLE_DOCKER_READ` / `--enable-docker-read`（默认 `false`）与 `docker_socket` / `AGENT_DOCKER_SOCKET` / `--docker-socket`（默认 `/var/run/docker.sock`）；开启 `enable_docker_read` 时强制要求 `--node-uuid` 与 `--hub-public-key`。
    - `agent/server/docker.go`、`agent/server/websocket.go`：先经 `operationVerifier.Consume` 校验 Ed25519 票据，再校验本地策略开关并执行只读查询，通过 `agent.docker.result` 回传。
  - **Hub 授权、转发、审计与只读页面（`hub/web/docker/`、`hub/web/agent/operations.go`、`hub/web/api/`、`hub/web/platform/docker.*`、`hub/web/router/router.go`）：**
    - 新增 `hub/web/docker/client.go`：按 `request_id` 关联请求与结果，经 `PrepareOperation` 校验 `access.DockerRead`、节点范围与 Ed25519 票据，写入含 `op` 与 `duration_ms` 的结构化审计。
    - `hub/web/api/access.go` 与 `hub/web/router/router.go` 注册 5 个只读 REST 端点 `/api/admin/client/:uuid/docker/{info,containers,containers/:id,containers/:id/logs,containers/:id/stats}` 及独立只读页面 `/api/admin/docker/ui`（严格 CSP，无任何写操作按钮）。
    - `Makefile` 将 `hub/web/docker` 加入 `PIEROPS_GO_DIRS`；同步更新 `README.md`、`docs/AGENT-POLICY.md`、`docs/ARCHITECTURE.md`、`docs/ROADMAP.md`。
- **关键决定：**
  - 不暴露通用 Docker Engine 代理，只提供 5 个强类型只读动作；容器详情剔除环境变量避免随手泄露容器内密钥；日志同时限制行数和字节上限防止大日志撑爆内存或传输通道。
  - 独立页面 `/api/admin/docker/ui` 沿用 `/api/admin/access/ui` 的内嵌静态资源模式，不依赖无许可上游 Web UI。
- **验证（macOS arm64，Go 1.26.11，普通用户）：**
  - `make protocol-check fmt-check vet`（含 Agent `GOOS=windows`）与 `make check-public` 通过。
  - `go -C hub build` 与 `go -C agent build` 均编译通过。
  - `go -C hub test -v ./protocol/v2 ./web/docker ./web/agent ./web/router ./web/api/client ./internal/access` 全部通过（覆盖 `docker.read` 授权/拒绝、写操作拒绝、Ed25519 票据签发与关联回传）。
  - `go -C agent test -v ./protocol/v2 ./internal/docker ./internal/localpolicy ./server ./terminal` 全部通过（覆盖 mock Unix socket 引擎信息、容器列表、详情剔除环境变量、多路日志解复用、64 KiB 截断、stats、非法容器 ID 防穿越与缺失 socket 报错）。
- **未完成事项与边界：** P4 尚未在两台 Debian 13 测试机上针对真实 Docker Engine 29.9.3 做端到端验收；验证通过后进入 P5（原 M4 审计与交付）。
- **对应提交：** 本次提交；前序 `eb83d37`。

## 2026-11-28 · 025 · 修复 Docker 只读页面解析 /api/admin/client/list 返回格式

- **目标：** 修复 P4 浏览器实机验收中 `/api/admin/docker/ui` 提示“当前账户没有可见节点”的问题。
- **原因：** `/api/admin/client/list` 返回顶层 JSON 数组而非 `{status:"success", data:[...]}` 包装结构，`hub/web/platform/docker.js` 的 `apiGet` 无条件读取 `body.data` 导致拿到 `undefined`。
- **改动：**
  - `hub/web/platform/docker.js`：`apiGet` 与 `access.js` 对齐，改为 `body.status === "success" ? body.data : body`。
  - `hub/web/platform/access.js`：将 `docker.read` 标签由“Docker（预留）”更新为“Docker 只读”。
- **验证：** 本机 `make fmt-check vet` 与 `go -C hub build` 通过；待 Hub 机重建镜像刷新页面复验。
- **对应提交：** 本次提交；前序 `d91e259`。

## 2026-11-28 · 026 · P4（原 M3）Docker 只读 Debian 13 实机验收通过

- **目标：** 在两台公网 Debian 13 测试机上针对真实 Docker Engine 29.9.3 完成 P4 Docker 只读端到端验收。
- **改动：** 更新 `docs/ROADMAP.md` 当前进度（标记 P4 实机验收完成，下一阶段为 P5 审计与交付）；追加本条开发日志。无业务代码改动。
- **验证（Debian 13 x86_64，提交 `77ecd0a`，Hub 容器未挂载 Docker socket）：**
  - Agent 机开启 `enable_docker_read: true` 并运行带环境变量 `SECRET_ENV` 的测试容器 `pierops-p4-demo`（`alpine:3.21`）。
  - 浏览器访问 `/api/admin/docker/ui`：
    - 引擎概览正常展示 Docker `29.9.3`、API `1.56`、运行中/总数、镜像数与 `linux / amd64`。
    - 容器列表正常列出节点容器并支持点击选中。
    - 详情面板正常展示 `pierops-p4-demo` 状态、网络与元数据，且确认不含容器环境变量（`SECRET_ENV` 未泄露）。
    - 实时 `stats` 快照正常展示 CPU、内存、网络收发字节、在线 CPU 与 PIDs。
    - 有限日志（`tail=100`）正常解复用并带时间戳输出 `pierops-p4-log-line-1..16`（无二进制帧头乱码）。
- **边界：** 本轮实机验收以 owner 账户完成；受限账户（仅授 `docker.read`）的端到端验收将与 P5 受限账户运维界面一并覆盖。
- **对应提交：** 本次提交；前序 `77ecd0a`。

## 2026-11-28 · 027 · P5（原 M4）审计检索、终端录制回放、受限账户工作台与运维交付文档

- **目标：** 落地 P5 审计与交付能力，全部采用 PierOps 自研轻量内嵌页面（不依赖无许可的上游 Web UI），补齐审计检索、终端录制与回放、受限账户运维工作台及备份恢复/升级文档。
- **改动：**
  - **审计检索与终端录制核心（`hub/internal/audit/`、`hub/database/models/access.go`、`hub/database/dbcore/dbcore.go`）：**
    - 新增 `TerminalRecording` 表及自动迁移；`hub/internal/audit/search.go` 实现 `SearchEvents`（支持按 `actor`、`client_uuid`、`action`、`outcome`、`from`/`to` 时间范围、关键词与分页检索并返回总数）。
    - `hub/internal/audit/recording.go` 实现有界终端录制器（默认 `./data/terminal-recordings/*.jsonl`，可用 `PIEROPS_RECORDING_DIR` 覆盖，文件权限 `0600`，单会话上限 4 MiB 超出自动标记 `truncated`，加载时校验文件名正则防路径穿越）。
  - **终端录制接入（`hub/web/api/terminal/forward.go`）：**
    - 在 `ForwardTerminal` 中录制 `agent -> browser` 输出流与 `resize` 窗口缩放帧，**明确不录制浏览器原始键盘输入**（避免明文捕获 `sudo`/`passwd` 等隐藏密码输入）；会话结束时自动落盘并更新时长、字节数与状态。
  - **自研审计与回放页面（`hub/web/platform/audit.*`、`hub/web/router/router.go`）：**
    - 新增 owner 专用接口 `GET /api/admin/audit/events`、`GET /api/admin/audit/recordings`、`GET /api/admin/audit/recordings/:id` 及页面 `/api/admin/audit/ui`（严格 CSP，支持多条件审计筛选分页及终端录制按时间倍速回放/立即展开）。
  - **自研受限账户运维工作台（`hub/web/platform/ops.*`、`hub/web/api/access.go`、`hub/web/router/router.go`）：**
    - 新增 `/api/admin/ops/ui`（`owner`、`operator`、`viewer` 均可访问）：读取 `/api/admin/access/self` 与 `/api/admin/client/list`，仅展示当前账户有权的节点与动作（节点概览、Docker 只读入口、`file.read` 目录浏览与文件预览、`command.exec` 远程命令下发与结果轮询），服务端仍逐项校验 M1 授权与 Ed25519 票据。
  - **交付文档与打包模板：** 新增 `docs/OPERATIONS.md`（备份/恢复演练、Ed25519 私钥保护与轮换影响、Hub/Agent 升级与回滚顺序）；更新 `packaging/agent/agent.readonly.example.json`、`Makefile`、`README.md`、`docs/ROADMAP.md`。
- **关键决定：**
  - 经用户确认，P5 所有新增界面均采用 PierOps 自研轻量内嵌页面（与 `/api/admin/access/ui`、`/api/admin/docker/ui` 保持一致），不继续给上游 Web UI 打补丁。
  - 终端录制仅捕获输出流与窗口缩放，不捕获原始键盘输入，并设 4 MiB 单会话上限，兼顾可追溯性、凭据隐私与磁盘边界。
- **验证（macOS arm64，Go 1.26.11，普通用户）：**
  - `make protocol-check fmt-check vet`（含 Agent `GOOS=windows`）与 `make check-public` 通过。
  - `go -C hub build` 与 `go -C agent build` 通过。
  - `go -C hub test -v ./internal/audit ./internal/access ./web/docker ./web/agent ./web/router` 全部通过（覆盖审计多条件检索/分页、终端录制 `0600` 落盘/回放/4 MiB 截断/路径穿越文件名拒绝、路由与权限回归）。
- **未完成事项与边界：** P5 尚未在两台 Debian 13 测试机上做真机验收（含创建受限账户登录 `/api/admin/ops/ui`、打开终端后在 `/api/admin/audit/ui` 回放录制、以及备份恢复演练）。
- **对应提交：** 本次提交；前序 `4f439c0`。

## 2026-11-28 · 028 · 修复受限账户工作台角色字段解析并记录 P5 阶段实机验收

- **目标：** 修复 P5 浏览器实机验收中 `/api/admin/ops/ui` 显示 `角色：unknown` 的问题，同时记录本轮已通过的审计检索与终端录制回放实机结果。
- **原因：** `/api/admin/access/self` 对登录用户返回 `access.Policy` 结构（`user.access_role` + `grants`），仅对 API-key 返回顶层 `role`；`hub/web/platform/ops.js` 之前只读取了 `selfInfo.role`。
- **改动：** `hub/web/platform/ops.js` 新增 `currentRole()` 优先读取 `selfInfo.user.access_role` 并兼容 `selfInfo.role`，顶部徽章同时显示用户名与角色。
- **验证：**
  - 本机（macOS arm64，Go 1.26.11）：`make fmt-check vet` 与 `go -C hub build` 通过。
  - Debian 13 实机已验收项（提交 `eaed3e6`）：
    - `/api/admin/audit/ui` 操作审计检索正常列出 `docker.read`（含 `op=stats`/`logs`/`inspect` 与 `duration_ms`）、`terminal.open`、`file.read`、`node.list`、`hub.manage`。
    - `/api/admin/audit/ui` 终端录制回放正常捕获并回放完整 Web 终端输出（`id; uname -a` 与 `uid=1000(pierops-exec)` 结果）。
    - `/api/admin/ops/ui` 节点概览已正常展示，角色与受限动作卡片待本次修复重建 Hub 后复验。
- **对应提交：** 本次提交；前序 `eaed3e6`。

## 2026-11-28 · 029 · P5（原 M4）Debian 13 实机验收完成

- **目标：** 复验 028 修复后 `/api/admin/ops/ui` 在 owner 与受限 `viewer` 账户下的表现，正式闭环 P5 实机验收。
- **改动：** 更新 `docs/ROADMAP.md` 当前进度（标记 P5 实机验收完成，进入 P6 受控写操作）；追加本条开发日志。无业务代码改动。
- **验证（Debian 13 x86_64，提交 `661e9d6`）：**
  - `owner` 账户访问 `/api/admin/ops/ui`：顶部显示 `owner` 身份与完整导航（Docker 只读、授权管理、审计与回放），节点概览、`/srv/pierops-p1` 文件浏览与远程命令卡片均正常展示。
  - 新建受限 `viewer` 账户（仅授 `node.read`、`file.read`、`docker.read`）在无痕窗口访问 `/api/admin/ops/ui`：顶部仅显示 `viewer` 身份与“Docker 只读”入口，隐藏管理与命令执行卡片；`/srv/pierops-p1` 目录列表正常展示；跳转 `/api/admin/docker/ui` 可只读查看容器、详情（无环境变量）、stats 与有限日志。
- **边界：** 备份恢复演练文档已提供在 `docs/OPERATIONS.md`，尚未在独立测试卷实际执行一次停服恢复演练（可按需在后续交付前演练）。
- **对应提交：** 本次提交；前序 `661e9d6`。

## 2026-11-28 · 030 · P6（原 M5）受控写操作：Docker 受控启停/重启与强制二次确认

- **目标：** 在已验证的授权、Ed25519 票据与审计底座上，落地首批受控写操作（Docker 容器 `start`/`stop`/`restart`），做到逐项授权、二次确认、可逆范围受限、全程可追溯且默认关闭。
- **改动：**
  - **授权与协议（`hub/internal/access/access.go`、`hub/protocol/v2/ticket.go`、`agent/protocol/v2/ticket.go`）：**
    - 新增 `access.DockerWrite = "docker.write"`，仅允许授予 `operator`（`viewer` 不可授，`owner` 默认拥有）。
    - `DockerAction` 放行 `start`/`stop`/`restart` → `docker.write`，仍显式拒绝 `rm`/`exec`/`pull`/`kill`/`create`/`prune` 等破坏性或越权操作。
  - **Agent 本机受控写能力（`agent/cmd/flags/flag.go`、`agent/cmd/root.go`、`agent/internal/docker/adapter.go`、`agent/server/docker.go`）：**
    - 新增 `enable_docker_write` / `AGENT_ENABLE_DOCKER_WRITE` / `--enable-docker-write`（默认 `false`），开启时要求 `--node-uuid` 与 `--hub-public-key`。
    - `agent/internal/docker/adapter.go` 新增 `StartContainer`、`StopContainer`、`RestartContainer`（严格校验容器 ID、超时钳制 `1..60s`、`304 Not Modified` 幂等返回 `not_modified`）；`executeDockerOperation` 按动作分别校验 `docker.read` 与 `docker.write`，确保只开 `enable_docker_read` 无法触发启停。
  - **Hub 确认门禁、审计与界面（`hub/web/docker/client.go`、`hub/web/api/access.go`、`hub/web/router/router.go`、`hub/web/platform/docker.*`、`hub/web/platform/access.js`）：**
    - 新增 `POST /api/admin/client/:uuid/docker/containers/:id/{start,stop,restart}`：校验 `access.DockerWrite`、强制要求请求体 `confirm` 字段与目标容器 ID 完全一致（否则 `400` 拒绝）、签发 Ed25519 票据并写入含 `op`、容器 `id` 与 `duration_ms` 的 `docker.write` 审计。
    - `/api/admin/docker/ui` 仅对拥有 `docker.write` 的账户显示“受控启停操作”栏，操作前需手动输入当前容器短 ID 二次确认；`/api/admin/access/ui` 新增 `Docker 启停` 授权列。
  - **文档与示例：** 更新 `docs/AGENT-POLICY.md`、`docs/ARCHITECTURE.md`、`docs/ROADMAP.md`、`README.md`、`packaging/agent/agent.readonly.example.json`。
- **关键决定：**
  - 受控 Docker 写操作严格限定在可逆生命周期动作（`start`/`stop`/`restart`），不开放 `rm`/`exec`/`create`/`pull`，避免经 Docker 能力绕过文件/终端边界。
  - 二次确认同时在前端界面与 Hub 后端 API 强制执行，且 `enable_docker_write` 与 `enable_docker_read` 独立开关，双端均默认关闭。
- **验证（macOS arm64，Go 1.26.11，普通用户）：**
  - `make protocol-check fmt-check vet`（含 Agent `GOOS=windows`）与 `make check-public` 通过。
  - `go -C hub build` 与 `go -C agent build` 通过。
  - `go -C hub test -v ./protocol/v2 ./internal/access ./internal/audit ./web/docker ./web/agent ./web/router` 全部通过（覆盖 `viewer` 拒绝 `docker.write`、破坏性 `rm` 拒绝、`operator` 获授 `docker.write` 经 Ed25519 票据执行 `restart`）。
  - `go -C agent test -v ./protocol/v2 ./internal/docker ./internal/localpolicy ./server ./terminal` 全部通过（覆盖 mock Unix socket 的 `start`/`stop`/`restart`、`304` 幂等、超时钳制与非法容器 ID 拦截）。
- **未完成事项与边界：** P6 尚未在两台 Debian 13 测试机上针对真实容器执行停止/启动/重启与审计复验。
- **对应提交：** 本次提交；前序 `fd9081e`。

## 2026-11-28 · 031 · 自研界面与运维能力增强：文件受控写入、审计导出/录制清理、节点总览页

- **目标：** 批量推进 P6 与自研控制台完整度，在一次合批验收前同时补齐受控文件写入（带二次确认）、审计导出与录制留存清理，以及不依赖上游 Web UI 的自研节点实时总览页。
- **改动：**
  - **受控文件写入（`hub/web/platform/ops.html`、`ops.js`）：**
    - 在 `/api/admin/ops/ui` 新增“上级目录”按钮；当账户对当前节点拥有 `file.write` 时展示“受控文件写入”面板，支持新建子目录（`admin:fileMkdir`）与删除文件/目录（`admin:fileDelete`，强制输入目标文件名二次确认并明示不可撤销）。
  - **审计导出与录制留存清理（`hub/internal/audit/`、`hub/web/platform/audit.*`、`hub/web/router/router.go`）：**
    - `hub/internal/audit/search.go` 新增 `ExportEvents`（单次上限 5000 行）；`hub/web/platform/audit.go` 新增 `GET /api/admin/audit/events/export?format=csv|json`（仅 `owner`，下载同时写入审计）。
    - `hub/internal/audit/recording.go` 新增 `PruneRecordings`（仅清理早于指定天数且非 `recording` 状态的录制记录与磁盘 `.jsonl` 文件，严格校验文件名正则）；新增 `POST /api/admin/audit/recordings/prune`（仅 `owner`，强制要求 `confirm="PRUNE"` 二次确认并记入审计）。
    - `/api/admin/audit/ui` 接入“导出 CSV / 导出 JSON”和“按天数清理历史录制”控件。
  - **自研节点实时总览页与统一导航（`hub/web/platform/dashboard.*`、`hub/web/api/access.go`、`hub/web/router/router.go`、`docs/OPERATIONS.md`）：**
    - 新增 `GET /api/admin/dashboard/summary`（按角色与节点授权过滤，聚合在线状态、CPU/内存/磁盘/网络实时上报、`control_policy` 版本、Hub 公钥指纹匹配状态与本地能力列表）及 `/api/admin/dashboard/ui`（5 秒自动刷新开关、状态概览卡片、一键跳转运维工作台与 Docker 页面）。
    - 统一 `dashboard` / `ops` / `docker` / `audit` 顶部导航链接，形成完整的 PierOps 自研控制台入口。
- **关键决定：**
  - 所有删除与清理操作（文件删除、历史录制清理、Docker 启停）统一要求输入目标标识或关键字（文件名 / `PRUNE` / 容器短 ID）二次确认，并记录审计。
  - 总览页接口 `GET /api/admin/dashboard/summary` 复用 `access.Default().Resolve`，受限账户只能看到获授节点，不能越权枚举全站节点。
- **验证（macOS arm64，Go 1.26.11，普通用户）：**
  - `make protocol-check fmt-check vet`、`go -C hub build` 与 `make check-public` 通过。
  - `go -C hub test -v ./internal/audit ./internal/access ./web/docker ./web/agent ./web/router` 全部通过（含新增 `TestPruneRecordingsRemovesOldAndKeepsRecent` 验证旧录制清理与近期录制保留）。
- **未完成事项与边界：** 030（P6 Docker 启停）与 031（文件受控写入、审计导出/录制清理、节点总览页）将一并在 Debian 13 测试机上做分批合验。
- **对应提交：** 本次提交；前序 `f056170`。

## 2026-11-28 · 032 · 归档 PierOps Fabric（WireGuard 编排子系统）开发规划（P7–P12）

- **目标：** 将维护者提供的 `PierOps Fabric` 开发规划书（`PO-FABRIC-PLAN-001` v0.1）正式归档至仓库，并将其 P7–P12 阶段纳入总开发路线。
- **改动：**
  - 新增 `docs/FABRIC-ROADMAP.md`（原样归档规划基线文档；同期审阅的 PDF 为同一文档的渲染版，仓库仅入库可审阅的 Markdown 源码）。
  - 更新 `docs/ROADMAP.md` 与 `README.md`：在执行顺序表中补充 P7–P12（PierOps Fabric 规划草案）并建立文档索引，明确 P6 Debian 13 实机验收为前置门槛。
- **关键决定：**
  - 严格遵守规划书约束：仅归档规划基线，不将任何规划中的目录、API、IP 段或里程碑宣称为已实现功能；后续实施遵循“先 P6 实机验收 → 再独立实现 P7 只读发现 → P8 设计评审与隔离落地”的顺序。
- **验证：** 文档归档与链接核对完成，`git status` 干净；无代码变更。
- **对应提交：** 本次提交；前序 `58f256e`。

## 2026-11-28 · 033 · P6 + 031 Debian 13 实机合验通过（解锁 Fabric P7 前置门槛）

- **目标：** 记录 P6（Docker 受控启停与二次确认）及 031（文件受控写入、审计导出/录制清理、自研总览页）在 Debian 13 真机上的合验结果，并修复删除当前所在目录后界面未自动退回上级目录的小问题。
- **改动：**
  - `hub/web/platform/ops.js`：删除目录后若目标为当前打开目录或其父目录，自动将路径框退回上级目录再刷新列表，避免出现 `no such file or directory` 提示。
  - 更新 `docs/ROADMAP.md` 当前进度，标记 P0–P6 全部完成实机验收，满足 `docs/FABRIC-ROADMAP.md` 中 P7 启动前置门槛。
- **验证（Debian 13 x86_64，提交 `18dfc1b`，Hub Docker 裁剪构建 + Agent `pierops-p6-18dfc1b`）：**
  - `/api/admin/dashboard/ui`：正常显示在线状态、CPU/内存/磁盘/网络、`v3 ✓` 策略与全部 6 项本地能力徽章及 Hub 公钥指纹。
  - `/api/admin/docker/ui`：对 `pierops-p4-demo` 执行二次确认 **停止 → 启动 → 重启** 全部成功，状态在 `Exited (137)` 与 `Up` 之间准确切换，详情不含容器环境变量。
  - `/api/admin/ops/ui`：在 `/srv/pierops-p1` 下新建 `p6-dir` 并二次确认删除成功。
  - `/api/admin/audit/ui`：成功导出审计 JSON（1596 条记录），核验包含完整的 `docker.write`（`op=stop`/`start`/`restart`、容器短 ID、耗时 ms）与 `file.write` 审计记录，且不含凭据或原始内容。
- **边界：** 033 对 `ops.js` 的退回上级目录小修将于下一轮随 P7 一并在 Debian 13 复验；接下来按 `docs/FABRIC-ROADMAP.md` 启动独立阶段 P7（只读发现）。
- **对应提交：** 本次提交；前序 `18dfc1b`。

## 2026-11-28 · 034 · P7 PierOps Fabric Discovery（WireGuard 只读发现）

- **目标：** 按 `docs/FABRIC-ROADMAP.md` 第 08 节与第 11.1 节，在 P6 Debian 13 实机验收通过后独立实现 P7（Fabric Discovery / WireGuard 只读发现），不包含任何网络写能力，不扩大主 Agent 特权。
- **改动：**
  - **权限与 v2 协议（`hub/internal/access/access.go`、`hub/internal/access/access_test.go`、`hub/protocol/v2/{jsonrpc,ticket,ticket_test}.go`、`agent/protocol/v2/{jsonrpc,ticket,ticket_test}.go`、`hub/web/agent/operations.go`）：**
    - 新增细粒度动作 `network.read`（`owner` 默认允许，`operator`/`viewer` 可按节点单独授予，跨节点拒绝）。
    - 新增 `agent.fabric` / `agent.fabric.result` JSON-RPC 方法及 `FabricOperation` / `FabricResult` 结构，接入 Ed25519 v2 票据签名与校验。
    - `FabricAction` 仅允许 `discover` / `status` → `network.read`，其余所有写操作或未知操作（`apply`、`set_peer`、`rotate_key`、`commit`、`rollback`、`delete` 等）在双端 fail-closed 拒绝。
  - **Agent 只读 WireGuard 发现（`agent/cmd/flags/flag.go`、`agent/cmd/root.go`、`agent/internal/wireguard/discovery{,_test}.go`、`agent/server/fabric{,_test}.go`、`agent/server/websocket.go`）：**
    - 新增本地 opt-in 开关 `enable_network_read`（`AGENT_ENABLE_NETWORK_READ` / `--enable-network-read`，默认 `false`，要求同时配置 `node_uuid` 与 `hub_public_key`，并受总开关 `disable_web_ssh` 约束）。
    - 零新增第三方依赖：直接查找并执行 `wg show all dump`（无 shell、5 秒超时、256 KiB 输出上限、接口/Peer 数量上限）并结合 `net.InterfaceByName` 读取接口地址与 `/sys/module/wireguard` 内核模块状态。
    - 严格脱敏：解析时立即丢弃接口私钥（第 2 列）与 Peer 预共享密钥（第 3 列），数据结构中无对应字段，Peer 仅返回布尔值 `preshared_key_set`；错误路径不回显原始 stdout/stderr。
    - 清晰区分 `available`、`no_interfaces`、`not_installed`、`permission_denied`、`unsupported`、`error` 六类观测状态。
  - **Hub Relay、审计与自研只读 UI（`hub/web/fabric/client{,_test}.go`、`hub/web/api/client/report_v2.go`、`hub/web/api/access.go`、`hub/web/router/router.go`、`hub/web/platform/fabric.{go,html,js}`、`hub/web/platform/{access,dashboard}.js`、`hub/web/platform/{dashboard,ops,docker,audit}.html`）：**
    - 新增 `GET /api/admin/fabric/nodes/:uuid/status`，校验 `network.read` 节点权限、签发 Ed25519 票据、校验回包节点 UUID、记录 `network.read` 审计（含 `op` 与 `duration_ms`），并返回含 `planned_state`（`"unconfigured"`）与 `observed` 的结构化快照。
    - 新增 `/api/admin/fabric/ui`（严格 CSP、零外部依赖），独立展示 Agent 在线状态、本地 `network.read` 能力、计划状态、实际观测状态、未知状态及 Peer 握手新鲜度（不将空闲 Peer 误判为故障），并在授权管理页与顶部导航统一接入。
  - **文档与构建检查（`docs/FABRIC.md`、`docs/FABRIC-SECURITY.md`、`docs/AGENT-POLICY.md`、`docs/ROADMAP.md`、`README.md`、`packaging/agent/agent.readonly.example.json`、`Makefile`）：**
    - 新增 Fabric 架构/特权边界文档与安全模型文档，明确读取 WG 内核状态需 `CAP_NET_ADMIN`/root 的现实约束及 P8 下沉至独立 `net-helper` 的演进路径；将 `hub/web/fabric` 纳入 `PIEROPS_GO_DIRS` 格式检查。
- **关键决定：**
  - 确认 `disable_web_ssh` 继续作为包括 `network.read` 在内的全部远程运维能力总开关，避免绕过既有本地紧急停用语义。
  - P7 不为主 Agent 增加广泛权限；无权限时明确返回 `permission_denied` 并提示待 P8 由独立 `net-helper` 隔离特权访问。
- **验证（macOS arm64，Go 1.26.11，普通用户）：**
  - `GOTOOLCHAIN=go1.26.11 make protocol-check fmt-check vet`（含 `GOOS=windows` Agent vet）通过。
  - `go -C hub build` 与 `go -C agent build` 编译通过。
  - Hub 单测：`go -C hub test ./protocol/v2 ./internal/access ./internal/audit ./web/fabric ./web/docker ./web/agent ./web/router` 全部通过（含 `TestNetworkReadGrantAndCrossNodeDenial`、`TestCallRejectsForbiddenOps`、`TestResolveValidatesNodeUUID`）。
  - Agent 单测：`go -C agent test ./protocol/v2 ./internal/wireguard ./internal/docker ./internal/localpolicy ./server` 全部通过（含私钥/PSK 不可泄漏断言、六类状态分类及本地策略/禁用写操作测试）。
  - `make check-public` 通过（tracked tree 与 reachable commits 均无敏感信息）。
- **未完成事项与边界：** P7 尚未在 Debian 13 真机上完成实机验收（含无 WireGuard、有 WireGuard 接口、无权限、跨节点拒绝及旧 Agent 监控回归）；P8（`net-helper` / IPAM / 本地回滚）设计评审将在 P7 实机验收后启动。
- **对应提交：** 本次提交；前序 `d23c251`。

## 2026-11-28 · 035 · P8 PierOps Fabric Foundation（独立 `net-helper`、Hub IPAM、本地 X25519 密钥与事务回滚）

- **目标：** 经维护者明确选择暂缓 P7 真机验收后，按 `docs/FABRIC-ROADMAP.md` 第 06–08 节独立实现 P8（Fabric Foundation），补齐 Hub 事务 IPAM、独立特权进程 `pierops-net-helper`、本地密钥生成、专属接口/路由/最小防火墙隔离及超时/重启自动回滚，默认保持写能力关闭。
- **改动：**
  - **权限与 v2 协议（`hub/internal/access/access.go`、`hub/protocol/v2/{ticket,ticket_test}.go`、`agent/protocol/v2/{ticket,ticket_test}.go`）：**
    - 新增细粒度写动作 `network.interface.write`（仅 `owner` 或获授该节点的 `operator` 允许，`viewer` 禁止）。
    - `v2.FabricAction` 新增 `keygen` / `stage` / `apply` / `commit` / `rollback` → `network.interface.write`，未知或未开放动作继续 fail-closed 拒绝。
  - **Hub 并发安全 IPAM 与 Revision CAS（`hub/internal/fabric/ipam{,_test}.go`、`hub/web/fabric/{client,foundation,client_test}.go`、`hub/web/api/access.go`、`hub/web/router/router.go`、`hub/web/platform/{access,dashboard}.js`）：**
    - 新增 `FabricNetwork` 与 `FabricAllocation` 模型及串行化事务存储：仅允许 RFC1918 / `100.64.0.0/10` 私有 IPv4（`/16`–`/29`）、专属接口 `pf0..pf99`、专用路由表 `51800..51899`；自动拒绝 `0.0.0.0/0` 与跨网络 CIDR 重叠；支持同节点幂等分配、并发分配无冲突、地址池耗尽检测与 `BumpRevision` 乐观 CAS。
    - 新增 REST 接口：`GET/POST /api/admin/fabric/networks`、`GET /api/admin/fabric/networks/:id/allocations`、`POST /api/admin/fabric/networks/:id/allocate`（owner-only）及 `POST /api/admin/fabric/nodes/:uuid/keygen`（`network.interface.write` 节点授权，仅返回并可选登记节点公钥）。
  - **独立特权进程 `pierops-net-helper`（`agent/internal/nethelper/{policy,keys,backend,backend_linux,backend_other,state,peercred_linux,peercred_other,server,client,nethelper_test}.go`、`agent/cmd/net-helper/main.go`、`packaging/agent/{net-helper.example.json,pierops-net-helper.service.example}`）：**
    - Unix domain socket（`0660`）+ Linux `SO_PEERCRED` 调用方 UID 白名单 + 独立 Hub Ed25519 票据验证与独立防重放 nonce 缓存。
    - 纯 Go `crypto/ecdh.X25519()` 本机生成 WireGuard 私钥，`0600` 原子写入 `<state_dir>/keys/<iface>.key`，对外仅返回公钥与指纹，永不暴露私钥。
    - 强制本机白名单（`pf0..pf99`、`allowed_cidrs`、`51800..51899`、拒绝默认路由与非受管接口）；`apply` 前先持久化 `pending_confirm` 恢复日志与截止时间，先应用独立 nftables 表 `inet pierops_fabric`（不清空宿主防火墙）再配置接口与路由；确认超时或 helper 崩溃/重启后自动回滚至上一 `committed` 状态；回滚失败进入 `quarantined` 隔离状态，禁止无界重试。
  - **Agent 转发与文档（`agent/cmd/flags/flag.go`、`agent/cmd/root.go`、`agent/server/fabric{,_test}.go`、`Makefile`、`docs/FABRIC.md`、`docs/FABRIC-SECURITY.md`、`docs/AGENT-POLICY.md`、`docs/ROADMAP.md`、`README.md`、`packaging/agent/agent.readonly.example.json`）：**
    - Agent 新增默认关闭开关 `enable_network_write`（`AGENT_ENABLE_NETWORK_WRITE`）与 `fabric_helper_socket`，开启后将 Hub 签名的写操作原样转发给本地 `pierops-net-helper`；`Makefile` 新增 `net-helper` 构建目标并纳入 `fmt-check`。
- **关键决定：**
  - `pierops-net-helper` 不信任 Agent 转发的“已校验”声明，而是要求 Agent 原样转发 Hub Ed25519 签名票据，由 helper 独立校验签名、节点 UUID、动作、参数摘要与重放，降低 Agent 失陷后的横向风险。
  - 回滚失败时显式进入持久化 `quarantined` 状态并拒绝后续自动重试，避免内核异常时出现网络震荡。
- **验证（macOS arm64，Go 1.26.11，普通用户）：**
  - `GOTOOLCHAIN=go1.26.11 make protocol-check fmt-check vet`（含 `GOOS=windows`）通过。
  - `go -C hub build`、`go -C agent build`、`go -C agent build ./cmd/net-helper` 三端二进制编译通过。
  - Hub 单测：`go -C hub test ./protocol/v2 ./internal/access ./internal/audit ./internal/fabric ./web/fabric ./web/docker ./web/agent ./web/router` 全部通过（含 25 并发 goroutine IPAM 无冲突、CIDR 重叠拒绝、地址池耗尽与 revision CAS）。
  - Agent 单测：`go -C agent test ./protocol/v2 ./internal/wireguard ./internal/nethelper ./internal/docker ./internal/localpolicy ./server` 全部通过（含接口/路由/默认路由白名单、`0600` 私钥权限与不泄漏断言、先防火墙后接口顺序、模拟重启超时自动回滚、回滚失败进入 quarantine、Unix socket `SO_PEERCRED` + Ed25519 票据与重放拒绝）。
  - `make check-public` 通过。
- **未完成事项与边界：** P7（只读发现）与 P8（`pierops-net-helper` 在 Linux 下的真实 `wg`/`ip`/`nft` 与 `SO_PEERCRED`、确认超时与重启回滚）均尚未在 Debian 13 真机/隔离环境实测；P9（声明式星型自动组网、双向 Peer 编排与计划预览）将在下一阶段实施。
- **对应提交：** 本次提交；前序 `9d7004b`。

## 2026-11-28 · 036 · P9 PierOps Fabric Orchestration（声明式 IPv4 星型自动组网、双向 Peer 编排与分阶段协调）

- **目标：** 按 `docs/FABRIC-ROADMAP.md` 第 05、07、08 节独立实现 P9（Fabric Orchestration），交付声明式 IPv4 星型拓扑规划器、双向 Peer 幂等同步、计划预览（Canonical Plan）、版本与摘要 CAS、分阶段协调与失败补偿回滚。
- **改动：**
  - **细粒度权限与 `net-helper` Peer 幂等同步（`hub/internal/access/access.go`、`agent/internal/nethelper/{policy,backend_linux,nethelper_test}.go`、`hub/web/platform/access.js`）：**
    - 新增 `network.peer.write` 写动作（仅 `owner` 或获授 `operator` 允许）。
    - `InterfaceSpec` 扩展 `Peers []PeerSpec`；`nethelper.Policy.ValidateSpec` 独立校验每个 Peer 的 32 字节 Base64 公钥、去重、`persistent_keepalive_sec`（`0..300`）、端点格式及所有 `AllowedIPs` 必须严格落在本机 `allowed_cidrs` 私网范围（拒绝 `0.0.0.0/0` 与越界网段）。
    - `LinuxBackend.ApplyInterface` 按目标 Peer 集合清理已移除旧 Peer 并更新目标 Peer，保证重复 apply 幂等。
  - **Hub 星型规划器与执行历史存储（`hub/internal/fabric/{ipam,planner,plan_store,planner_test}.go`）：**
    - 成员分配表扩展 `role`（`hub`/`spoke`）与 `listen_port`，`ConfigureMember` 保证每个星型网络最多 1 个 `hub` 并递增 `revision`。
    - `BuildStarPlan` 编译确定性双向星型计划（`hub` 侧对各 `spoke` 仅放行 `/32`，不开启未授权子网转发；`spoke` 侧连接 `hub` 端点并配置 `keepalive=25s`），自动检测缺失 `hub`/端点/公钥或重复公钥，并计算确定性 SHA-256 `plan_digest`。
    - 新增 `FabricPlanRun` / `FabricPlanNodeRun` 表，持久化每次编排的总状态与逐节点阶段状态（`committed` / `partial_committed` / `rolled_back` / `failed` / `unknown`）。
  - **Hub 分阶段协调器与 REST/UI（`hub/web/fabric/orchestrator{,_test}.go`、`hub/web/router/router.go`、`hub/web/platform/fabric.{html,js}`、`docs/{FABRIC,FABRIC-SECURITY,ROADMAP}.md`、`README.md`）：**
    - 新增 `PUT /api/admin/fabric/networks/:id/members/:uuid`、`GET /api/admin/fabric/networks/:id/plan`、`POST /api/admin/fabric/networks/:id/apply`、`GET /api/admin/fabric/networks/:id/runs`、`GET /api/admin/fabric/runs/:plan_id`。
    - `ExecuteStarPlan` 在派发前执行全目标节点 RBAC 预检（`network.interface.write` + `network.peer.write`）及 `base_revision` + `confirm_digest` CAS；按 `Stage` 全量预检 → `Apply` 先 hub 后 spoke（失败自动逆序补偿 `rollback`）→ `Commit` 全量提交并递增 `revision`（超时标为 `unknown` 与 `partial_committed`，不误判未执行）。
    - `/api/admin/fabric/ui` 新增 `owner` 可见的星型网络管理、IP 分配、角色/端点设置、本机公钥生成、计划预览、粘贴 `plan_digest` 二次确认执行及执行历史展示。
- **关键决定：**
  - 编排执行同时要求 `base_revision` 与 `confirm_digest` 匹配，并配合 Hub 进程级互斥锁，防止并发过期计划覆盖。
  - 核心节点对每个 `spoke` 仅配置 `/32` `AllowedIPs` 且维持 `inet pierops_fabric` 默认拒绝转发，直到 P10 交付完整跨节点细粒度 ACL 与密钥轮换，避免在 ACL 就绪前开放未授权子网转发。
- **验证（macOS arm64，Go 1.26.11，普通用户）：**
  - `GOTOOLCHAIN=go1.26.11 make protocol-check fmt-check vet`（含 `GOOS=windows`）通过。
  - Hub / Agent / `pierops-net-helper` 三端二进制编译通过。
  - Hub 单测：`go -C hub test ./protocol/v2 ./internal/access ./internal/audit ./internal/fabric ./web/fabric ./web/docker ./web/agent ./web/router` 全部通过（含 3 节点星型双向规划、确定性摘要、阻塞项检测、过期 CAS 拒绝、单节点失败逆序补偿回滚、commit 超时 `partial_committed` + `unknown` 追踪）。
  - Agent 单测：`go -C agent test ./protocol/v2 ./internal/wireguard ./internal/nethelper ./internal/docker ./internal/localpolicy ./server` 全部通过（含 `PeerSpec` 合法性、去重及 `0.0.0.0/0`/越界前缀拒绝）。
  - `make check-public` 通过。
- **未完成事项与边界：** P7–P9 尚未在 Debian 13 真机/多节点隔离环境中实测真实 WireGuard 隧道握手、跨节点回滚与断线恢复；P10（细粒度 ACL、跨网络隔离、密钥轮换与生产上线门槛）尚未实施。
- **对应提交：** 本次提交；前序 `a205704`。

## 2026-11-28 · 037 · P10 PierOps Fabric Security（细粒度默认拒绝 ACL、跨网络隔离、反欺骗与本地密钥轮换）

- **目标：** 按 `docs/FABRIC-ROADMAP.md` 第 06、09、10 节独立实现 P10（Fabric Security），交付默认拒绝细粒度 ACL、跨网络隔离、Peer 反源地址欺骗校验、本地 X25519 密钥轮换与安全门槛复核。
- **改动：**
  - **细粒度权限、v2 协议与 Agent 轮换开关（`hub/internal/access/access.go`、`hub/protocol/v2/{ticket,ticket_test}.go`、`agent/protocol/v2/{ticket,ticket_test}.go`、`agent/cmd/flags/flag.go`、`agent/cmd/root.go`、`agent/server/fabric{,_test}.go`）：**
    - 新增 `network.acl.write` 与 `network.key.rotate` 细粒度写动作；`v2.FabricAction` 新增 `rotate_key` → `network.key.rotate`。
    - Agent 新增默认关闭开关 `enable_network_key_rotate`（`AGENT_ENABLE_NETWORK_KEY_ROTATE`，受 `disable_web_ssh` 约束），仅开启后允许转发已签名的 `rotate_key` 请求至本地 `pierops-net-helper`。
  - **`net-helper` ACL 校验、反欺骗、独立接口 nftables 渲染与密钥轮换（`agent/internal/nethelper/{policy,nftables,backend_linux,keys,state,server,nethelper_test}.go`）：**
    - `InterfaceSpec` 扩展 `ACLRules []ACLRuleSpec`；`ValidateSpec` 校验协议（仅 `tcp`/`udp`/`icmp`）、端口范围（`1..65535`）、规则数量上限（64）、源/目标必须落在本机 `allowed_cidrs` 私网内；同时增加 Peer 反欺骗校验（拒绝冒充本机 IP 与 Peer 间 `AllowedIPs` 重叠）。
    - 新增 `RenderNftablesScript` 与按接口隔离的 nftables 表名 `inet pierops_fabric_<iface>`，绝不执行 `flush ruleset`、不覆盖宿主防火墙，在 `input` 与 `forward` 链均按 `established,related` → 明确白名单 → 默认 `drop` 执行。
    - 新增 `RotateKeypair` / `Manager.RotateKey`：以 `0600` 备份旧私钥至 `<iface>.key.prev`，原子生成新 X25519 私钥（`0600`），仅返回新公钥、新旧 KeyID 与单私钥切换窗口说明。
  - **Hub ACL 存储、跨网络隔离规划、REST 与 UI（`hub/internal/fabric/{acl,ipam,planner,planner_test}.go`、`hub/web/fabric/{client,client_test,orchestrator,security}.go`、`hub/web/api/access.go`、`hub/web/router/router.go`、`hub/web/platform/{access,dashboard,fabric}.js`、`hub/web/platform/fabric.html`、`docs/{FABRIC,FABRIC-SECURITY,AGENT-POLICY,ROADMAP}.md`、`README.md`、`packaging/agent/agent.readonly.example.json`）：**
    - 新增 `FabricACLRule` 存储，强校验源/目标节点必须同属当前网络（拒绝跨网络引用）并递增 `revision`；`BuildStarPlan` 按最小权限编译 ACL（`hub` 获得本网全部规则，`spoke` 仅获得目标指向本节点的规则）并纳入 `plan_digest`。
    - 新增 `GET/POST /api/admin/fabric/networks/:id/acls`、`DELETE /api/admin/fabric/networks/:id/acls/:rule_id` 及 `POST /api/admin/fabric/nodes/:uuid/rotate-key`（强制 `confirm="ROTATE"` 并自动更新 IPAM 公钥与 `revision`）；编排预检补充 `network.acl.write` 校验；`/api/admin/fabric/ui` 新增 ACL 规则管理与节点轮换密钥入口。
- **关键决定：**
  - nftables 表按接口命名为 `inet pierops_fabric_<iface>`，避免同一节点接入多个受管网络时互相清空规则，同时严格隔离宿主现有防火墙。
  - 轮换密钥后自动递增 `network.revision`，使任何旧计划 CAS 失效，强制操作者重新预览并下发新公钥至所有对端 Peer。
- **验证（macOS arm64，Go 1.26.11，普通用户）：**
  - `GOTOOLCHAIN=go1.26.11 make protocol-check fmt-check vet`（含 `GOOS=windows`）通过。
  - Hub / Agent / `pierops-net-helper` 三端二进制编译通过。
  - Hub 单测：`go -C hub test ./protocol/v2 ./internal/access ./internal/audit ./internal/fabric ./web/fabric ./web/docker ./web/agent ./web/router` 全部通过（含跨网络 ACL 拒绝、最小权限 ACL 编译）。
  - Agent 单测：`go -C agent test ./protocol/v2 ./internal/wireguard ./internal/nethelper ./internal/docker ./internal/localpolicy ./server` 全部通过（含反源地址欺骗、Peer 重叠拒绝、ACL 合法性/非法拒绝、nftables 默认拒绝脚本渲染、密钥轮换 `0600` 备份与无私钥泄漏断言）。
  - `make check-public` 通过。
- **未完成事项与边界：** P7–P10 已完成本地实现与单测，但尚未在 Debian 13 真机/隔离 Linux 环境中完成真实 WireGuard/nftables 抓包、回滚与密钥轮换实机验收；生产级网络写能力开放前须完成该实机门槛验证。后续可选阶段为 P11（多核心/复杂拓扑）与 P12（可选 Gateway 服务发布）。
- **对应提交：** 本次提交；前序 `d8b6538`。

## 2026-11-28 · 038 · 增加 GitHub Actions Linux Agent / Net-Helper 发布流水线

- **目标：** 满足不将编译产物提交 Git 历史的公开仓库卫生边界，同时支持在无 Go 环境的 Debian 13 节点上直接从 GitHub Releases 下载校验过的 `pierops-agent` 与 `pierops-net-helper` 二进制。
- **改动：**
  - 新增 `.github/workflows/release-agent.yml`：推送 `v*` 标签或手动触发时，在 `ubuntu-24.04` 上以 Go `1.26.x` 交叉编译 `linux/amd64` 与 `linux/arm64` 的 `pierops-agent`、`pierops-net-helper`，连同 `pierops-net-helper.service` 与 `SHA256SUMS` 自动发布到 GitHub Release（含 `-` 后缀标签自动标记为 prerelease）。
- **验证：** 工作流语法与仓库边界检查完成；随后推送标签 `v0.10.0-rc1` 由 GitHub Actions 实际产出 Release 资产供 Debian 13 节点拉取。
- **对应提交：** 本次提交；前序 `a578b97`。

## 2026-11-28 · 039 · P7–P10 Debian 13 单节点实机合验通过

- **目标：** 记录 PierOps Fabric P7–P10（提交 `f67eb07` / 预发布 `v0.10.0-rc1`）在两台公网 Debian 13（1 台 Hub + 1 台 Agent）环境中的实机合验结果与剩余多节点验证边界。
- **改动：**
  - 更新 `docs/ROADMAP.md` 当前进度，记录 P7–P10 单节点 Debian 13 实机核验已通过。
- **实机验证（Debian 13 x86_64，Hub Docker Compose 重建 + GitHub Release `v0.10.0-rc1` 静态二进制与 `SHA256SUMS` 校验）：**
  - **独立特权进程与 socket 隔离（P8）：** `pierops-net-helper.service` 正常常驻运行（内存约 `2.5M`），监听 `/run/pierops/net-helper.sock`（`srw-rw----` / `0660`）；非特权用户 `pierops-exec` 连接直接被拒（`PermissionError: [Errno 13] Permission denied`）。
  - **总览与能力上报：** `/api/admin/dashboard/ui` 显示 Agent `v0.10.0-rc1` 在线、`v3 ✓` 与 `network.read` / `network.interface.write` / `network.key.rotate` 全部本地能力徽章及 `Fabric` 入口。
  - **只读发现（P7）：** `/api/admin/fabric/ui` 准确识别 `平台：linux · wg 命令：已找到 · 实际：无活动接口 · 只读观察（未接管）`。
  - **IPAM、本地 `0600` 密钥与轮换（P8 + P10）：** 创建 `test-star`（`10.66.0.0/24` / `pf0` / `51820`）、分配 `10.66.0.1`、本机生成公钥并执行 `ROTATE` 轮换后，网络版本准确推进至 `rev 4`；节点侧 `/var/lib/pierops-net-helper/keys/` 目录权限 `0700`，`pf0.key` 与 `pf0.key.prev` 权限均为 `0600`（各 45 字节），页面与接口仅见公钥、无私钥暴露。
  - **星型计划预览与阻塞校验（P9 + P10）：** 单节点状态下点击生成星型计划预览，正确输出 `plan_id`、`plan_digest`、`base_revision=4 -> target_revision=5`、默认拒绝与隔离表警告，并准确标记 `存在阻塞项 (Not Ready)` 禁止下发。
- **未完成事项与边界：** 本轮实机环境为单 Agent 节点，尚未实测 2+ Agent 节点间的真实 WireGuard `pf0` 隧道握手、`inet pierops_fabric_pf0` 实网抓包及跨节点回滚；待接入第 2 台 Agent 后即可直接复验完整星型下发与 ACL 放行/拒绝。
- **对应提交：** 本次提交；前序 `f67eb07`。

## 2026-11-28 · 040 · 归档 PierOps Identity（节点身份与自动化交付）开发规划（P10.1–P10.6）

- **目标：** 将维护者提供的 `PierOps Identity` 开发规划书（`PO-IDENTITY-PLAN-001` v0.1）归档至仓库，并将其 P10.1–P10.6 插入路线纳入总开发规划索引。
- **改动：**
  - 新增 `docs/IDENTITY-ROADMAP.md`（原样归档规划正文；同步审阅的 PDF 为同版归档快照，仓库仅入库 Markdown 正文）。
  - 更新 `docs/ROADMAP.md` 与 `README.md`：在路线表中加入 P10.1–P10.6（规划草案，插入于 P11/P12 之前），明确标注为待确认设计提案、非已实现能力。
- **关键决定：**
  - 遵循规划书第 11.1 节约束：仅归档规划基线，不生成真实 CA 或凭证、不宣称已实现 mTLS/安装器能力；后续按 `P10.1`（先核查并修复 CI 与高风险错误忽略点，补齐多节点数据平面验收）→ `P10.2 PKI` → `P10.3 Enrollment` → `P10.4 mTLS` → `P10.5 Provisioning` → `P10.6 Delivery` 的顺序分阶段独立提交。
- **验证：** 文档归档与链接核对完成，`git status` 干净；无生产代码变更。
- **对应提交：** 本次提交；前序 `6ff777e`。

## 2026-11-28 · 041 · P10.1 修复 Linux Unix socket 提前关闭 ECONNRESET、单测竞态与密钥备份错误检查

- **目标：** 响应 `docs/IDENTITY-ROADMAP.md` P10.1 前置关口，定位并修复自 P8 (`a205704`) 起在 Linux CI 上导致 `Test, vet and repository checks` 失败的 `net-helper` 缺陷，并收紧密钥备份写盘错误处理。
- **根因与改动：**
  - `agent/internal/nethelper/server.go`：非授权 peer UID 被拒时，`handleConn` 原先写入拒绝响应后直接关闭 Unix socket 而未 `CloseWrite()` 或排空内核接收缓冲区中的客户端请求字节；在 Linux 内核下这会触发对端 `ECONNRESET`，导致 `ForwardToHelper` 读响应报错。现改为写入响应后 `CloseWrite()` 并在上限内排空未读字节再关闭。
  - `agent/internal/nethelper/nethelper_test.go`：`TestUnixSocketPeerCredTicketAndReplayProtection` 原先在 `Serve` 运行期间修改 `srv.peerUIDFn` 存在数据竞态（经 `go test -race` 复现确认）；改为独立配置未授权测试 server 实例后再启动 `Serve`，彻底消除竞态。
  - `agent/internal/nethelper/keys.go`：`RotateKeypair` 备份旧私钥至 `.prev` 时不再忽略 `WriteFile` / `Chmod` 错误，失败立即中止轮换并返回错误。
- **验证（macOS arm64，Go 1.26.11）：**
  - `make protocol-check fmt-check vet` 及 `GOOS=linux GOARCH=amd64 go -C agent vet ./...` 通过。
  - `go -C agent test -race -v ./internal/nethelper ./internal/wireguard ./server` 全部通过（0 data race）。
  - `go -C hub test -race ./internal/fabric ./web/fabric ./internal/access ./web/router ./protocol/v2 ./web/agent` 全部通过（0 data race）。
- **边界：** 推送后以 GitHub Actions `ubuntu-24.04` 实测 CI 全绿为准；如 CI 仍有其他失败项将按实际日志继续修复。
- **对应提交：** 本次提交；前序 `3088d55`。

## 2026-11-28 · 042 · P10.1 加固 `pierops-net-helper` 策略路由、nftables 隔离、持久防重放与内核态收敛校验

- **目标：** 响应 P10.1 网络执行层与路由/防火墙审计，关闭 `backend_linux.go` 中的高风险错误忽略、补齐专用路由表策略路由与核心节点按接口转发、强化 nftables 三链隔离、持久化防重放缓存与重启已提交配置恢复。
- **发现与修复：**
  - **`agent/internal/nethelper/backend_linux.go`（高危）：**
    - 拒绝误接管同名非 WireGuard 接口（先查 `ip -d link show` 确认类型为 `wireguard`）。
    - 查询现有 Peer 或删除已撤销 Peer 失败时不再忽略错误，确保撤销公钥不会残留访问权限。
    - `ip address replace` 启用 `noprefixroute`（避免污染宿主 `main` 路由表），并为专用路由表 `51800..51899` 同步创建/清理固定优先级 `ip rule`（`10000..10099`），确保数据包真正走专用路由表。
    - 仅在 `spec.EnableForwarding == true`（星型 `hub` 节点）时设置 `/proc/sys/net/ipv4/conf/<iface>/forwarding=1`，绝不无条件修改全局 `ip_forward` 或 `eth0`。
    - 删除接口、清理路由表/策略规则、删除 nftables 表区分“资源不存在（幂等）”与真实执行失败，避免回滚掩盖错误。
    - `ApplyFirewall` 与 `ApplyInterface` 完成后重新读取内核实际状态（`nft list table`、`wg show peers`、`ip -4 addr show`）校验收敛。
  - **`agent/internal/nethelper/nftables.go` & `hub/internal/fabric/planner.go`（高危）：**
    - `forward` 链允许规则仅在 `EnableForwarding == true` 时生成，且强制同时匹配 `iifname "<iface>" oifname "<iface>"`，彻底阻断跨 Fabric 网络与宿主网卡转发。
    - 新增 `output` 链，仅允许发往 `spec.AllowedRoutes` 的出站流量通过 `<iface>`，其余默认 `drop`。
    - 星型规划器仅对 `hub` 节点下发 `EnableForwarding: true` 并纳入 `plan_digest`。
  - **`agent/internal/nethelper/keys.go`（中高危）：**
    - 新增 `ensureNoSymlinkPath` 与 `writeFileAtomic0600`（`O_CREATE|O_EXCL` 临时文件 + `0600` + `Sync` + 原子 `Rename`），对私钥、`.prev` 备份及状态文件全面防符号链接与非原子写入。
  - **`agent/internal/nethelper/server.go` & `state.go` & `agent/cmd/net-helper/main.go`（中高危）：**
    - Unix socket 服务增加并发上限信号量（16）与拒绝连接排空短超时（2 秒）。
    - 防重放 nonce 缓存原子持久化至 `<state_dir>/replay.json`（`0600`），`net-helper` 进程重启后仍拒绝 90 秒有效期内的已消费票据。
    - 新增 `Manager.RestoreCommitted`，重启恢复过期 pending 事务后自动重放已提交配置（先防火墙后接口）。
- **验证（macOS arm64，Go 1.26.11）：**
  - `make protocol-check fmt-check vet` 与 `GOOS=linux GOARCH=amd64 go -C agent vet ./...` 通过。
  - 全部 12 个核心安全包 `-race` 测试通过（新增 `TestP101SymlinkDefensePersistentReplayAndCommittedRestore` 及 `spoke` 无转发规则、`output` 链限制断言）。
- **边界：** 真实 Linux 内核 `ip rule` / `noprefixroute` / `wg` / `nft` 数据平面实测将在下一提交的 3 节点 `ip netns` 自动化集成测试与 GitHub Actions CI 中验证。
- **对应提交：** 本次提交；前序 `be594d7`。

## 2026-11-28 · 043 · P10.1 接入核心安全模块 Race Detector 与 3 节点 Linux Network Namespace 自动化集成测试

- **目标：** 补齐 P10.1 要求的 CI 核心安全模块 `-race` 检测及 3 节点真实 Linux 内核（`ip netns` + WireGuard + `ip rule` + `nftables`）自动化集成验收流水线。
- **改动：**
  - `Makefile`：新增 `make test-race` 目标，覆盖 Hub（`access`/`audit`/`web/agent`/`internal/fabric`/`web/fabric`/`protocol/v2`/`web/router`）与 Agent（`localpolicy`/`wireguard`/`nethelper`/`protocol/v2`/`server`）全部 12 个核心安全包。
  - `agent/internal/nethelper/linux_netns_integration_test.go`（`//go:build linux && integration`）与 `scripts/test-fabric-netns.sh`：构建 3 个隔离 Linux 网络命名空间（`p101-hub`、`p101-sp1`、`p101-sp2`）及独立虚拟桥接底层网，运行 3 个真实 `pierops-net-helper` 进程，实测：本地 `0600` X25519 密钥生成、`noprefixroute` 主表零污染与 `table 51820` 策略路由、默认拒绝阻断 ICMP、ICMP/TCP 18080/UDP 18081 ACL 放行与 TCP 18082 拒绝、边缘节点经核心转发与真实 WireGuard 握手、Peer 撤权阻断、密钥轮换与重握手、helper 崩溃+确认超时本地自动回滚。
  - `.github/workflows/ci.yml`：在 `test` 任务新增 `make test-race`，并新增 `fabric-linux-integration` 任务在 `ubuntu-24.04` 上以特权执行 `scripts/test-fabric-netns.sh`。
  - 同步更新 `docs/FABRIC.md` 与 `docs/FABRIC-SECURITY.md`（明确 ACL 撤权后 `ct state established,related` 既有连接语义）。
- **验证（macOS arm64，Go 1.26.11）：**
  - `GOOS=linux GOARCH=amd64 go -C agent test -tags=integration -c ./internal/nethelper` 交叉编译通过。
  - `make protocol-check fmt-check vet test-race` 全部通过。
- **边界：** 远端 GitHub Actions `ubuntu-24.04` 上 `test`（含 `-race`）、`vulnerabilities` 与 `fabric-linux-integration` 的真实执行结果将在推送后核验确认。
- **对应提交：** 本次提交；前序 `c37f04e`。

## 2026-11-28 · 044 · P10.1 修复 3 节点 netns 集成测试重启等待遗留 socket 竞态

- **目标：** 修复 Run #29（`7a5c515`）中 `Fabric 3-node Linux netns integration` 第 6 步（helper 崩溃+确认超时自动回滚）的测试等待竞态。
- **根因与改动：**
  - Run #29 确认 `Test, vet and repository checks`（含 `make test-race`）、`Known vulnerabilities` 以及 3 节点 netns 的真实 WireGuard 握手、策略路由（`noprefixroute` + `table 51820`）、ICMP/TCP/UDP ACL 放行与拒绝、核心节点转发、Peer 撤权与密钥轮换全部通过。
  - 唯一失败点在于 `stopHelper` 硬杀进程后遗留了旧 `sp1.sock`，导致 `startHelperInNetns` 的 `os.Stat(n.sockPath)` 在新 `pierops-net-helper` 尚未执行完 `RecoverExpired()` 前即立刻返回，提前读取到了回滚前的 `10.66.0.99/24`。
  - 修复：`agent/internal/nethelper/linux_netns_integration_test.go` 在 `startHelperInNetns` 启动前清理遗留 socket，确保仅在新进程完成 `RecoverExpired()` + `RestoreCommitted()` 并重新绑定 socket 后才继续校验内核地址。
- **验证：** `GOOS=linux GOARCH=amd64 go -C agent test -tags=integration -c ./internal/nethelper` 交叉编译通过；推送后核验 GitHub Actions 三项任务全部通过。
- **对应提交：** 本次提交；前序 `7a5c515`。

## 2026-11-28 · 045 · P10.1 修复上游 `jsruntime/child_process` 管道未读完即 `cmd.Wait()` 导致的 CI 偶发失败

- **目标：** 根治 Run #30 (`a99c7d9`) 与 Run #31 (`aa3fc0c`) 中 `hub/pkg/jsruntime` `TestChildProcessPermissionAndExecution` 偶发失败问题，确保单次 CI Run 全部三项任务（全量测试+`-race`、漏洞扫描、3 节点 Linux netns 集成）稳定全绿。
- **根因与改动：**
  - `hub/pkg/jsruntime/child_process/child_process.go`：`spawnChild` 原先在独立 goroutine 中立即调用 `cmd.Wait()`，与 `pipeChildOutput` 读取 `StdoutPipe`/`StderrPipe` 并发竞争（违反 Go `os/exec` 要求“必须等所有 pipe 读取完毕后再调用 `Wait()`”），在快速调度的 Linux CI 上会导致管道提前关闭或 `"close"` 事件早于最后一块 `stdout` 触发。
  - 修复：引入 `sync.WaitGroup` 等待 `stdout`/`stderr` 读取 goroutine 全部完成后再调用 `cmd.Wait()` 与触发 `"exit"`/`"close"`。
- **验证：** 本地 `go -C hub test -count=20 ./pkg/jsruntime -run TestChildProcessPermissionAndExecution` 20/20 通过；`make vet` 通过；推送后核验远端 GitHub Actions Run #32 三项任务全部通过。
- **对应提交：** 本次提交；前序 `aa3fc0c`。

## 2026-11-28 · 046 · P10.1 最终收尾：资源所有权显式证明、全量内核收敛核验与 TCP 真实监听测试

- **目标：** 完成独立源码审查提出的 P10.1 三项收尾加固（真实 TCP 18082 监听测试消除 `ECONNREFUSED` 假阳性、内核资源所有权显式证明防误接管/防误删、内核实际状态深度收敛验证），作为进入 P10.2 前的独立提交并通过远端 CI。
- **改动：**
  - `agent/internal/nethelper/verify.go`、`backend.go`、`backend_linux.go`、`backend_other.go`、`nftables.go`、`state.go`、`server.go`：
    1. **资源所有权证明**：新增 `Backend.CheckPreexistingResources`，在首次纳管（`!st.Managed && st.Committed == nil`）的 `Stage`/`Apply` 阶段检查内核是否已存在同名接口、专用表路由、冲突 `ip rule` 或同名 nftables 表，任一存在即 fail-closed 拒绝且绝不触发回滚清理；受管网卡写入 `alias pierops-fabric:<iface>`，受管 nftables 表写入 `comment "pierops-fabric:<iface>"`，更新与 `RemoveInterface`/`RemoveFirewall`/`Rollback` 均校验所有权标记，拒绝覆盖或删除非 PierOps 资源。
    2. **全量内核态收敛核验**：`ApplyFirewall` 与 `ApplyInterface` 完成后重读并严格校验：网卡 `UP` 状态与 `alias`、`wg` 监听端口、Peer 集合与逐 Peer 精确 `AllowedIPs` 前缀、接口 IPv4 CIDR（含掩码位数）与 `noprefixroute`、`main` 路由表零残留、专用路由表前缀集合、`ip rule` 优先级与目标、`forwarding` sysctl 实际值（`1`/`0`），以及 nftables `input`/`forward`/`output` 三链 ACL、出站路由与默认 `drop` 规则。
  - `agent/internal/nethelper/linux_netns_integration_test.go`：
    - 在 `sp2`（`10.66.0.3:18082`）启动持久 TCP 监听服务并先在 `sp2` 本机确认监听就绪，随后依次实测 `sp1 -> sp2:18082` **未授权拒绝（排除 `ECONNREFUSED` 假阳性）→ ACL 放行连通 → ACL 撤权阻断 → ACL 重新授权恢复连通**；
    - 新增真实内核下预先手工创建无标记 `pf1` WireGuard 接口的场景，验证 `stage`/`apply`/`rollback` 全部拒绝接管且不删除既有 `pf1`。
  - `agent/internal/nethelper/nethelper_test.go`：新增 `TestP101PreexistingResourceOwnershipAndKernelVerification` 覆盖所有权拒绝、无删回滚与全部内核状态解析校验器正反用例。
  - 同步更新 `docs/FABRIC.md` 与 `docs/FABRIC-SECURITY.md`。
- **验证（macOS arm64，Go 1.26.11）：**
  - `make protocol-check fmt-check vet test-race check-public` 全部通过。
  - `GOOS=linux GOARCH=amd64 go -C agent vet ./...` 与 `go -C agent test -tags=integration -c ./internal/nethelper` 通过。
  - 推送后核验远端 GitHub Actions 三项任务（含 3 节点真实 Linux netns 内核集成测试）全部通过。
- **边界：** 真实公网跨地域多 VPS 数据平面验收保留为 Fabric 生产上线前强制关口。
- **对应提交：** 本次提交；前序 `c9ca683`。


## 2026-11-28 · 047 · P10.2 实现 PierOps Identity 两级 Ed25519 PKI、受控签发持久化与离线 CA 工具

- **目标：** 在确认提交 `fc4524a`（P10.1 最终收尾）远端 GitHub Actions Run #33 三项任务全部通过后，按 `docs/IDENTITY-ROADMAP.md`（`PO-IDENTITY-PLAN-001`）实施 P10.2 — PierOps PKI，建立离线 Root CA + 在线槽位化 Issuing CA + 72 小时 Agent `ClientAuth` 短期证书基础设施、零信任 CSR 校验、SQLite 正向登记与撤销模型及离线管理工具，不提前实现 P10.3–P10.6。
- **改动：**
  - `hub/internal/pki/ca.go`、`csr.go`、`issuer.go`、`storage.go`、`store.go`：
    1. **两级 Ed25519 证书模型与四权隔离**：纯 Go 标准库实现离线 Root CA（默认 10 年，`IsCA=true, MaxPathLen=1`）、在线 Issuing CA（默认 1 年，`IsCA=true, MaxPathLen=0, MaxPathLenZero=true`）与 Agent 客户端证书（默认 72 小时，`IsCA=false`，仅 `ClientAuth` EKU，单一 URI SAN `spiffe://<trust_domain>/node/<uuid>`，128 位密码学随机正整数序列号）。`LoadIssuingAuthority` 显式拒绝在线加载自签名 Root CA 私钥（`ErrRootKeyForbiddenOnline`）、拒绝复用 Hub Ed25519 票据签名公钥（`ErrKeyReuseForbidden`），并与 Hub `ServerAuth` TLS 证书及 WireGuard 密钥严格分离。
    2. **严格 CSR 校验与服务端受控构造**：`ValidateNodeCSR` 限制 `<= 16 KiB`、单 PEM 块、合法 `PureEd25519` 自签名，拒绝 RSA/ECDSA、拒绝 `BasicConstraints`/`KeyUsage`/`ExtKeyUsage` 等任何非 SAN 扩展、拒绝 DNS/IP/Email/多 URI SAN 及跨节点 UUID 冒用；签发模板完全由服务端可信上下文构造，绝不复制 CSR 扩展，也绝不生成或保存 Agent 私钥。支持父级 CA 有效期上限默认拒绝（`ErrValidityExceedsCA`）及显式安全截断（`ClampToCA`/`ClampToParent`）。
    3. **槽位化密钥存储与无缝轮换**：`storage.go` 强制 `0700` 目录、`0600` 私钥、`os.Lstat` 防符号链接、独占临时文件 `fsync` + 原子 `rename` + 父目录 `fsync`，拒绝覆盖已有私钥；Issuing CA 按不可变槽位（`issuers/<slot>/`）轮换并自动合成含未过期旧 Issuing CA 的 `client-ca-bundle.crt` 重叠验证束。
    4. **SQLite 正向登记、事务防逃逸与备份恢复一致性**：新增 `pki_node_identities`、`pki_node_certificates`、`pki_identity_audits` 三张表；`IssueAndRegister` 在单事务失败时立即丢弃内存证书（杜绝未登记幽灵证书）；`VerifyRegisteredClientCertificate` 同时要求三层密码学链有效且命中数据库正向 `active` 记录（确保 `VACUUM INTO` 备份恢复后旧撤销持续生效、快照后未登记证书 fail-closed 拒绝）。
  - `hub/internal/server/bootstrap.go`：接入 `pki.InitFromEnv`，未配置 PKI 环境变量时保持身份功能安全关闭且绝不静默生成 Root CA；配置异常或权限不安全时 fail-closed 中止启动。
  - `hub/cmd/pierops-pki/main.go` 与 `Makefile`：新增 `pierops-pki` 独立离线/槽位管理工具（`init-root`、`init-issuing`、`sign-issuing`、`activate-issuing`、`inspect`、`verify-chain`）及 `make pki-tool`，并将 `./internal/pki` 与 `hub/cmd/pierops-pki` 纳入 `PIEROPS_GO_DIRS` 与 `make test-race`。
  - `hub/internal/pki/pki_test.go`：新增覆盖全部 14 类安全场景的单测与集成测试（含 TLS 1.3 mTLS 内存握手、越权 4 层 Sub-CA 路径长度拦截、24 协程并发 `-race` 签发、槽位轮换重叠验证、数据库事务失败回滚与 `VACUUM INTO` 备份恢复一致性、CLI 全流程）。
  - 新增 `docs/PKI.md`，同步更新 `README.md`、`docs/ROADMAP.md`、`docs/ARCHITECTURE.md`。
- **验证（macOS arm64，Go 1.26.11）：**
  - `go -C hub test -race -v ./internal/pki` 全部通过。
  - `make pki-tool protocol-check fmt-check vet test-race check-public` 全部通过；Hub（除既有 macOS 特有 2 个上游 `jsruntime` 用例外全量包）与 Agent 全量包回归通过。
  - 推送后主动核验远端 GitHub Actions 三项任务全部通过。
- **未完成事项与边界：** 本阶段不开放缺少 Enrollment 保护的公网证书签发 HTTP 路由，不启用在线 mTLS 节点接入，也不在正式 VPS 生成生产 CA；等待维护者审查确认后进入 P10.3（Enrollment）。
- **对应提交：** 本次提交；前序 `fc4524a`。


## 2026-11-28 · 048 · P10.2 最终安全收尾：防撤销回退账本、完整证书绑定、事务化槽位切换与 CA 白名单

- **目标：** 完成独立审查提出的 P10.2 四项安全收尾（0.1 数据库恢复防撤销状态回退、0.2 完整证书身份绑定、0.3 事务化 CA 槽位切换、0.4 签发 CA 白名单与路径/TOCTOU 加固），作为进入 P10.3 前的独立提交并通过远端 CI。
- **改动：**
  - `hub/internal/pki/revocation.go`、`store.go`：
    - 新增独立于 SQLite 的外部撤销账本 `<pki_dir>/revocation-ledger.json`（`0600`）与 SQLite 单调水位表 `pki_revocation_watermarks`；恢复旧数据库快照时可拦截快照后已撤销的证书（`ErrCertificateRevoked` / `ErrIdentityRevoked`）并在水位落后或账本丢失/损坏时 fail-closed（`ErrRevocationIntegrityLost`），提供 `ReconcileRevocationsFromLedger` 与 `ReestablishRevocationTrust` 管理员恢复接口，并在 `docs/PKI.md` 如实界定本地全盘回滚边界。
    - `NodeCertificate` 新增 `cert_fingerprint`（完整 DER SHA-256）、`key_usage` 与 `ext_key_usage`，`VerifyRegisteredClientCertificate` 全字段严格绑定校验；抽取 `IssueAndRegisterTx` 为 P10.3 共享单事务做准备。
  - `hub/internal/pki/storage.go`、`storage_unix.go`、`storage_other.go`、`issuer.go`、`hub/cmd/pierops-pki/main.go`：
    - `ActivateIssuingSlot` 改为不可变槽位信任束（`bundles/<slot>.bundle.crt`）先完整预验证再原子切换 `active_slot`，任意错误或并发激活均不破坏上一代生效配置。
    - `issuer-registry.json` 明确区分 `active`、`overlap`、`retired`、`revoked`；`VerifyClientCertificateChain` 强制校验中间 CA 必须命中 `active`/`overlap` 白名单，拒绝客户端重新提交已移除/退役/撤销的中间证书（`ErrIssuerRevoked`），CLI 新增 `retire-issuing` 与 `revoke-issuing`。
    - 路径检查升级为逐级祖先 `os.Lstat` + UID 所有权核查 + Unix `O_NOFOLLOW` 读取，并在 `docs/PKI.md` 说明内核级父目录 TOCTOU 边界。
  - `hub/internal/pki/pki_test.go`：新增 `TestP102CloseoutRevocationAntiRollbackBindingAndSlotLifecycle` 覆盖 0.1–0.4 全部正反安全用例。
- **验证（macOS arm64，Go 1.26.11）：**
  - `go -C hub test -race -v ./internal/pki` 10 个测试集全部通过。
  - `make pki-tool protocol-check fmt-check vet test-race check-public` 全部通过；推送后核验远端 GitHub Actions Run 三项任务全绿。
- **对应提交：** 本次提交；前序 `f0bd6fe`。


## 2026-11-28 · 049 · P10.3 实现 PierOps Identity 节点注册（Enrollment Grant、单事务签发、丢失响应恢复与 Agent 客户端）

- **目标：** 在确认提交 `40302e5`（P10.2 安全收尾）远端 GitHub Actions Run #35 三项任务全部通过后，按 `docs/IDENTITY-ROADMAP.md`（`PO-IDENTITY-PLAN-001`）实施 P10.3 — Enrollment，交付完整可控的节点注册闭环，不提前开启 P10.4 mTLS 在线接入、P10.5 通用配置或 P10.6 安装器。
- **改动：**
  - `hub/internal/enrollment/enrollment.go`：
    1. 新增 `EnrollmentGrant`（`pki_enrollment_grants`）、`EnrollmentRecoveryChallenge`（`pki_enrollment_challenges`）、`EnrollmentAuditEvent`（`pki_enrollment_audits`）；256-bit 一次性凭证仅在创建时展示一次，数据库仅存 SHA-256 摘要，绝不写入日志/审计/错误文本。
    2. `Redeem` 在单一互斥锁 + 单一 SQLite 事务中调用 `pki.Service.IssueAndRegisterTx(tx, ...)` 并通过 `WHERE status='pending'` 原子消费 Grant，避免“签发成功但凭证未消费”或“DB 失败返回孤立证书”。
    3. 丢失响应恢复（`IssueRecoveryChallenge` / `CompleteRecovery`）：严格绑定原 Grant、`request_id`、CSR 指纹、节点公钥指纹及 60 秒单次 Ed25519 私钥签名挑战，仅在恢复窗口内返回原已登记证书，绝不重签或换钥；未消费/无效/过期/撤销/重放统一返回无枚举外部错误。
  - `hub/web/enrollment/handler.go`、`hub/web/platform/enrollment.{go,html,js}`、`hub/web/router/router.go`、`hub/internal/server/runtime.go`：
    - 新增 `/api/enrollment/v1/{bootstrap,redeem,recover/challenge,recover/complete}`（Per-IP 限流 30/min、并发上限 16、`32 KiB` `MaxBytesReader`、`DisallowUnknownFields`、PKI 未配置时返回 `503`）与 Owner-only 管理接口 `/api/admin/enrollment/{ui,ui.js,grants,grants/:id/revoke,identities,audits}`；`http.Server` 增加 `ReadHeaderTimeout: 10s`。
  - `agent/internal/enrollment/client.go` 与 `agent/cmd/enroll.go`：
    - 独立实现在 Agent Go 模块（不导入 Hub 私有包），通过 stdin 读取一次性凭证，强制 HTTPS TLS 验证（禁用 `InsecureSkipVerify` 与 TOFU），本地生成 `0600` Ed25519 私钥与 CSR，落盘 `pending_enrollment.json` 断点检查点（不含凭证），严格校验证书公钥/EKU/SPIFFE SAN/签名链后再落盘，支持中断后自动通过恢复挑战取回原证书。
  - `hub/internal/enrollment/enrollment_test.go`、`hub/web/enrollment/handler_test.go`、`agent/internal/enrollment/client_test.go` 与 `Makefile`：
    - 纳入 `PIEROPS_GO_DIRS` 与 `make test-race`，新增 16 协程并发兑换竞态、SAN 冒用、DB 事务回滚、丢失响应恢复、挑战重放、公钥替换、错误 HTTPS 证书、返回公钥不匹配及未配置关闭等测试。
  - 新增 `docs/ENROLLMENT.md`，同步更新 `README.md`、`docs/ROADMAP.md`、`docs/ARCHITECTURE.md`、`docs/PKI.md`。
- **验证（macOS arm64，Go 1.26.11）：**
  - `make protocol-check fmt-check vet test-race check-public` 全部通过。
  - 推送后主动核验远端 GitHub Actions Run 三项任务（含全量测试 + `-race`、`govulncheck`、3 节点 Linux netns 集成）全部通过。
- **未完成事项与边界：** 本阶段未启用正式 TLS 1.3 mTLS 在线数据/控制监听器（P10.4）、旧静态 Token 正式迁移、签名期望配置下发（P10.5）或完整 systemd 安装器（P10.6）；等待维护者审查确认后进入 P10.4。
- **对应提交：** 本次提交；前序 `40302e5`。

## 2026-11-28 · 050 · Codex 重新接管与 P10.3 注册 HTTP 边界收尾

- **执行者与基线：** Codex；从干净的 `main@8d01f36` 安全快进到远端 `23c9907`，未重置、覆盖或回退任何已有成果。以实际源码、文档和测试重建基线，不沿用早期会话的功能判断。
- **目标与改动：** 按新任务书 Section 0.1 先修复注册 HTTP 边界。Agent 注册客户端明确拒绝全部重定向，严格接受无凭据、无 query/fragment/非根路径的规范化 HTTPS origin，拒绝无效端口；外部错误正文与数据解析错误不直接输出。新增隔离 HTTPS/HTTP 回归用例。
- **验证：** 原实现上的 Endpoint、重定向与错误反射回归先失败，证实实际缺口；修复后 Agent Enrollment 全包 Race Detector 通过。测试包括错误服务端 CA、丢失响应恢复与密钥不匹配，未降低原有断言。所有凭据均为测试虚构值。
- **基线检查：** 通过 GitHub 连接器重新核验 Run #35（46136641646）与 Run #36（46137799944），两次的全量测试/静态检查/核心 race、漏洞扫描、三节点真实 Linux netns 三任务均为 success。本机 `make protocol-check fmt-check` 通过。改用本机已有 Go 1.26.11 运行基线；macOS 上 `make test` 在既有 `pkg/jsruntime` 的进程指标不支持与 `/var` 路径解析两项测试失败，Hub 其余包通过，Makefile 因此尚未自动执行 Agent 全量，已另行执行；不删测试、不扩大跳过。初次独立模块缓存未包含工具链，随后直接选用已安装工具链，未修改项目语言版本。
- **边界与下一步：** 本提交只完成 Section 0.1。恢复状态机、CA Generation、恢复链、Agent 身份落盘与公网入口边界仍需继续；Section 0 全部通过独立远端 CI 前不进入 P10.4，不涉及生产 CA 或正式 VPS。
- **对应提交：** 本次提交。

## 2026-11-28 · 051 · Codex P10.3 公网入口、代理信任与资源边界收尾

- **目标与改动：** 按 Section 0.6 将正文大小与真实读取时限放到 HTTP 最外层，注册路由不再由全局 Legacy 身份解析读取凭证；仅公开四个有 Grant 校验的 POST 入口。Hub 代理信任默认禁用，显式代理 IP/CIDR 配置拒绝 `/0`；限流桶过期清理、容量上限与全局限额，监听器有界连接容量覆盖慢头部及 WebSocket；失败审计与过期挑战有界保留。Grant 管理增加独立 CSRF/JSON 检查、敏感操作 2FA 与 no-store，页面提供验证码输入。
- **验证：** Agent 全量测试通过。新增真实本机 TCP 慢正文、非法/尾随 JSON、来源桶/全局容量、代理来源伪造、审计保留不删除成功生命周期记录、管理端跨站/简单正文/RBAC 回归；相关 Enrollment、server、router 包 race 检查通过。未删除或扩大任何原有测试的跳过范围。
- **失败与处理：** 首次慢正文回归超时：handler 返回时先清除了 socket read deadline，net/http 随后排空未完成正文再次被阻塞。改为保持 deadline 直至正文关闭/排空，再清除，真实 TCP 用例通过。这是代码修复，不调整测试超时以绕过问题。
- **关键决定：** 代理信任只由节点管理员显式部署配置决定，不以客户端 Header 自报建立信任；保留原管理 RBAC、票据、本地策略和 Net-helper 边界。失败流量审计采用有界保留，成功生命周期审计不被限流清理删除；不将公网验证服务视为已上线生产服务。
- **边界与下一步：** Section 0.2–0.5 仍待完成。仅做本机隔离测试，不接触正式 VPS 或生产 CA。Section 0 全部修复并远端 CI 全绿前，不进入 P10.4。
- **对应提交：** 本次提交；前序 `f59eead`。

## 2026-11-28 · 052 · Codex 补充修复 Enrollment 服务端时间输入边界

- **实际发现：** 在梳理恢复事务时发现 `RedeemRequest`、`RecoverChallengeRequest`、`RecoverCompleteRequest` 的内部 `Now` 字段没有 `json:"-"`，严格解码仍会接受客户端 `now`；业务代码会用非零该值校验凭证/恢复窗口。新增回归在原实现上确认三个请求类型均可被外部 JSON 绑定时间。
- **改动：** 所有 Enrollment 服务请求的内部时间字段显式排除 JSON 输入；可信内部单测仍可设置时钟，公开请求则以服务端时钟执行。
- **验证：** 新增 `TestEnrollmentCallerCannotChooseServerTime` 先失败、修复后通过；未改变过期或恢复窗口断言，未使用任何真实凭证。
- **边界：** 该项补充了 Section 0.6 的输入边界；PKI Generation、恢复链及本地身份收尾仍在进行，不宣称 Section 0 或 P10.4 完成。
- **对应提交：** 本次提交；前序 `0a29b18`。

## 2026-11-28 · 053 · Codex P10.3 PKI 完整 Generation 与原签发链恢复

- **目标与改动：** Section 0.3/0.4。目录模式改为包含 Root、Client CA Bundle、Registry、活动槽位与 Issuer 的不可变 Generation；文件摘要与绑定预验证、文件/目录 fsync、单一活动指针切换，进程互斥加 OS 文件锁串行化发布。旧布局在不修改原 CA 材料的前提下迁移；独立撤销账本不纳入 Generation，缺失/损坏指针拒绝降级。
- **恢复边界：** 原证书按登记完整 DER 指纹、真实签名及 CA ID 找回实际允许的原链；复用同一 SQLite 事务验证身份、证书、实时 CA 状态、外部撤销账本与数据库水位，避免第二连接/嵌套事务。运行期验证及签发按完整活动 Generation 选取配置，不继续信任启动时已退役的 CA。ClientAuth 根单独导出，不加入 HTTPS ServerAuth 信任池。
- **验证：** PKI 与内部 Enrollment 全包 race 通过；公开 Enrollment 入口 race 通过（需本机临时 TCP 端口，受限环境下首轮绑定失败，获准后原样运行通过）。新增九个发布步骤故障注入、旧布局密钥保留与指针丢失拒绝、独立文件描述符锁串行化，以及单 SQLite 连接的原链 overlap 恢复/退役/CA 撤销/节点撤销/证书撤销/DER 指纹篡改/旧快照恢复拒绝用例，均通过。
- **失败语义与限制：** 指针发布后错误可能意味着新完整版本已生效，需重新核实，不能自动回退；首次迁移在标志与指针之间崩溃拒绝启动，文档记录受控恢复边界。显式三文件兼容模式仍为静态配置，不宣称 Generation 在线轮换。宿主 root/同 UID 可同时修改所有受保护文件不在此文件系统防护承诺内。Agent Section 0.2/0.5 尚在继续，尚未启用 P10.4 或宣称整个 Section 0 完成。
- **对应提交：** 本次提交；前序 `975012a`。

## 2026-11-28 · 054 · Codex P10.3 Agent 可恢复注册与不可变身份落盘

- **目标与改动：** Section 0.2/0.5。Agent pending 显式区分 prepared/redeem_unknown/response_received，发送前持久化未知结果，重试复用原 Grant 摘要、request_id、CSR 和私钥；先重试原兑换，再挑战恢复已消费结果。完整响应验证后写检查点，落盘中断可离线续接。Hub bootstrap 通过已验证 HTTPS 返回独立 ClientAuth 根，Agent 固定至 pending，永不加入 ServerAuth 信任池。
- **验证边界：** 叶证书绑定本地 pending 的 Grant/UUID/domain/CSR/公钥，校验完整 X.509 链、Ed25519、专用 ClientAuth、精确 DigitalSignature、SAN、时间、规范 serial、CA ID 与票据公钥 Key ID。修正原测试夹具不符合真实 PKI 的 CA 有效期、非规范 serial 与伪造票据公钥，保留并扩充负例。
- **存储决定：** Unix os.Root 固定目录描述符，所有者/权限/路径校验与 O_NOFOLLOW；跨进程排他锁拒绝并发。完整 Generation 写入并 fsync、摘要重读、私钥/证书匹配后切换唯一活动指针，保护旧完整身份不被 enroll 覆盖。私钥只在本地，未引入新第三方依赖；非 Unix 安全存储显式拒绝。指针丢失且无完整响应检查点时拒绝自动新建身份。
- **实际验证：** 全部 Hub 与 Agent 核心安全模块 race 已通过，包含新增 before-send/unknown 重试、响应缓存无网络恢复、身份/元数据/根/票据绑定负例、八个落盘故障步骤、并发锁与不安全路径/权限/符号链接、已注册身份覆盖拒绝。Hub 与 Agent 本机 vet 通过；Windows vet 首次因离线缓存缺少平台依赖中断，正在补齐依赖后执行完整阶段检查，未删减断言或扩大跳过。
- **剩余与边界：** 最终阶段检查与远端 CI 尚未完成，P10.4 尚未进入。过期 Grant/恢复窗口结束/旧版或损坏 pending 需管理员核对并重新授权，不能自动删状态或换钥。旧格式完整身份在 enroll 中保护保留，不自动覆盖迁移。文档详述目录、故障语义与宿主 root/同 UID 边界。
- **对应提交：** 本次提交；前序 `80192b8`。

## 2026-11-28 · 055 · Codex P10.3 最终完整性门禁与阶段检查

- **补充边界：** 在线 Enrollment 仅允许受管 Generation + 独立撤销账本路径，静态三文件 PKI 保持库兼容但明确关闭在线注册（503）；不隐式导入或覆盖 CA。签发同验证一样校验数据库水位与独立账本完全一致，防止任一方向回退后继续创建新身份。管理员 Origin 严格限制纯 HTTPS 同 Host（回环开发例外），拒绝 scheme/userinfo/path/query 混淆。
- **验证：** 新增静态 PKI 在线注册关闭、三个签发账本/水位回退拒绝、管理 Origin 混淆拒绝测试。完整核心 race、macOS Hub/Agent 与 Windows Agent vet、fmt-check、protocol-check、check-public 均已执行通过；`make vuln` 对 Hub/Agent 均报告 No vulnerabilities found。Agent 全量测试通过。Windows 首轮缺缓存问题经补齐既有依赖解决，未改语言版本或依赖版本。
- **环境与门禁：** 本机全量 `make test` 仍有接管时已确认的两项既有 macOS jsruntime 环境失败（见 050），不调整其断言；Linux 全量、三节点真实 netns 与本次最终远端 CI 尚需推送后确认。所有测试 CA/密钥仅临时生成，不接触正式 VPS。P10.3 代码收尾已形成独立提交序列，远端三项 CI 全绿前不进入 P10.4。
- **对应提交：** 本次提交；前序 `3ddeb26`。

## 2026-11-28 · 056 · Codex 补充修复真实时钟的 X.509 元数据不一致

- **实际发现与证据：** 最终源码复核发现原 PKI 签发返回编码前带纳秒时间，而 X.509 DER 时间是秒精度；登记随后要求两者严格相等。新增非整秒真实时钟回归在修复前确认两项失败：响应时间与 DER 不等、刚登记证书认证被自身元数据检查拒绝。此前整秒时钟测试未覆盖该问题。
- **改动与兼容：** 签发元数据从最终 DER 证书取时间，保留严格等值校验。旧登记只在完整 DER 指纹、serial 及同秒纳秒差异均符合时事务归一并记审计，不修改证书、公钥或身份，不修复篡改的指纹及其他时间不一致。Generation 已有指针但文件丢失现明确视为损坏，不能作为“旧布局不存在指针”回退迁移。
- **验证：** PKI 与 Enrollment 完整 race 通过；新增旧记录精度迁移、篡改拒绝，以及完整 Generation 清单丢失时拒绝恢复旧平面配置。最终 `make test` 再次执行，Hub 除两项既有 macOS jsruntime 环境用例外全部通过；Agent 已独立全量通过，未降低旧测试断言。
- **边界与下一步：** 此为 Section 0 追加收尾，不进入 P10.4；仍需最终公开检查、推送及远端三任务全绿。真实环境验收和生产 CA 不在本次操作范围。
- **对应提交：** 本次提交；前序 `74963d3`。

## 2026-11-28 · 057 · Codex P10.3 远端验收通过，开始 P10.4 认证模式与防降级存储

- **前置门禁实际结果：** `039694341ff363dc7151e6594ba090d798c5f5bb` 已推送 main。GitHub Actions [Run #37](https://github.com/realLeoKnox/pierops/actions/runs/46154602185) 的 Test, vet and repository checks、Known vulnerabilities、Fabric 3-node Linux netns integration 三任务全部 completed/success。重新核实了全量 Linux 测试与核心 race，不因 macOS 的两项既有 jsruntime 环境失败修改测试。最终原样 `make check-public` 通过；另以原扫描规则批量读取全部 Git 对象核查 52 个可达提交、1132 个不同路径/内容组合、1114 个 blob，零发现，包含最终时间修复提交。
- **P10.4 第一步：** 新增 `hub/internal/machine`。持久化 legacy/migration_pending/mtls_only/suspended/revoked 模式、机器审计及独立于 SQLite/PKI Generation 的认证 fence。限制状态先持久化 fence 再提交 SQLite，提交失败只能收紧；旧数据库恢复、状态缺失/不一致、账本缺失或损坏均拒绝降级。提供显式、只向限制方向的数据库状态恢复。新增完整 PKI 验证与模式联合校验入口，为后续监听器复用。
- **安全与存储：** Unix 受保护目录、所有权/权限检查、os.Root/O_NOFOLLOW、跨进程锁、原子文件和 fsync。永久撤销不可转回冻结或旧 Token。该模块不赋予用户运维授权、不操作 WireGuard Peer。
- **验证：** 新增单 SQLite 连接测试：恢复旧快照后旧认证仍拒绝、重开服务不降级、显式恢复仍保持冻结、永久撤销不可逆、审计写失败事务回滚后 fence 仍拒绝旧认证、账本丢失重启拒绝及符号链接拒绝；`go test -race ./internal/machine -count=1` 通过。Makefile 将新模块加入 race 与格式检查。
- **边界：** 目前是 P10.4 核心状态模块，尚未接入生产路由或启动任何 mTLS Listener，续期、迁移、统一传输和 Identity Center 继续实施。新增 MTLS 文档按实现状态更新，不将目标功能写作已完成。
- **对应提交：** 本次提交；前序 `0396943`。执行者 Codex。

## 2026-11-28 · 058 · Codex P10.4 迁移意图、登记与首次 mTLS 确认事务

- **改动：** `internal/enrollment` 增加启动期配置的生命周期钩子和内部 CreateMigrationGrantTx；`internal/machine` 实现管理员绑定原 UUID 的迁移、待确认记录与首次 mTLS 确认。Grant/证书/待确认模式/机器审计同事务提交，确认以真实证书重新核验，不采信请求自报 UUID。新节点确认才创建监控行，已有节点行完整保留，重复确认不重复创建或推进 fence。
- **模式与失败边界：** 已登记证书不能在没有管理员迁移意图时接管已有 Legacy 节点；P10.3 已注册新身份可以原 UUID 确认。fence 先提交造成的不确定事务失败仍拒绝旧认证，显式限制恢复后可继续原身份。回调清理在释放身份 gate 后执行，避免与事件队列锁形成反向锁序。
- **数据迁移决定：** 旧 Grant NodeUUID 唯一索引改为非唯一索引，仅为同一 UUID 的撤销/过期迁移重新授权保存历史；Grant ID、凭证摘要唯一与单次消费 CAS 保持。测试覆盖旧索引升级与历史记录保留。未完成的已消费迁移必须先恢复原响应，或由管理员撤销原证书后重新授权，不自动换钥。
- **验证：** 单 SQLite 连接下 machine 与 Enrollment 全包 race 通过。新增八协程迁移/确认幂等、错误 UUID CSR、原节点元数据与数量不变、新节点确认、冻结拒绝、旧快照 mtls_only 不降级、确认写失败及显式恢复、旧模式兼容、无迁移意图证书拒绝、机器审计失败使 Grant/证书一起回滚、迁移重授与旧索引升级保留历史等回归。
- **边界：** 仍为内部服务，HTTP 监听器和生产路由尚未接入；没有触碰正式 VPS、真实节点 Token 或 Fabric 资源。后续接入所有入口与连接生命周期，不能把当前后台方法视为完整 P10.4 交付。
- **对应提交：** 本次提交；前序 `f96cb38`。执行者 Codex。

## 2026-11-28 · 059 · Codex P10.4 PKI 撤销与派发的并发边界

- **目标与改动：** 在接入在线控制前补齐外部 CA 工具、独立 Service 实例与运维派发之间的锁边界。PKI 提供 WithVerifiedClient，在共享目录锁内完成正向登记/实时撤销验证与有界派发回调；证书/节点撤销、撤销恢复与 CA 激活/撤销共用排他锁。撤销账本读改写不会因两个 Service 各自的进程互斥锁不同而丢失记录；reconcile 在取得锁后读取最新账本。
- **授权生效语义：** 已进入有界授权回调的派发先结束，撤销取得排他锁并提交后，新的验证和派发拒绝；这不保证收回已经签发并送达节点的短期操作票据。共享锁不用于长期持有文件流，后续由连接生命周期处理运行中的流。
- **验证：** 新增真实共享/排他锁并发测试：阻塞中的已授权派发与撤销顺序、撤销提交后回调不执行；两个独立 Service 并发撤销不丢账本条目/水位，未撤销证书继续可验。PKI 全包 race 通过，原有断言保持。
- **边界：** 该提交提供在线调用方的授权 primitive，mTLS 路由和 Agent 传输仍在实施。没有改动 Fabric 数据面或生产 CA。
- **对应提交：** 本次提交；前序 `d479fa0`。执行者 Codex。

## 2026-11-29 · 060 · Codex P10.4 Hub 独立 TLS 1.3 入口、统一身份与长连接撤权

- **改动：** `internal/mtlstransport`、`web/machine`、`internal/machine/connections.go` 与 server bootstrap/runtime：独立显式启用的 TLS 1.3 Listener、强制客户端证书、独立 ServerAuth/ClientAuth 层级、禁用 Session Tickets、专用机器路由、每次请求/WS 消息实时正向登记及模式验证、固定真实连接上下文。专用入口没有管理、插件、通用 RPC2 或 Enrollment；WebSocket frame hook 同样不进入机器通道。新增受控 RunContext 用于真实运行与联调关闭。
- **兼容与运维安全：** Legacy 保留监控/心跳/探测和迁移，不再派发敏感票据；统一 Token 查询检查持久模式/fence，凭证查询不记录 SQL 参数，getMe 不再把原 Token 当作 UUID 返回。所有 payload UUID 与真实节点一致，任务结果必须匹配原节点任务行。原 RBAC、票据、公钥绑定与本地能力断言保留，现有孤立票据/RBAC 单测显式注入 transport dependency；新增默认缺少机器授权必须拒绝测试，未删除旧负例。
- **生命周期：** NotAfter 关闭计时器、周期实时状态检查、模式变更主动关闭、能力/队列/待处理调用清理、终端/流撤权，PKI 共享锁覆盖有界派发/回包，长轮询等待不占锁。Unix 运行锁限制同一状态目录单 Hub。模式与连接只影响控制面，不修改 Fabric 内核资源。
- **实际回归：** 临时测试 CA 与真实 HTTP/WSS 连接验证强制证书、错误 CA/主机名/TLS 版本、未登记证书、伪造 Header、错误 UUID、专用路由隔离、禁用会话恢复、插件 hook 绕过、证书到期/撤销、节点冻结/撤销和 CA 撤销断连；相关包 race 通过。首次 ServerAuth 测试夹具误用专用 ClientAuth Root，被正确拒绝；改用独立 ServerAuth 测试根，没有放松生产校验。阻塞写回归在原 Close 实现确认失败，修复为先关闭底层 socket、再处理写互斥与一次性 hook，回归通过。
- **检查：** 扩展 Makefile 的 race 和格式范围到所有新增安全模块、Agent HTTP/WS 入口、连接和任务结果绑定；当前完整核心 race、Hub/Agent vet、Windows Agent vet、fmt-check、protocol-check 通过。新增最后生命周期用例及连接关闭修复后相关包 race 继续通过。没有使用生产 CA/VPS；P10.4 最终远端 CI 仍待完整 Agent/续期/UI 完成后验证。
- **边界与下一步：** 当前为 Hub 侧实际实现；Agent 正式 mTLS Transport、自动续期/密钥轮换、Identity Center、Docker 示例和完整 Hub/Agent 联调仍继续开发。当前 TLS 用例是实际 Hub 路由加测试客户端，不冒充正式 Agent 或生产实机验收。首版 Unix 单 Hub、HTTP/1.1，周期撤销检测受调度/负载影响，已经送达票据不能保证收回。
- **对应提交：** 本次提交；前序 `d295c94`。执行者 Codex。

## 2026-11-29 · 061 · Codex P10.4 正式 Agent 统一传输与独立进程联调

- **改动：** Agent 独立模块新增 `internal/mtlstransport` 与 server transport 适配，配置显式 auth_mode/identity_dir/server_ca_cert；重验不可变身份、绑定 UUID/票据公钥、TLS 1.3 ServerAuth 与独立信任根、强制服务端请求客户端证书，确认失败不启动工作进程。统一 WSS、POST report/pull/basic-info、文件控制与二进制流、终端、命令/Docker/Fabric 结果；不复用旧 Token 或明文拨号，拒绝所有重定向及跨 origin 请求。TLS 身份目录不能通过文件管理根暴露。
- **验证：** Agent 真实 HTTPS/WSS 回归通过，覆盖正确双向认证、普通 HTTPS 不冒充 mTLS、错误 Server CA、过期身份、明文 WS/跨目标/重定向/旧凭证拒绝、Server CA 权限与符号链接、未初始化传输不走 HTTP/WS fallback、混合配置拒绝、私钥目录隔离。全量 Agent 测试通过；完整核心 race、Hub/Agent vet、Windows Agent vet、fmt/protocol 检查通过，相关最后增量用例继续验证。
- **真实进程证据：** Hub 集成测试独立 `go build -race` 编译正式 Agent，运行真实 enroll 命令（凭证仅 stdin），通过实际 Hub Enrollment HTTPS 服务拿到身份，再启动正常监控进程连接真实 TLS 1.3 机器路由，取得新鲜受验证能力，完成 Hub Ed25519 签名文件 stat、Agent 本地目录限制及 mTLS 结果回传；返回临时文件真实长度 36 字节。不是仅用伪造 RPC 端点或孤立握手。子进程使用临时 HOME/工作目录与最小环境，避免继承部署凭据或外部 Agent 配置。
- **实现复核：** 搜索全部 Hub HTTP 调用时发现文件结果使用 60 秒客户端，已纳入统一适配，不只替换常见 30/35 秒调用；保留只读外部探测、本机 Docker/Net-helper 的独立本地传输。Hub 与 Agent 没有跨模块私有 Go 包导入，仅测试层通过正式可执行程序联调。
- **边界与下一步：** 当前完成基础正式传输与文件票据联调；自动续期/密钥轮换、Identity Center、扩展迁移/恢复/传输联调、Docker 示例和阶段最终 CI 继续实施。不启用生产服务，不生成生产 CA，不将本机 Hub 路由加 Agent 进程测试冒充完整 VPS 验收。
- **对应提交：** 本次提交；前序 `99ba26f`。执行者 Codex。

### 062 — 2026-11-29 — P10.4 可恢复续期与独立重叠截止账本（Codex）

- 目标：使用当前有效 mTLS 身份授权同 UUID 新密钥续期，并在新证书确认后有界退役旧证书。
- 模块：`hub/internal/machine/renewal.go`、身份 fence、确认事务、连接生命周期及独立 Listener 的 renewal 路由。
- 决定：40% 生命周期后接受续期；一次只允许一个待确认轮换；request ID / CSR / 旧序列号绑定，重试返回原登记证书；必须更换 Ed25519 公钥；签发、登记、记录和审计同事务。确认后最多重叠 5 分钟，截止时间先写独立 fence；恢复确认前的 SQLite 不能延长旧证书权限。到期写入独立 PKI 撤销账本并断开该旧序列号连接，不影响新证书与 Fabric 数据平面。
- 验证：`go test -race ./internal/machine -count=1` 通过，覆盖并发幂等、跨节点 CSR、过早请求、审计失败回滚、真实证书链、新旧重叠、SQLite 恢复及不延长截止时间、持久撤销。此前 `go test ./internal/machine ./web/machine` 通过；新增 renewal 路由随后随传输集成回归。
- 未完成：Agent 自动轮换、退役私钥清理、管理界面和最终阶段 CI 尚未完成；没有生产部署或安全认证结论。
- 对应提交：本次提交。

### 063 — 2026-11-29 — P10.4 Agent 自动续期、候选 Generation 与密钥退役（Codex）

- 目标：正式 Agent 在同一可信 TLS Transport 上自动轮换证书和本地 Ed25519 私钥，网络/落盘故障可恢复。
- 模块：Agent `internal/enrollment/rotation.go`、不可变身份存储、`internal/mtlstransport`、启动与续期 worker。
- 决定：在生命周期 45%–55% 的稳定随机序列号派生时间点续期；密码学随机退避、近到期缩短重试；私有 checkpoint 保存同一请求、CSR、新密钥和验证后的响应。完整候选 Generation 写盘并验证后才用新证书确认，随后原子切换活动指针；所有旧 HTTP/WSS 连接关闭并重新认证，禁止认证降级或自动改动 Hub 票据公钥。旧 Generation 的私钥在六分钟后删除，活动私钥有独立保护。旧证书过期只允许恢复已经完整验证并持久化的有效新证书，不允许借过期身份重新签发。
- 验证：`go test -race ./internal/enrollment ./internal/mtlstransport ./server` 通过。覆盖本地各写盘阶段故障、指针切换前后重启、旧私钥有界保留/删除、真实 TLS 1.3 续期响应丢失、同一请求恢复、新连接确认失败保留旧身份、重新创建 Agent transport 后恢复并验证新私钥和证书。
- 未完成：Identity Center、完整 Hub/Agent 自动续期进程联调和最终 Linux CI 待完成；临时测试身份均动态生成，未接触正式 VPS。
- 对应提交：本次提交。

### 064 — 2026-11-29 — P10.4 Identity Center 与受控管理恢复（Codex）

- 目标：将机器身份、迁移及审计接入现有 Dashboard，供 owner 审查和受控操作。
- 模块：`hub/internal/machine/admin.go`、`web/platform/identity.*`、普通管理路由、Enrollment 公共管理验证边界及 Dashboard 导航。
- 决定：显式响应投影不包含旧 Token、Grant 摘要、私钥或 PEM；分页展示认证模式、真实连接方式、完整 DER 指纹、CA、签发/到期/剩余时长、最近成功续期、迁移状态及三类身份审计。操作要求 owner、JSON 同源边界、现有敏感操作二次验证、完整 UUID 确认及原因。支持创建迁移 Grant、撤销未使用 Grant、冻结已确认身份、仅恢复 mTLS、证书撤销、永久身份撤销及限制账本恢复；跨节点证书/Grant 操作拒绝。未确认身份的迁移恢复仍通过受控重发 Grant，不能用恢复按钮重启 Legacy 控制权。
- 验证：`go test -race ./web/router ./internal/machine -count=1` 通过；覆盖 owner/operator、CSRF/媒体类型、严格单对象与未知字段、2FA、查询无凭证、跨节点 Grant、冻结后仅恢复 mTLS、永久撤销不可恢复和审计。独立临时 Playwright + 本机 Chrome 验证桌面/390px 手机布局、恶意节点名按文字渲染、UUID 绑定提交、一次性凭证清除；首次检测到手机横向溢出，修复容器最小宽度后复验通过并检查截图。浏览器采用动态合成 API 数据，不冒充真实生产管理操作。
- 未完成：最终 Docker 示例、文档与远端完整阶段 CI；没有部署正式服务。
- 对应提交：本次提交。

### 065 — 2026-11-29 — P10.4 正式 Agent 自动轮换与跨节点传输验收（Codex）

- 目标：将自动续期推进到正式 Agent 子进程，并验证真实已登记 transfer 的节点身份隔离。
- 模块：`hub/web/machine/agent_integration_test.go`、`web/filemanager/mtls_transfer_test.go`、续期 CA 故障回归、Agent 私钥退役清理。
- 决定：测试环境使用提前生成的测试 CA 与真实 PKI 登记的 40 小时证书，让未修改时钟、无额外绕过开关的正式 Agent 自动进入续期；Hub 确认事务早于 Agent 本地指针提交，测试必须同时等待双方提交后再判定。真实 TLS transfer 用已知正确一次性凭证攻击另一个节点的真实待传输会话，不能用未知 ID 的 404 冒充隔离验证。私钥清理按退役公钥指纹检查所有非活动 Generation，兼顾写盘中断产生的同密钥副本；活动与待用不同密钥不会删除。
- 验证：`go test -race ./internal/machine ./web/machine ./web/filemanager ./web/router -count=1` 通过；正式 Agent 完成 HTTPS 注册、自动生成新密钥/CSR、续期签发/确认/本地切换、WSS 重连、签名文件查询。CA 轮换 overlap 中恢复同一续期证书及原签发链，退役旧 CA 后拒绝恢复。真实 mTLS 跨节点 transfer 401、正确节点完整内容 200；Agent enrollment/transport race 回归通过，覆盖孤立旧密钥副本清理。严格续期 JSON 同时拒绝 null/尾随对象/未知字段。
- 未完成：最终全量检查、Linux CI 与阶段文档交接；测试均为临时环境，不代表真实 VPS 或 Docker 运行验收。
- 对应提交：本次提交。

### 066 — 2026-11-29 — P10.4 管理恢复后的续期槽位释放与本地总回归（Codex）

- 目标：避免已撤销/过期但未确认的候选永久阻塞经过管理员授权恢复后的同 UUID 身份。
- 模块：`hub/internal/machine/renewal.go` 及对应真实 PKI 测试。
- 决定：只有候选证书已明确撤销或到期才事务化标记 abandoned、写审计、释放待签发槽位；仍有效但响应未知的候选必须保持，不能借重试覆盖。
- 验证：新增 owner 恢复场景及完整 machine race 通过。此前执行 `make test-race vet fmt-check protocol-check` 全部通过；Agent 全量 `go test ./...` 通过；联网 `make vuln` 双模块报告 No vulnerabilities found（最初 GOPROXY=off 无法解析 @latest，改用联网代理后完成）。`make test` 在 macOS 的 Hub 全量仅出现接管基线已有的两项 jsruntime 失败：Darwin 不支持 process metrics，及 /var 与 /private 路径别名触发 BaseDir；没有修改或跳过这些测试。正式 Agent 自动轮换/签名文件进程联调和其余 Hub 测试通过，Linux 全量及 Fabric 内核测试将以远端 CI 验证。
- 未完成：最终公开历史扫描仍运行，完成后推送、检查三项远端 CI；Docker 当前无运行引擎，仅验证配置渲染。
- 对应提交：本次提交。

### 067 — 2026-11-29 — P10.4 Agent 独立到期断连与公开检查（Codex）

- 目标：Agent 自身也在证书 NotAfter 关闭所有既有连接，不能只依赖 Hub 的到期处理。
- 模块：`agent/internal/mtlstransport/client.go` 与真实 TLS/WSS 测试。
- 决定：每条实际 TLS 连接设置客户端证书截止定时器，关闭/轮换时清理定时器；HTTP 每次发送前检查活动证书时间和传输关闭状态。对端不主动驱逐也不能延长客户端身份生命周期。
- 验证：Agent transport/server race 通过；动态签发短期证书，使用不会执行证书到期断连的真实 TLS 服务端保持 WSS，验证 Agent 主动在 NotAfter 关闭并拒绝后续 HTTP。完整原始 `make check-public` 已通过；另外按完全相同规则批量读取全部 Git 对象，检查 62 个可达提交、38037 个历史文件项和当前树，零发现。
- 远端进度：`9735c56` 已推送，CI Run #38 的漏洞扫描、Fabric 三节点 Linux netns 已通过；全量测试仍在执行，此条不提前宣称整个阶段全绿。本次补强随新提交再验证 CI。
- 未完成：远端最新提交完整 CI、文档最终定稿及交接。
- 对应提交：本次提交。

### 068 — 2026-11-29 — P10.4 未注册 Legacy 节点永久撤销的状态响应（Codex）

- 目标：Owner 永久撤销尚无 PKI 行的 Legacy 节点时，不能在外部限制已成功持久化后错误报告操作失败。
- 模块：`hub/internal/machine/admin.go`、管理操作回归。
- 决定：总是先提交不可逆认证 fence；已有 PKI 身份继续写 PKI 独立撤销账本，无 PKI 身份的 Legacy 节点以永久模式 fence 完成撤权，不伪造证书记录。不存在证书不能成为旧 Token 恢复的理由。
- 验证：`go test -race ./internal/machine ./web/router` 通过；新增真实 managed PKI 启用但 Legacy 尚未注册的永久撤销，返回成功且旧认证立即拒绝。未改动任何已有安全断言或测试跳过范围。
- 未完成：最新代码完整远端 CI、最终文档与交接；P10.5 仍未开始。
- 对应提交：本次提交。

### 069 — 2026-11-29 — P10.4 最终代码 CI、Docker 示例与正式交接（Codex）

- 目标：冻结 P10.4，实现、验证与部署边界统一记录，交付后停止推进。
- 代码验证：`a7363b4d4da05631e386d50f81a787a5705d8e17` 的 [GitHub Actions Run #40](https://github.com/realLeoKnox/pierops/actions/runs/46171426707) 已主动查询并确认三项 completed/success：Test/vet/repository checks（含 Linux 全量、race、公开仓库/格式/协议检查）、Known vulnerabilities、Fabric 3-node Linux netns integration。中间 #38/#39 被后续收尾推送取消，未当作完整验收。
- 文档：新增/定稿 MTLS.md、P10.4-HANDOFF.md，更新 README、ROADMAP、DEVLOG、ARCHITECTURE、PKI、ENROLLMENT、AGENT-POLICY、OPERATIONS 及 Identity 规划实施状态说明；区分历史规划、实际源码、本地/CI 与正式环境结论。
- 部署：新增 `deploy/mtls/compose.yaml` 和不含凭证的 `env.example`；独立机器端口、managed PKI 持久目录、只读独立 ServerAuth TLS、持久认证 fence。叠加 Compose `config --quiet` 通过；本机 Docker 引擎未运行，未宣称镜像/容器/真实反代验收。示例复制到被忽略的 .env 才使用，不放宽公开路径规则。
- 产物：以提交的 Agent 模块独立 Git archive 构建 Linux amd64/arm64 Agent 与 Net-helper（Go 1.26.11、CGO=0、trimpath），ELF 架构核对通过，BUILD.json 写入源码提交和哈希；本机未运行这些 Linux 二进制。最初离线缓存缺少 Linux numcpus 依赖，联网下载后完成，未更改双模块依赖。
- 交接边界：原始 make check-public 和相同规则全部历史对象补充扫描均通过；正式 VPS、生产 CA、Docker 运行、全自动同 UUID 灾难恢复和 HA 不属于已验收成果。代码已提供 P10.5 对接基础，仍须负责人及独立审查确认准入。没有推进 P10.5/P10.6/P11/P12。
- 对应提交：本次文档/部署示例提交；提交后继续核实该文档 head 的远端 CI，不在此预写未来结果。

### 070 — 2026-11-29 — 审计收尾：密码存储、透明迁移与登录资源边界（Codex）

- 基线：安全同步远端审计文档 `4cad7fb`，保留原审计报告，不改写其历史结论；本轮按复核后的实际问题修复，不进入 P10.5。
- 改动：新增独立 password 与有界 requestlimit 模块；安装/CLI 重置/管理改密/受限用户创建统一 Argon2id（64MiB、t=3、p=1、独立随机盐）。旧固定盐 SHA-256 与 bcrypt 仅用于验证，成功后 CAS 迁移；竞争改密不会被登录迁移覆盖。改密与该用户会话删除同事务，不误删其他用户会话；密码相关数据库操作避免记录摘要。
- 登录：未知/禁用用户执行 memory-hard dummy；按真实来源 IP、规范化用户名摘要及全局预算限制，最多四个并发登录，哈希自身也最多四个并发；桶数有上限与空闲清理，拒绝时不会无限分配。JSON/8KiB/生产 socket 正文截止，统一凭证/二次验证码失败文案，不回显服务端解析细节。保留历史不同 bcrypt 成本的时间差限制，不声称网络时间绝对一致；进程重启会重置内存速率状态。
- 验证：`go test -race ./internal/password ./internal/requestlimit ./database/accounts ./internal/access ./web/api/public` 通过；覆盖盐独立、长密码、错误密码、危险 PHC 参数、旧格式迁移、并发改密 CAS、全部新写路径、相关会话撤销、限流并发/容量/回拨/过期、登录正文及伪造转发头。原 bcrypt 专用断言升级为严格当前 Argon2id 格式与正确/错误密码校验，未降低安全断言。相关模块纳入 Makefile race/格式检查。
- 未完成：RPC 配额、上传路径、二次验证矩阵、浏览器副作用与启动配置脱敏、总回归和远端 CI；尚未触及 VPS/生产 CA。
- 对应提交：本次提交。

### 071 — 2026-11-29 — 审计收尾：RPC 批量、身份配额与提前准入（Codex）

- 改动：RPC 数组采用逐项解码，最多 32 条，完整解析/额度预留后才派发，超限不执行前缀；拒绝尾随 JSON。正常 Hub 的 RPC POST 在身份提取读取正文之前执行来源 IP/全局速率和最多八个正文处理并发限制；正文仍限制 8MiB/实际读取截止。按真实来源 IP、已验证 principal、全局调用数量再计费整批；WS 的有效/无效消息也计费，避免另一路绕过。桶数量有界并过期清理，忽略未受信来源头；不以自报用户字段作为 principal。
- 截止：批量每条派发及统一 Dispatch 入口检查取消状态；WS 每次处理有独立有界上下文。历史业务内部未遵守上下文的单个同步计算不能被 Go 强行杀死，不宣称 40 秒是对任意插件/同步代码的抢占式 CPU 截止。
- 验证：`go test -race ./pkg/rpc ./web/security ./web/rpc/jsonrpc ./web/router ./internal/server` 通过；含 32/33/千条边界、超限零业务执行、尾随值、取消后不派发、准入拒绝前未读正文、八并发及同 principal 换 IP 不能逃逸配额。新增模块加入 race/格式检查；没有削弱已有 Fabric 三节点门禁。
- 未完成：上传会话路径、敏感验证矩阵及浏览器/脱敏收尾、完整 CI；原审计中的 public:getNodes/重复昂贵 ping 聚合论证仍须在后续响应文档纠正，真实放大风险已按调用数量处理。
- 对应提交：本次提交。

### 072 — 2026-11-29 — 审计收尾：上传会话固定根与过期删除前验证（Codex）

- 改动：上传 ID 只接受服务端生成格式的规范 v4 UUID，入口、状态加载、删除和保存共同验证。固定上传状态目录使用 os.Root 约束相对 IO，拒绝根目录/父目录符号链接与可被其他用户写入的目录；状态文件必须是受限权限普通文件、大小有界。持久化使用临时文件/fsync/原子 rename，首次持久化失败释放上传槽位并返回错误。
- 决定：必须先验证 JSON 确为对应 ID、Owner、节点、路径、有效到期时间和有界偏移的上传会话，才判断是否到期并删除；不是任意可解码 JSON 都可视为过期会话。读错误统一拒绝，不泄露文件正文。原上传状态可在合法字段完整时恢复，损坏/不完整记录拒绝。
- 验证：`go test -race ./web/filemanager` 通过。新增非法/超长/路径 ID、旁路 JSON 保留、链接目标保留、符号链接根拒绝、{} / null / 非会话 JSON 不删除、ID 不匹配、合法恢复和真正过期清理回归。保留实际 mTLS 跨节点流测试与原上传并发/归属断言。
- 未完成：高危动作二次验证、浏览器副作用和配置脱敏、完整 CI；未在真实 Hub 状态目录执行迁移/删除。
- 对应提交：本次提交。

### 073 — 2026-11-29 — 审计收尾：敏感操作矩阵、浏览器写边界与 Cookie（Codex）

- 改动：统一登记数据库读写、凭证/会话/设置读取、节点管理、文件写及配置修改等敏感 RPC，REST 桥/HTTP RPC/每条 WS 消息共用二次验证；Docker 写和文件上传在节点授权后补验证。保留既有 owner/API Key/未启用 2FA 的明确策略，二次验证不替代 RBAC。验证码只在确有必要时提取，文件二进制/分块正文不用于取码；JSON 兜底有 64KiB 上限。
- 浏览器：主题切换与登出改 POST，GET 不产生副作用；管理写与已认证用户 RPC 的跨站检查独立于可选 CORS。分享 Cookie 改 HttpOnly/Secure/SameSite=Lax，OAuth/2FA 临时 Cookie 随可信 HTTPS 设置 Secure；GetScheme 只接受实际 TLS 或显式可信代理来源的单个 X-Forwarded-Proto，不接受任意伪造代理头。
- UI：自研 Docker/运维页增加验证码输入；固定上游前端在构建时注入兼容层，按服务端明确要求仅重试单请求一次，不缓存 OTP、不重放 RPC 批量、不跟随携码请求重定向；主题/登出操作适配 POST。源码仍固定版本外部构建，不将上游前端整库加入 Git。
- 验证：相关 router/security/RPC/public/utils/admin 包 race 通过，含 REST/HTTP RPC/WS 缺码/有效码/后续消息再次缺码、API Key 既有策略、上传拒绝时零正文读取、GET 无状态修改、跨站 POST 拒绝、可信/伪造代理 Scheme。原 Enrollment/Identity CSRF/媒体类型断言保持。完整前端 TypeScript 检查通过；真实 Chrome 合成服务验证单请求 OTP、主题 POST、批量不重放、OTP 不随跨域重定向发送。首次浏览器夹具把 favicon 当作业务请求，修正夹具后通过，没有改弱业务校验。
- 未完成：启动配置双端脱敏、其余低风险加固/响应文档、完整回归/远端 CI；未操作正式 VPS。
- 对应提交：本次提交。

### 074 — 2026-11-29 — 审计收尾：启动配置双端脱敏（Codex）

- 改动：Agent 生成诊断快照时即脱敏，运行时认证配置不变；Hub 接收旧 Agent 的启动配置回包后，在进入待响应通道前再次脱敏。去除 Token、自动发现密钥、密码、私钥/会话等命名字段，URL userinfo/query/fragment 不回显；保留经过格式校验的票据公钥、能力布尔值与非敏感默认值。递归诊断深度有界并深复制，不把新增嵌套凭证或共享引用带出。
- 决定：不新增“显示原始全部凭证”的接口。现有独立旧 Token 管理入口保留明确 owner/二次验证边界；mTLS 身份私钥不进入配置回传，旧 Token 也不能替代 mTLS。旧 Agent 未升级时仍可能把原始配置发到 Hub，但 Hub 不再向浏览器转发原始值；彻底避免网络传输需升级 Agent。
- 验证：Hub protocol/agent/RPC race 和 Agent flags/protocol/server race 通过；含嵌套凭证、URL 内凭证、错误公钥字段、非敏感零值保留、源配置不变、跨节点不能解决待请求、Hub 对旧 Agent 回包二次脱敏。两模块源文件与测试逐字复制，新增 protocol-check 比较；没有更改票据格式或放宽控制面授权。
- 附加构建：本轮完整固定上游前端 TypeScript + Vite + PWA 构建及主题归档通过；仅有现有 chunk 大小/浏览器数据库版本提示，未为消除提示更换上游或依赖。
- 未完成：其余已确认低风险加固/审计响应、全量检查和最新远端 CI；没有进入 P10.5。
- 对应提交：本次提交。

### 075 — 2026-11-29 — 审计收尾：归档、名称及 CI 依赖边界（Codex）

- 改动：主题 ZIP 在解包前拒绝穿越、绝对路径、反斜线和特殊文件，文件/目录采用固定普通权限；备份白名单使用 Lstat，跳过符号链接/特殊文件，复制时复核打开的对象；自动发现名称限制有效 UTF-8、长度及控制/标记字符。API Key、分享密钥与自动发现密钥共用非空常量时间比较；不声称解决长度侧信道或已证明名称可触发 XSS。
- CI：从 GitHub 官方 action 仓库实时查询 v4/v5 tag，checkout/setup-go 固定对应完整提交 SHA。保留原 Linux 全量/race/漏洞和三节点 netns 必需检查，没有改成仅夜间运行；产物 provenance/签名仍是后续事项，不因固定 action 版本而宣称已实现。
- 验证：admin/client/router/security/public/RPC/utils 包 race 通过，包含归档路径、符号链接备份、普通文件保留、名称边界、空/错误/正确密钥回归。纳入格式检查；未触碰实际运行数据。
- 未完成：全量检查、审计逐项响应、最新远端 CI；P10.5 未开始。
- 对应提交：本次提交。

### 076 — 2026-11-29 — 审计响应与完整本地验证（Codex）

- 文档：保留原审计，新增逐项响应，明确 H/M 的真实修复与 M-2 维持 owner 门、Low 的完成/部分/后续状态。更新 ACCESS 二次验证矩阵与 Argon2id 说明、OPERATIONS 内存/配额/可信代理/迁移回滚、Agent 脱敏与 README 入口；更正原报告方法名/缓存、上传空 JSON、Legacy 与 mTLS 能力及 CI run ID/就绪竞争论证。
- 验证：`make test-race vet fmt-check protocol-check` 全部通过；Agent 独立全量 `go test ./...` 通过；联网 `make vuln` 两模块均 No vulnerabilities found。Hub 全量 `make test` 仅有接管基线的 TestNodeOSAndProcessMetrics（Darwin metrics 不支持）与 TestRequireLoadsAndCachesCommonJSModule（/var 与 /private 别名）失败，其余包通过；未删除、弱化或扩大跳过已有测试。Linux 全量与三节点必须继续依赖本次远端 CI。
- 边界：原始 `make check-public` 全历史检查仍执行，后续结果再追加；未运行 Docker 引擎、正式 VPS、生产 CA。低风险项中 OTP 全局消费、Legacy URL token 下线、SQL 默认开关、插件沙箱、release provenance/签名均未伪报完成，没有进入 P10.5。
- 对应提交：本次文档提交；待公开检查后推送并主动核验最新 CI。

### 077 — 2026-11-29 — 审计修复全绿 CI 与测试产物交接（Codex）

- 代码基线：`44d373c730284b56e357a3250105afd70c6d19d6`，七个独立提交均已推送 main。主动查询 [CI #43](https://github.com/realLeoKnox/pierops/actions/runs/46225494793)，Test/vet/repository checks（Linux 全量、race 等）、Known vulnerabilities、Fabric 3-node Linux netns integration 三项 completed/success，未用被取消任务充当通过。
- 本地：原始 `make check-public` 完整通过；补充同规则扫描 73 个可达提交、46049 历史文件项及当前树零发现。完整 race/vet/fmt/protocol、Agent 全量、双模块 vuln 通过；macOS 既有两项平台差异保留，Linux 全量由上述 CI 通过，不削弱断言。
- 产物：由该提交 Git archive 在隔离临时目录构建四个 Linux amd64/arm64 Agent/Net-helper 静态二进制，ELF 架构核对，附 BUILD.json、SHA256SUMS、完整源码归档和测试说明，本地忽略的 `bin/review/audit-44d373c.tar.gz`；未安装/启动，没有 release、生产 CA、真实配置或 VPS 操作。Hub 继续使用仓库 Docker 构建，当前无 Docker 引擎运行验收。
- 文档：审计响应追加最终验证和停止边界；本次为验收记录提交，推送后再确认该文档 head 的远端 CI。未继续开发新阶段，等待负责人测试及独立审查。
- 对应提交：本次文档提交。

### 078 — 2026-11-29 — 实机升级与单节点 mTLS 核心验收（Codex）

- 目标：经负责人授权，将既有 Hub/单节点 Agent/Net-helper 升级至 `e4a5da0`，使用独立验收 CA 完成原 UUID 迁移。真实部署信息和身份材料只保存在私有环境，公开记录见 [实机验收报告](ACCEPTANCE-2026-11-29.md)。
- 实施：原镜像、程序、配置及停服数据备份；隔离副本验证后升级 Docker Hub，两端摘要和服务状态核对；单节点注册后切换 mTLS，保留原票据公钥、文件根和非 root 执行用户。网关旧 bind mount 配置阻断注册，经仅重建网关加载现有新版精确路径修复；错误人工输入对应旧 Grant 已撤销后重建，没有修改注册安全断言。
- 实测：Hub healthy；Identity Center `mtls_only` / `mtls` / Grant consumed；在线节点数保持；非 root 命令、受控目录列表/创建及测试文件下载、越界目录拒绝、Docker 详情/stats/日志、演示容器重启、Fabric 只读发现和相关审计通过。仅允许节点来源的机器入口规则和非允许来源 DROP 计数核对通过。
- 补验：Termius 会话与画面不同步，经负责人确认新会话后取得旧 Token 实际 HTTP 401；额外重启 Agent 后 active，Hub 刷新仍为 mtls_only / mtls。交互终端/上传/生命周期故障场景未实测，不虚报完整验收。未重启宿主验证入口规则持久性，未改正式 Fabric 数据平面。短期验收证书必须在到期前受控维护，未建立长期生产 CA。
- 对应提交：本次文档提交；仅记录已观测结果及待验项，不包含私钥、数据库、凭证、完整配置或私人服务器标识。

### 079 — 2026-11-29 — P10.5/P10.6 框架与无副作用预演（Codex）

- 目标与授权：负责人要求继续项目路线、先搭后续框架。基线 `6551896`，工作树干净，fetch 后 main 无远端新增。此次授权覆盖本地 P10.5/P10.6 骨架，未升级或操作现有 VPS，未推进 P11/P12 实现。
- 改动：双端 `protocol/v2/provisioning.go` 定义实验草稿、目标/递增 revision/有效期/字段与能力边界；Hub `internal/provisioning.Prepare` 输出未签名草稿；Agent `internal/provisioning.Plan` 预演请求、本地上限和环境支持的交集，明确不能验签或应用。Agent `internal/delivery` 与 `plan-install` 输出 Linux amd64/arm64 安装步骤和缺口，默认仅监控，可选 helper 不开启网络写。
- 结构：PROVISIONING/DELIVERY 给出后续配置签名、事务 CAS、mTLS 拉取/确认、原子存储/应用、发布验签、安装/服务隔离/恢复的边界和切片。同步 README/ROADMAP/IDENTITY-ROADMAP/ARCHITECTURE；旧停止说明保留为历史。Makefile 纳入新包 race/格式与双端协议一致性检查，不降低现有断言。
- 决定：暂不创建空表、网络入口、签名密钥、自动应用器或安装执行器。草稿快照检查不是持久 CAS/防重放，JSON 解码不是规范字节验签，能力交集不是操作授权；签名与信任固定下一切片实现。P10.4 未覆盖的实机验收仍保留。
- 验证：两端 protocol 与 provisioning、Agent delivery/cmd 的目标测试和 race 通过；Agent 全量测试通过；make vet（含 Agent Windows 静态检查）、fmt-check、protocol-check 通过。实际运行 `go run . plan-install --arch arm64 --with-net-helper` 返回 plan_only / execution_supported=false，未读取凭证或修改服务。Linux 全量、漏洞和三节点回归待本次远端 CI，不把既有 CI 充当新提交验证。
- 对应提交：本次提交。下一开发切片为 P10.5-B 独立配置签名与验证；本轮停在框架交付。

### 080 — 2026-11-29 — Executor 规划归档与获批排期（Pickle）

- 目标：经负责人批准，将 PierOps Executor（栈桥任务执行）v0.1 规划书 `PO-EXECUTOR-PLAN-001` 归档为 `docs/EXECUTOR-ROADMAP.md`，明确其后续 Feature 路线定位；负责人同时要求等待当前阶段收尾后再实施，本轮不进入任何代码切片。
- 改动：新增 `docs/EXECUTOR-ROADMAP.md`，正文沿用已审阅的 v0.1 技术内容，仅调整文档状态、§10 实施顺序与 §12.2 的维护者确认说明；`docs/ROADMAP.md` 增加一节获批与延后说明。未触碰 Go/TS 代码、协议、Makefile、CI 配置或任何阶段实现。
- 决定：§12.2 的初始默认值（指定 Agent 工作位置、原生固定模板进程、Hub 有界中转、单一非 root Web 服务模板、逐步骤短期票据、生命周期参数实测确定）视为已批准，供启动实施时直接引用；批准不扩大节点或 AI 的实际权限，也不抢跑 P10.4 实机收尾与 P10.5–P10.6。EX0–EX6 编号仍为建议，正式编号留待与接口及 App 路线统一。
- 验证：环境无 `make`，未能执行 `make check-public`；以与 `scripts/check-public.py` 完全相同的规则（导入其 `inspect`）扫描工作树及全部 61 个可达提交、1254 个唯一 blob，结果通过。本次为纯文档提交，未运行 Go 测试与构建，Linux 全量、race、漏洞及三节点 netns 结果以本次推送后的远端 CI 为准。
- 对应提交：本次提交。

### 081 — 2026-11-29 — Executor 规划 v0.2 冻结与顶层安全原则（Pickle）

- 目标：经负责人批准，把 Executor 规划更新为 v0.2（供应链、审批与 MCP 安全修订），并将“上游授权只是必要条件，不是充分条件”写为项目顶层安全原则；排期不变，仍等待 P10.4 实机收尾与 P10.5–P10.6 完成，不进入任何实现切片。
- 改动：`docs/EXECUTOR-ROADMAP.md` 正文替换为 v0.2（EX-R01 可信 Runner 源码至产物绑定、EX-R02 审批疲劳与 T2 强制独立展示、EX-R03 MCP 适配器本地策略与 `tools/call` 运行时拦截、EX-R04 Hub 与目标独立判级且风险只能升不能降、EX-R05 供应链/审批/策略变更及降级回归），仅改表头元数据：版本为 `v0.2 · 已批准冻结基线（供应链、审批与 MCP 安全修订）`，状态为维护者已批准 v0.2 规划基线（2026-11-29）、列为后续 Feature 路线。`docs/ARCHITECTURE.md` 在总体架构与信任边界章节前插入 `## 核心安全原则：纵深独立校验（Upstream Authorization Is Necessary, Not Sufficient）`，含 Operations/Fabric/Identity/Delivery/Executor/MCP 六个子系统的“上游信号不是充分条件”与独立边界对照，原有内容逐字保留。`docs/ROADMAP.md` 在既有 Executor 获批说明下追加 v0.2 获批与排期不变一段。
- 决定：v0.2 的 EX-R01–R05 与 v0.1 §12.2 的初始默认值一并冻结为启动实施时的引用基线；冻结只覆盖规划，不新增代码、路由、表结构或节点权限，不抢跑 P10.4 实机收尾与 P10.5–P10.6，EX0–EX6 仍未启动。顶层原则以“必要条件而非充分条件”表述：人类审批、Hub 票据、证书与签名配置都不能替代下游本地校验，缺失证据默认拒绝。
- 验证：纯文档改动。环境无 `make` 与 `go`，未执行 `make check-public`、Go 测试或构建；以与 `scripts/check-public.py` 完全相同的规则（导入其 `inspect`，工作树逐文件＋全部 62 个可达提交、1241 个唯一 blob 经单次 `git cat-file --batch` 检查）运行，结果无发现。Linux 全量、race、漏洞与三节点 netns 结果以本次推送后的远端 CI 为准，不把既有 CI 充当新提交验证。
- 对应提交：本次提交。

### 082 — 2026-11-29 — P10.5-B 独立配置签名与固定信任验证（Codex）

- 基线：起始工作树干净；fetch 发现远端 Executor 文档 `f3970a3`/`9229b62`，快进保留并阅读 v0.2 冻结边界，仍沿 Identity 主线，不开始 EX0。
- 改动：双端 `protocol/v2/config_signature` 定义固定结构规范字节、完整配置 KeyID、独立 pierops-config-v1 签名域、128 KiB envelope / 64 KiB 载荷限制。Hub 内存 Signer 复制并验证独立私钥，支持禁止复用现有公钥列表；Agent Verifier 复制带外固定公钥、验证真实签名字节和目标/revision/时间，再计算本地能力交集。Makefile 增加双端签名代码及测试逐字检查。
- 决定：签名输入不使用任意 JSON 的隐式归一化；接收规范 envelope/载荷，拒绝重复/未知/缺失字段及其他非规范编码。签名成功只产出 verified_preview_only，apply_supported 仍 false；没有网络入口、表、后台应用、配置密钥装载或公钥自动引导。裸密钥不能证明用途独立，正式装载器与信任/轮换仍待实现；revision 快照不是持久防重放或数据库 CAS。
- 验证：两模块 protocol/provisioning race 通过；篡改、错钥、跨节点、旧 revision、有效期、签名域混用、规范字节固定样例、歧义 JSON/超限、密钥一致性/禁止复用与拷贝、验签后不可越本地上限均有回归。Agent 全量测试及 make vet（含 Windows）、fmt-check、protocol-check 通过；最终更改目标测试和公开扫描结果在提交前复核。Linux 全量/race/漏洞/三节点依赖本次远端 CI，不复用旧结果。
- 文档：更新 PROVISIONING 的已实现签名格式与正式接入缺口，README/ROADMAP/ARCHITECTURE 同步；下一步 P10.5-C 事务版本存储。未触碰 VPS 或生成生产密钥。
- 对应提交：本次提交。

### 083 — 2026-11-29 — P10.5-C 内部事务版本存储与发布审计（Codex）

- 基线：`36883f5`，起始工作树干净，fetch 后 main 无新增。依计划继续配置签名主线；未启动 Executor/P11/P12，也未触碰现有 VPS。
- 改动：`hub/internal/provisioning/store.go` 新增显式迁移的 SQLite/GORM Store、节点 head 与不可变签名版本历史；Publish 将签名、版本记录、既有 OperationAudit 与 CAS head 更新放入单事务，提交后才返回。节点/版本复合主键及节点/请求唯一索引、先获取 SQLite 写锁再读取 head，覆盖独立 Store 并发；同请求同 Actor/正文幂等返回，变更输入拒绝。
- 读取：Current 在读事务内检查 head 与历史最大版本一致、签名/规范载荷/摘要/原签发时间/关联审计，再检查当前有效期；损坏/过期不回退旧版本。不存在 Client 的发布拒绝，无秘密进入审计、数据库不保存私钥。签名有效期在取得事务写锁后重验。
- 验证：临时文件数据库独立连接并发 CAS 与幂等、重开后读取、跨节点命名空间、构造器不隐式迁移、缺节点/取消/有效期、审计/版本/head 写失败及延迟外键 COMMIT 失败零返回零部分提交、签名/摘要/审计/head 缺失或回退/时间破坏回归。provisioning race 连续 5 次通过；Agent 全量、make vet/fmt-check/protocol-check 通过。最终目标测试、公开扫描与 Linux 完整 CI 在提交前后分别复核，不削弱已有测试。
- 验证限制：对新存储重复 race 验证通过；把既有 audit 套件以 count=3 同进程重复时，其固定共享内存数据库夹具累积数据导致计数断言失败。未改断言或跳过测试；audit 另以其正常 count=1 模式复核。
- 测试夹具更正：新增双节点检查首次因沿用空 Token 触发现有 clients.token 唯一索引失败；给第二个虚拟节点独立测试占位值，保留原数据库约束后重新验证，不改生产 Token 规则。
- 边界：Store 是未接启动/路由的内部持久层，不是已上线管理员发布 API；调用方认证、owner/二次验证/同源和 mTLS 节点绑定在 D 接入。整库自洽回滚无法由同库 head/历史发现，独立水位及 Agent 持久防重放仍待实现；单固定签名键历史验证尚不支持轮换。无 Agent ACK 或自动应用。文档同步 PROVISIONING/ROADMAP/ARCHITECTURE/README。
- 对应提交：本次提交。下一切片为 P10.5-D 管理发布及机器拉取适配器；正式密钥/可信固定仍为接入前关口。

### 084 — 2026-11-30 — P10.5-D Hub 配置发布与 mTLS 拉取适配器（Codex）

- 基线：`187d1bd`，起始工作树干净，fetch 后无远端新增。遵循框架先行的路线，继续 Identity，不开始 Executor/P11/P12，不操作 VPS 或生成生产密钥。
- 实现：新增 `hub/web/provisioning.Handler`；管理 owner 用户会话发布/读取复用 Identity Center JSON/同源/OTP，禁止客户端指定 Actor，目标需完整 UUID 确认。机器 GET 仅从实际 TLS IdentityContext 取节点，并通过 WithIdentity 复核；返回严格规范 SignedConfig 原字节。新增 WithConfigurationNode 在 authorization/PKI gate 内复核当前登记证书、撤销和 mtls_only，不依赖 WSS 在线。
- 接入：RegisterWithProvisioning / NewRouterWithProvisioning 明确注入 Store；默认构造器传 nil 保持 503，不创建配置密钥/表或自动迁移。发布 body 16 KiB、嵌套及重复/未知键拒绝、来源/全局限流、8 并发、10 秒业务上下文；HTTP 外层 ingress 在身份/OTP 解析前限制读取。没有新增 RPC 旁路。
- 测试：完整管理 Router 的非 owner、缺码/有效 OTP、跨站/媒体类型、正文歧义/超限、发布幂等审计；真实 TLS 目标节点拉取规范签名并验签、另一节点隔离、pending/冻结身份拒绝、默认接口禁用；伪造 Header/TLS 字段/principal 不制造机器身份；限流与并发边界。web/provisioning、web/machine、web/router、internal/machine、internal/provisioning race 通过；make vet/fmt/protocol 与 Linux 全量/漏洞/三节点最终结果在提交前后核验。
- 环境处理：初次常规生命周期测试曾出现已有后台活动与 TempDir 清理竞争；后续完整 race 通过。新 TLS 集成独立初始化全局 dbcore 后会留下已关闭单例，改为现有生命周期测试的新子用例（在 Issuer 撤销用例之前），不删除或放宽原断言。限流单测改读取 Gin 当前 ResponseWriter 状态，避免把尚未 flush 的 Recorder 默认 200 当作结果；处理逻辑未放宽。
- 文档：同步 PROVISIONING/ACCESS/README/ROADMAP/ARCHITECTURE，明确当前只完成 Hub 适配层；密钥安全装载、可信公钥固定、独立回滚水位、Agent 拉取/ACK/原子接受/自动应用仍未接通，不能宣称已生产启用。下一切片为 P10.5-E Agent 拉取与持久状态。
- 对应提交：本次提交。

### 085 — 2026-11-30 — P10.5-E Agent mTLS 候选接收与持久水位首片（Codex）

- 基线：`c32fd68`，工作树干净，fetch 后 main 与远端一致。沿 Identity 路线实现候选接收框架，不开始 Executor/P11/P12，不操作 VPS。
- 改动：Agent `internal/provisioning` 新增 Receiver、Unix 受限目录存储和隔离测试；Pull 仅接具体 mtlstransport.Client、固定路径、15 秒/128 KiB 上限、无重定向或 Legacy 回退，读完整响应后检查当前时间与取消。签名固定公钥独立注入，未加自动信任入口。
- 决定：初始化必须显式调用且目录独立为空；正常打开缺失状态失败。UUID/KeyID/规范签名 envelope/revision/接受时间同一文件原子提交，文件及目录 fsync 成功才返回 accepted_candidate_only。进程互斥与 Unix flock 限制并发；写失败使接收者关闭，重新打开决定完整旧/新状态。参照既有 Enrollment 存储的 owner、权限、路径和 os.Root 边界实现，不改动身份存储；非 Unix 安全失败。
- 权限与恢复：接受和 Current 均重算请求、本地与环境交集，不改变运行时能力或票据/helper。重启按原接受时间核验签名，过期不清水位，Current 按当前时间拒绝过期使用；后继仍需严格 base+1。rename 前后故障测试模拟不确定提交，不能替代真实断电验收。
- 实测：Agent 全量 `go test ./...` 通过；provisioning/mtlstransport/enrollment/server race 通过；make vet（含 Windows Agent）、fmt-check、protocol-check、git diff --check 通过。新测试覆盖真实 mTLS 拉取与规范正文、重定向/HTTP 错误/超限/取消、重开防重放、并发 CAS、过期后继、策略收紧、错钥/错节点/状态破坏、权限/符号链接及提交边界恢复。提交前执行公开内容与全部可达历史等价扫描；远端 Linux 全量/漏洞/三节点 netns 以本次提交 CI 为准。
- 限制：首片仅候选与水位，无活动指针、应用、ACK、后台轮询或启动接线。Hub 当前 latest-only 与严格连续 revision 下离线漏版将拒绝，需后续补版/重同步协议。完整旧状态回滚、管理员重置、初始可信固定/密钥轮换和独立外部水位尚未解决，不能据此宣称生产可用。文档同步 PROVISIONING/ROADMAP/ARCHITECTURE/README，并修正 README 中仍把 P10.5 整体标为未开始的旧状态文字。
- 对应提交：本次提交。

### 086 — 2026-11-30 — P10.5-E2 有界离线补版与本地候选状态（Codex）

- 基线：`07ceed9`；工作树干净，fetch 后无远端新增。承接 E 首片的 latest-only/漏版限制，继续 Identity，不开启 Executor 或操作 VPS。
- 改动：双端 config_sync 协议副本及一致性检查；Hub Store.Sync 在同一事务检查 head、连续历史、签名/摘要/发布审计，机器 GET `/api/agent/config/sync` 沿用真实 mTLS 与 WithIdentity、现有并发/限流/超时。只接单个规范 revision Header，禁止节点选择器/query/正文/Legacy 凭证；默认 nil 依赖仍 503。
- 决定：最多 16 个后继加一份已接受 anchor，不分页返回部分成功。过期中间签名仅在原签发时刻验证作证据，不能应用或单独推进水位；有效末版才可提交。Agent AcceptSync 核对节点/base/head/count、全部签名连续性、未来时间与末版当前有效期；非零水位必须匹配本地已保存 envelope 原字节，拒绝同 revision 的合法签名分叉。wrapper 不宣称是独立签名的“全球最新”证明。
- 状态与恢复：PullSync 只接具体既有 mTLS Client、固定路径，15 秒总请求与约 2.13 MiB 总正文上限，解码前限制总字节且解码时限制条目数。完整验证后沿原单文件原子提交末版；失败不部分提交。相同 head 可重新核验/预演但不落盘。Status 仅返回候选接受 revision/完整摘要，不代表有效性、应用或远端 ACK；磁盘格式未改变，未知信任仍失败关闭。
- 实测：Agent 全量测试通过；Hub provisioning/web provisioning/web machine/protocol 与 Agent provisioning/mtlstransport/enrollment/server/protocol 的 race 通过；make vet（含 Windows Agent）、fmt-check、protocol-check 和 diff 检查通过。新增从零与非零恢复、过期历史、幂等与策略复算、超限/错序/缺版/坏签名/未来历史/末版过期、anchor 分叉与坏尾部不推进、不确定提交重开；真实 TLS 验证双端同步路径/水位 Header、身份隔离、pending/冻结及输入拒绝。未删除或放宽既有测试。公开内容与可达历史在提交前扫描，完整 Linux/漏洞/三节点结果以本次远端 CI 为准。
- 文档与限制：同步 PROVISIONING/ROADMAP/ARCHITECTURE/ACCESS/README。本次完成有界恢复及本地状态框架；远端 ACK 的认证/持久化/审计下一步独立实现。超过 16 个后继、跨密钥历史、独立回滚水位、可信装载及活动配置仍未完成；不清空状态绕过限制，不将历史签名验真当作生产启用许可。
- 对应提交：本次提交。

### 087 — 2026-11-30 — P10.5-E3 候选 ACK、事务审计与 owner 回执读取（Codex）

- 基线：`2fbcd0c`，工作树干净，fetch 后无远端更新。负责人授权按路线持续推进；仍不激活自动应用、不接触 VPS。
- 改动：双端规范 ConfigAck/ConfigReceipt；Agent 显式 ReportCandidate 从持久快照发请求并核对回执；Hub 机器 ACK 只取受跟踪 mTLS 的 UUID/序列号/指纹，在 WithIdentity gate 内执行。新增 owner 会话回执读取，发布版本与报告版本分开，默认 nil 依赖保持禁用。实际 socket 读取先限制 4 KiB/10 秒，业务 10 秒、Agent 请求 15 秒。
- 存储：显式迁移 receipts 表及 receipt_revision 水位。SQLite 写锁先于读取，签名发布/摘要/审计匹配后，将回执、config.ack 审计和水位 CAS 同事务提交。重复相同报告保留首次时间/证书来源，不新增审计，允许证书续期后同节点重试；旧版本、未来版本或摘要冲突拒绝。新增水位用于检测单独删除最新回执或回退指针，完整数据库旧快照仍不在当前检测能力内。
- 安全决定：ACK 只记录已认证节点的候选接受自报，不能证明节点磁盘/本地策略或实际应用，不支持 applied、能力或时间自报。过期候选仍可报告历史接受/读取状态，但不因此获得应用许可。响应丢失/失败不修改本地水位，规范回执中的 node/mode/revision/digest/时间和审计引用须匹配，禁止重定向或 Legacy 降级。
- 实测：Agent 全量测试、双方受影响安全包 race、make vet（含 Windows Agent）/fmt/protocol/diff 检查通过。新增独立数据库连接并发幂等、重开与单调状态、过期报告、跨节点/错误摘要/模式/证书格式、审计/回执/水位/延迟 COMMIT 失败全回滚、取消、局部回退破坏；完整真实 TLS ACK/重试/身份隔离/pending/冻结与 owner 读取。Agent 错节点/摘要/applied/重定向/错误/超限回执拒绝且本地状态不变。提交前扫描公开内容及可达历史；远端 Linux/漏洞/三节点以本次 CI 为准。
- 文档：同步 PROVISIONING/ROADMAP/ARCHITECTURE/ACCESS/README，明确回执不等于应用。下一片为只读管理状态展示，之后仍需可信装载、外部水位、活动应用和调度；未开始 Executor/P11/P12。
- 对应提交：本次提交。

### 088 — 2026-11-30 — P10.5-E4 身份中心只读候选回执面板（Codex）

- 基线：`2748e56` 的候选 ACK 后端；其远端 CI #54（46359094862）三项全部成功后提交本片。沿既定路线继续，未操作服务器或启用配置服务。
- 改动：identity.html/identity.js 为选定节点添加手动读取卡片，显示发布/报告版本、完整摘要、首次记录时间与审计引用。未收到、报告旧版和报告当前候选分别表述，始终标明未确认应用/当前有效性；无发布/应用或候选 ACK 写操作。
- 决定：不对列表批量查询，切换/刷新/离页取消进行中请求，以节点与请求版本隔离迟到响应；读取失败先清除旧内容，503/404/认证拒绝不伪装为无报告。核对节点、mode、摘要、安全整数及版本关系，不将大于 JS 安全整数的版本四舍五入后展示。沿用 textContent、防缓存和同源会话，不改 owner 门禁。
- 实测：新增无依赖 Node 场景测试并接入 make ui-check/CI，4 个场景通过，覆盖主动只读、无/旧回执、错误清空、错节点/applied/不安全数字及异步串节点防护；JS 语法、Go platform/router race、fmt/protocol 和 diff 检查通过。真实 Chrome 隔离模拟服务渲染桌面与 390px 手机视口，页面宽度/滚动宽度均为 390，长摘要正常换行、证书表格内滚动；收紧外层网格为 minmax(0,1fr)，不改变管理流程。CLI window-size 在此机最小内宽为 500，改用 CDP 真正设置 390 后核验，不把裁切截图当移动验收。模拟服务及独立浏览器已停止，截图留临时目录，不提交模拟数据/产物。
- 文档与限制：更新 PROVISIONING/ROADMAP/README。公开内容/可达历史提交前扫描，完整远端 CI 以本片提交为准。界面检查采用模拟响应，不能证明真实登录/线上配置或生产验收。可信密钥装载、独立外部水位、活动应用、自动调度及安装交付仍待后续；不启动 Executor。
- 对应提交：本次提交。

### 089 — 2026-11-30 — P10.5-E5 配置密钥显式安全装载（Codex）

- 基线：`9ff9466`，工作树干净，fetch 后与远端一致。沿配置主线补装载模块，不接启动、不部署、不生成真实密钥或 CA。
- 改动：Hub/Agent 新增逐字相同的 internal/configkey 标准库实现，受协议一致性目标与 race/fmt 约束；Hub LoadSigner、Agent LoadVerifier 显式读取已有文件并检查完整配置 KeyID，无新依赖。最终目录仅 owner 可访问，可信 owner/祖先权限、受限文件名、普通文件/单硬链接、NOFOLLOW/NONBLOCK 与打开前后 inode/权限复核，4096 字节及规范 PEM/DER 限额；非 Unix 安全失败。只允许 root 所有的系统 /tmp、/var 别名。
- 决定：私钥仅 Ed25519 PKCS#8 0400/0600，公钥仅 Ed25519 PKIX 且不可执行或被组/其他写入。无自动生成/目录初始化/网络取钥；失败返回统一错误，不回显路径或原始解析内容。Hub 必须提供有效票据键及非空 CA 清单，所有已存在发布键也须由调用方收集，配置键与清单任何键复用都拒绝。公钥指纹必须从独立可信输入取得，不能自算后自动信任。
- 限制：读取器不能证明预期指纹可信、用途清单完整，或全量部署状态未被 root/同权限主体回滚；发布键尚不存在时清单可为空。正式 bootstrap 仍须装配全部 Root/在线及历史 Issuer/票据/已存在发布信任键；当前没有生产接线、换钥或信任分发。内存快照不会因文件替换自动换钥；临时私钥切片清理只是尽力处理，不保证 Go 内存零残留。
- 实测：Agent 全量测试通过；两端 configkey/provisioning race 和 Agent enrollment/mtlstransport/server race 通过；make vet（含 Windows Agent）/fmt/protocol/ui-check、diff 检查通过。新增实际装载后签名/验签、错 pin/票据短 ID、用途复用/缺失清单、公钥替换与快照稳定、只读无副作用、权限/owner/可写祖先/符号及硬链接/FIFO/路径穿越/格式歧义/错误算法/超限拒绝。测试材料均为临时生成，不读取正式配置。提交前执行公开内容与可达历史扫描，Linux 全量/漏洞/三节点以本次远端 CI 为准。
- 文档：同步 PROVISIONING/ROADMAP/ARCHITECTURE/OPERATIONS/README，明确装载完成不等于生产信任与启用完成；下一片为独立外部回滚水位和崩溃一致性，仍不进入 Executor/P11/P12。
- 对应提交：本次提交。

### 090 — 2026-11-30 — P10.5-E6 Hub 独立外部水位与向前恢复（Codex）

- 基线：`4037a52`，工作树干净，fetch 后无远端更新。重新阅读配置事务和 PKI 外部撤销账本；保留 PKI 原实现不动，为配置域建立独立协调器，不接启动或真实部署。
- 改动：显式 InitializeFencedStore/OpenFencedStore，返回原 Store 供既有 Handler 注入。外部文件绑定 InstanceID/key/committed/pending，SQLite 新增 marker；摘要覆盖所有配置 head/版本/回执及 config.publish/config.ack 审计，以排序流式哈希避免仅验证 head 数字。沿用 Agent 受限目录原子写模式建立 Hub 专用 4 KiB 私有文件与生命周期 flock，Unix 安全检查，文件/目录 fsync。
- 事务：配置业务沿原逻辑在外层 SQLite 事务的 savepoint 中执行；先持久化外部 pending，再推进 marker/COMMIT，最后外部确认才返回。错误返回零 Publication/Receipt。幂等不移水位。COMMIT 后匹配 pending 可重开向前确认；pending 配旧数据库即使可能是正常失败也不能自动清除，以免掩盖回滚。任意不确定提交使当前实例停止，不从缓存掩盖外部删除/回退。
- 边界：原公开方法成为协调入口，旧 Store 的事务内增加 marker admission，写先取 SQLite 锁，激活后普通实例无法绕过读取/发布/补版/ACK/回执及 Migrate。初始化要求空配置历史/审计、独立空目录和已显式迁移；每个实际连接要求文件 SQLite WAL/FULL，拒绝附加库、内存库、目录重叠、缺失/错误 scope/key 文件。不自动迁移历史、降低水位、生成键或改变 PRAGMA。
- 实测：配置水位测试及 provisioning/web provisioning/web machine/web router/PKI race 通过；make vet（含 Windows Agent）、fmt/protocol/ui-check、diff 通过。覆盖全库旧快照、保留最新 marker 的内容回退、发布与 ACK 幂等/重开、旧对象旁路拒绝、并发、外部删除/回退、身份/权限/路径/弱持久性、pending 后/COMMIT 后及两次 rename 后故障、延迟外键 COMMIT 失败不泄露成功和只向前恢复。未删除或放宽既有断言。首次编译把目录读取误写为 os.Root.ReadDir，已改为固定根内打开目录再 ReadDir，后续检查通过。
- 限制：同权限主体/root 或把 DB 与水位协调恢复仍无法检测；路径分离不能代替独立备份。全历史扫描的成本随历史增长，未做规模/真实断电验收；只支持单个活动 owner，没有历史导入、人工信任重建或未知待提交意图恢复工具。未声明生产可用，Agent 外部状态保护与活动应用未增加。前置关口详见 PROVISIONING/OPERATIONS。
- 文档：同步当前状态与架构/路线，下一片为初始化/恢复诊断与隔离部署接线验证（含 Docker 目录边界）；不启动 Executor/P11/P12。提交前扫描公开内容及可达历史，最终 Linux/漏洞/三节点以本次远端 CI 为准。
- 对应提交：本次提交。

### 091 — 2026-11-30 — 补接遗漏的 Hub 配置 TLS 集成测试并修复 ACK 指纹格式（Codex）

- 发现：本轮检查隔离部署接线时，源码搜索确认 configurationAdminAndPull 只有方法定义，未被生命周期测试入口调用。此前 084/086/087 中涉及该方法的 Hub 管理发布/补版/ACK/owner 回执真实 TLS 覆盖描述不准确；旧 CI 全绿不作为这组断言的验收依据。其他独立单元测试、Agent TLS 测试及已有机器生命周期结果不因此改写，但不能替代遗漏的配置用例。
- 修复：在既有 TestMTLSTransportSecurityAndLifecycle 中显式注册 configuration-admin-and-pull，放在最终 Issuing CA 撤销之前，复用同一 fixture，保留所有原断言。首次真正执行后，真实 ACK 返回 400；根因为 PKI CertDERFingerprint 输出 sha256:<64-hex>，而配置 ACK 存储错误要求裸 64-hex。改为严格接受 PKI 规范的完整域前缀指纹，并原样保存，不剥前缀或同时允许裸值。
- 测试：同步合成回执 fixture 为真实格式，新增裸摘要/大写摘要/错误域/短值拒绝断言。先执行配置 TLS 子用例定位，再执行 provisioning 与完整 web/machine race，全部通过；未跳过、删除或降低断言。该真实配置用例现实际覆盖 owner/OTP、发布/读取、mTLS 补版、ACK 幂等与审计、节点隔离、pending/冻结拒绝及 owner 回执读取。
- 记录：调试仅使用隔离测试数据，临时探针已全部移除，无真实密钥/节点配置读取；该修复与尚在开发的离线工具分开提交。提交前扫描公开内容，远端 CI 以本次提交重新核验。后续 092 再继续初始化/诊断工具与受保护链路集成。
- 对应提交：本次提交。

### 092 — 2026-11-30 — P10.5-E7 离线工具、只读诊断与受保护部署链路（Codex）

- 基线：`5a9366e` 的指纹/覆盖修复已独立通过 CI #58（46418822100）三项全部检查。继续原定初始化/恢复诊断与隔离接线；普通 Hub 启动及 compose 未激活配置服务，不接 VPS。
- 工具：新增 pierops-config init/check/recover 和受保护 Deployment 清单。清单 4 KiB、严格唯一小写字段/未知拒绝、绝对路径、用途清单完整声明；只读取 Ed25519 配置私钥及各用途公钥，不需要 Root 私钥。init/recover 要求精确实例确认；只打开现有 Hub DB，不创建缺失文件。数据库 URI 正确转义空格/?/# 等字符，owner/目录/文件/链接检查，单连接 FULL；check 使用 mode=ro，WAL 不被 immutable 忽略。
- 诊断：复用外部账本规范解析，增加逻辑只读 InspectFence，使用已有锁的只读 fd，不初始化、不更新 SQL、不确认 pending、不创建缺失锁。报告 ready/可向前恢复/旧数据库阻止/不匹配/不可用，未知序列为 null，无密钥/路径/正文输出。SQLite 可能维护 WAL/SHM 辅助文件，未宣称所有文件系统元数据零变化。
- 接线：新增并显式注册 protected-configuration-deployment 生命周期用例，实际使用受保护清单、文件 signer 与 CA/票据公钥、外部 Store、owner/OTP 发布、真实 TLS 拉取和 ACK，最后诊断确认外部序列推进两次。配置使用独立临时 DB，通过不可变已验证 UUID 绑定既有 PKI fixture，避免全局 dbcore 关闭/重置，不删除前面用例状态。原配置 TLS 漏接及实际指纹 bug 已由 091 单独纠正，本片不拿旧 CI 代替新用例验证。
- Docker/产物：make config-tool 已生成本机 Darwin arm64 二进制并 smoke --help；新增独立 Dockerfile.config-tool，无 Dashboard、端口或 Hub 入口，非 root。根 data/cache 加入 Docker 上下文排除。新增 CI 容器构建与无网络/只读根/drop-all/no-new-privileges 启动检查；本机 docker info 确认引擎不可用，未声称本机容器通过。远端镜像 smoke 不等于真实挂载卷端到端验收。
- 实测：工具/provisioning/完整 web machine/router/provisioning race 通过，工具测试覆盖确认缺失/错误、只读连接拒绝 DDL、格式/别名/公开清单拒绝、缺失 DB 不生成、特殊路径、check 不自动确认 pending、显式恢复成功及旧 DB 拒绝抹意图；make config-tool/vet（含 Windows Agent）/fmt/protocol/ui-check 和 diff 通过。提交前扫描公开内容与可达历史。最终 Linux/漏洞/三节点/容器以本次 CI 为准。
- 文档与限制：新增 CONFIG-TOOL 操作说明并同步 README/PROVISIONING/ROADMAP/OPERATIONS/ARCHITECTURE。inventory_complete 是调用方声明，不能证明完整；人工信任重建、历史导入、生产启动、活动应用、换钥及规模验收仍未完成。不开始 Executor/P11/P12。
- 对应提交：本次提交。


### 093 — 2026-11-30 — P10.5-E8 正式受保护启动接线与配置同步（Codex）

- 任务：按新的 E8–E10 任务书推进，E8/E9/E10 分别提交核验，结束后停止审查；不进入 Delivery-B/Executor，不访问正式机器。基线 7620db2，工作树干净，已核对 Run #59；读取架构/路线/最新记录和 Identity/Provisioning/工具/运维/Agent Policy/mTLS/Delivery 文档，以源码为准。
- Hub：本地 manifest 选项默认关闭；显式启用要求实际主数据库路径、managed PKI、mTLS Listener 和显式 ServerAuth 根。独立收集实际票据、当前/历史 generation Root、所有登记 Issuer、ServerAuth 链/根公钥检查配置用途复用，不单靠清单声明。只 OpenFencedStore，不创建/迁移/重置；两个 Router 使用同一受保护 Handler，LIFO 释放 Fence 和专用数据库连接。
- Agent：Linux 可选 provisioning manifest，独立固定公钥和已有候选目录；显式 config-init 确认已有 UUID，启动不初始化。确认 mTLS 后启动单一同步任务，固定周期加抖动/有界指数退避、30 秒上下文、当前换证 Client、取消等待与锁释放；远程文件根不得覆盖密钥/身份/候选及清单目录。候选 ACK 含义不变，没有参数应用和能力扩大。
- 验证：本地 macOS 相关 Agent provisioning/cmd/server race、Hub server/PKI 模块、vet/fmt/protocol/ui 检查执行；Linux 专属实际进程用例在本机明确跳过，不算验收成功。新增 TestFormalHubAgentProvisioning 已实际注册，使用正式 Hub CLI/正式 Agent 二进制、测试 PKI和 SQLite/Fence；含默认关闭、错误 pin/缺账本/旧库/权限拒绝、自动拉取/ACK、自动续期/重启/中断/冻结；最终以本提交 Linux CI 结果核验，失败将继续修复，不提前宣称通过。
- 实机提醒：仓库未见 2026-11-29 实机记录后的真实续期验收补充；记录中的叶证书 2026-12-02 14:02:14 UTC+8、Issuer/ServerAuth 约12月6日到期仍需负责人核查，不假定续期成功，不访问服务器。
- 当前限制：E8 只闭合候选同步。E9 再实现监控覆盖、Agent 独立水位和恢复；E10 再增加独立活动回报、端到端周期证据及规模测量。生产根/远程机器均未操作。
- 对应提交：本次提交。

### 094 — 2026-11-30 — E8 Linux 正式进程验收失败诊断（Codex）

- Run #60（46427670361）漏洞/Fabric/工具容器成功，主检查在真实 Hub/Agent 进程测试失败，不能算 E8 验收完成。Agent 实际注册、自动续期和监控连接已执行，但候选 ACK 等待超时。
- 增加仅输出固定阶段名称的同步失败诊断，绝不输出凭证/响应正文；正式进程用例另用当前持久身份探测实际 mTLS 配置补版路由，只记录状态码，以区分路由/身份/候选处理故障。保留原断言，不扩大跳过范围。
- 本地 Agent provisioning/server 测试通过；macOS 不能替代 Linux 正式进程验收，等待本次 CI 继续定位。E9 未提交工作暂存，先闭合 E8。
- 对应提交：本次提交。

### 095 — 2026-11-30 — E8 修复旧协议能力标记与配置契约错接（Codex）

- Run #61（46428849469）真实探测证明同一正式 mTLS 配置补版路由可返回200，但 Agent 固定阶段诊断显示 configuration_sync 失败。源码确认 Config.Capabilities 包含 ping/message/event/startup_config/pierops_m2 等传输标记，而严格配置能力契约只接受九类明确运维能力；正式接线把两者混用，造成合法配置在本地策略预演时被拒绝。
- 增加 ProvisioningCapabilities，仅从现有 Allows 函数投影九类明确能力；保留原 Capabilities 公告和严格协议拒绝逻辑，不通过放宽未知值校验绕过问题。默认无远程能力，DisableWebSsh 继续优先拒绝。
- 本地 flags/server/provisioning race通过，新增默认/显式开启/全局禁用回归测试。首次新增测试文件遗漏 package 声明已修正，未改安全断言。前一轮全套 macOS 测试暴露既有 jsruntime 的 Darwin process 不支持/系统路径别名问题及一次 machine 临时目录清理竞争，另行记录，不计全套通过；相关 E9模块 race及 vet/fmt/protocol/ui通过。Linux E8仍以本次CI为准。
- 对应提交：本次提交。

### 096 — 2026-11-30 — P10.5-E9 最小活动监控覆盖与 Agent 独立水位（Codex）

- 前置：E8 最终 31382f2，CI #62（46430200188）四项全部通过，正式 Hub/Agent 启动/自动同步/换证/重启/冻结用例实际执行。保留 #60/#61 失败及修复记录。
- Agent：显式 apply_monitoring/fence_directory 成对启用，默认候选语义不变；活动模式只能显式初始化空候选和独立空外部目录，旧候选不自动导入。guarded 标记阻止普通 Receiver 旁路。候选/活动联合摘要、UUID/key绑定、pending→文件原子写→committed，崩溃仅向前恢复；启动及运行中检查缺失/替换目录、权限、链接和水位，错误不抹状态。宿主协调全状态回滚仍不检测。
- 应用：active.json 与 accepted.json 分开，保留确切签名信封与激活时间；先耐久提交再在同一锁内提供完整监控快照。只应用上报秒数和基础信息分钟数，能力仍用本地 Allows 的明确九类投影预演；原本地文件不改、票据/Helper/RBAC边界不变。过期/运行时保护损坏回到启动时本地基础间隔（小数秒也保留），不降低接受水位；新候选失败保留原有效覆盖。每个原有上报循环只有一个 timer，无追赶补发或新增并发同步。
- 测试：本地 flags/provisioning/server race通过；含旧候选/整份旧快照/删除/缺水位、普通路径旁路、过期、策略复核、失败保留候选及LKG、候选/活动/外部 pending和commit各rename故障向前恢复、重复不写及调度无突发。vet（含Windows）/fmt/protocol/ui检查通过。新增正式进程实际观测7秒本地→2秒签名→重启→4秒后继→过期7秒及1分钟基础信息刷新，macOS明确跳过，仅Linux CI计验收。
- 本地全套限制：make test实际失败于既有jsruntime Darwin进程指标/路径别名及一次machine临时目录清理；make test-race一次在并行负载下原正式Agent能力等待超时，单独重跑完整machine生命周期race通过（13.125s）。未删测/放宽断言，不宣称macOS全套绿。提交后仍需本次Linux完整CI；正式周期断言若失败继续修复。
- 文档：更新启用/状态/失败/备份语义；没有人工信任重建工具，不操作真实VPS/CA，不推进下一阶段。E10独立活动回报/展示与测量尚未完成。
- 对应提交：本次提交。

### 097 — 2026-11-30 — P10.5-E10 独立活动报告、完整行为观测与规模测量（Codex）

- 前置：E9 209c814 / CI #63（46431318936）四项全部通过，TestFormalHubAgentProvisioning实际执行221.520秒。E10单独提交，不进入后续安装/Executor/Fabric复杂拓扑阶段。
- 协议/Hub：新增独立规范4KiB活动自报，不改候选ACK/回执。UUID、实际证书归属、时间由机器认证上下文确定；核验已有候选回执、单调版本、已登记签名摘要、活动监控值和有效时间，未知/客户端选择字段拒绝。config.active不可变状态变更审计纳入同一Fence，无新表/服务/迁移；同状态幂等。心跳使用最多1024条临时元数据，重启/淘汰/超过10分钟按未知或陈旧，不能由持久审计重建“当前成功”。
- Agent：候选ACK成功按版本缓存，失败重试且不删除候选；状态变化立即尝试回报，同状态心跳至少15秒（仍受poll/退避控制）。实际请求保留全部认证/签名/完整摘要校验，未放宽服务端限额。快照分别表示未应用/活动/过期/应用失败/需恢复，过期/保护失效报告本机基础参数；能力不扩大。复核发现E9的POST fallback和基础信息循环在默认关闭时改变了原timer节奏，已恢复默认/候选模式原ticker，只在显式活动模式使用动态调度；未额外并行timer。
- UI：独立主动读取活动面板，与候选面板分开；展示发布/接受/活动、两类有效期、参数、心跳/变更时间和固定失败代码，明确节点自报不是独立证明。网络/未知/迟到响应清旧值；DOM场景7项通过。使用独立合成API进行实际浏览器点击及排版检查，已关闭预览；该预览仅算UI检查，不能替代真实Hub/Agent端到端验收。
- 正式程序：原真实Hub/Agent入口追加独立活动记录/owner查询、错误有效参数声明409、客户端UUID选择400、Legacy凭证400、冻结后机器配置/活动拒绝、无空闲审计增长、进程CPU/RSS采样等断言。原自动注册/续期/候选/真实周期/基础信息/重启/断网/过期断言均保留。Hub make test开启verbose保留正式程序行为证据，不额外重复运行进程。macOS只编译并明确跳过Linux可选进程测试，本次最终验收须核实Linux CI。
- 测量：显式执行1×1、10×5、50×1、50×10场景（节点×历史），完整水位未跳过。最终50×10发布P95 29.986ms、读P95 8.501ms、ACK P95 29.508ms；五轮相同状态CPU12.039s、审计增长0，进程累计峰值RSS30343168bytes。历史增长成本已明显可见，建议60秒以上poll并后续独立测量优化；详见性能报告及原始字段。首次多节点fixture触发既有token唯一约束后修复合成数据；最终测量在活动到期元数据补齐后重跑，不混用失败或旧结果。
- 验证：本地Hub provisioning/web provisioning/web machine/router/protocol/server race通过，Agent provisioning/server/protocol race通过，覆盖ACK失败重试后不重复发送、活动/过期/损坏快照、严格契约、外部审计篡改/旁路、幂等与版本倒退等。vet（含Windows）/fmt/protocol/ui及diff通过。此前macOS全套平台/负载问题见096；不宣称macOS全套通过。本次提交公开内容/历史扫描后推送，四项Linux CI结果与最终交接另行追加。
- 限制：自报非远程证明；同UID/root协调全状态回退不可检测；同状态证书归属保留首次记录，最新心跳不持久化；手工信任重建、密钥轮换/跨钥历史、长期离线、完整发布界面及真实生产验收未完成。真实VPS/生产CA未操作，原到期记录仍待负责人核查。
- 对应提交：本次提交。

### 098 — 2026-11-30 — E10 收尾明确有界历史恢复状态（Codex）

- 复核发现：超过16个后继虽已拒绝跳版，但E8同步仅记录通用失败，尚不能通过E10活动面板明确区分需要受控恢复。补版409现在产生固定history_recovery_required，不删除/清空/跳过候选水位；仅成功验签并匹配连续历史/确切anchor后解除。已有有效监控LKG可继续，过期本机回退；本地可信状态损坏提示优先。没有增加信任重建或跳版工具。
- 测试：真实mTLS单元场景增加409分类、状态自报、水位不变及完整anchor复核解除；正式Hub/Agent进程用例追加暂停隔离Agent、真实owner连续发布17版、恢复后拒绝跳版并报告受控恢复。活动owner探测降至3秒一次以遵守原每来源限额，未放宽服务端限额或安全断言。
- 双端协议只新增固定失败代码，候选ACK不变；UI同时保留过期和受控恢复提示。继续核验目标CI，之前28cce9e的运行不替代本修复后的验收；不涉及真实节点。
- 对应提交：本次提交。

- 098补充：隔离Agent暂停期间重启Hub，以移除暂停前的在途旧响应，并实测持久活动记录在新Hub上心跳为未知/陈旧；恢复后再获取17版差距状态。子进程清理先SIGCONT再结束，失败路径不遗留暂停进程。

### 099 — 2026-11-30 — 正式跨模块进程测试禁用结果缓存（Codex）

- 复核：正式Hub测试通过子进程构建Agent/Hub CLI，另一个模块或CLI源码不是父测试包的正常Go依赖；仅使用默认go test结果缓存可能在只改外部源码时复用旧验收结果。既有E8/E9日志已核对实际执行时长，不据此推翻已取得的真实结果。
- make test/test-race明确增加-count=1，保留原包/断言/平台范围，确保每次完整检查实际执行，Hub verbose保留行为证据。不修改安全断言或扩大跳过范围。
- 098已在本地完成Agent provisioning/protocol race及vet/fmt/protocol/ui检查；Mac进程用例只编译并明确跳过，最终Linux按本次目标提交重新核验。首次推送098网络长时间无响应，已核对远端仍在28cce9e后中止，随后以有界网络重试推送；未强推或改写提交。
- 对应提交：本次提交。

### 100 — 2026-11-30 — E8–E10 最终Linux核验与正式交接（Codex）

- 已核实 d812562 / Run #65（46436663794）四项全部成功：完整test/vet/格式/协议/UI/原公开历史检查与race、漏洞、Fabric三节点netns、离线工具容器；test/test-race禁用结果缓存。正式TestFormalHubAgentProvisioning真实执行249.13秒，包含活动报告/真实间隔/基本信息、续期/重启/断网/过期、17个后继拒绝跳版并明确恢复状态、重启后旧审计不变成新心跳、冻结及错误声明拒绝。
- 真实窗口记录：4个样本的7秒基础窗口22.982503609s、2秒目标窗口7.999273604s、重启2秒8.000102785s、4秒目标13.002594682s、过期7秒22.997267s；基础信息刷新1m1.803357603s。保留原1秒调度粒度和实际开销，不宣称精准硬实时。单个Linux race Agent 10.003s观测CPU0.080s、RSS55556kB、活动审计增长0，不能全部归因于配置同步或外推生产。
- 提交正式阶段报告 HANDOFF-P10.5-E8-E10-2026-11-30，含范围/源码/决策、各提交、阶段验证、正式程序原始证据/CI链接、性能数据与限制、P10.5-F/P10.6准入评估；更新README/PROVISIONING/ROADMAP和性能文档。本步骤仅文档，无运行代码变更；提交后检查该文档提交的四项CI及工作树。
- 本轮不再推进实现，等待独立审查；未访问真实VPS或维护其CA/证书，旧实机续期/到期仍需负责人核查。P10.5-F、P10.6-B、Executor、P11/P12、AppAPI/MCP未启动。
- 对应提交：本次提交。

### 101 — 2026-12-01 — P10.5-F Section 0 复核与运行中用途隔离修复（Codex）

- 基线：26a08c0，工作树干净，fetch核对main一致，Run #66已核实四项成功。重新读取任务书、架构/路线/Identity/配置/工具/运维/本地策略/mTLS/Delivery及E8–E10交接/测量；新任务有条件批准F1–F5，旧停止条件不再阻止该范围。
- 复核：候选/活动联合摘要、外部pending与向前恢复、普通Receiver拒绝guarded状态、重启复核、过期基础参数、机器身份绑定及陈旧心跳边界与实际入口已存在。保留-count=1和全部原断言。不制造无源码依据的问题，不访问正式VPS。
- 发现及修复：实际PKI公钥清单启动时读取，但运行中的新CA材料未再次核查配置用途隔离。正式Store现在每次入口重新读取实际当前/历史Root、登记/退役Issuer、实际票据、ServerAuth以及声明公钥引用，冲突/无法核查时拒绝配置访问；不降级普通Store、不重置Fence。现有身份/PKI授权gate保持作用；没有新后台服务或密钥生成。
- 测试：本地provisioning/server/web provisioning/完整machine race通过；新增可变清单冲突阻断读/补版/发布/活动与修复无需水位重置回归。正式Hub/Agent进程追加启动后引入隔离历史CA用途冲突、实际HTTP503及移除冲突后200，Linux最终结果以本次CI为准；macOS只编译并明确跳过Linux专属进程。后续F1仅在阻塞修复通过后继续。
- 决策：F1首版采用受控离线管理员信任更新，配置签名权不兼任信任变更权；不增加另一套PKI。具体实现与证据在后续切片记录，不以本条宣称已完成。
- 对应提交：本次提交。

### 102 · 2026-12-01 · P10.5-F1 独立离线信任生命周期与跨钥历史

- 目标：在原独立配置签名/Fence 上支持显式换钥，不把普通签名权扩大成信任管理权。
- 改动：双端 `protocol/v2/config_trust`、原 Sync 验签适配、Hub provisioning/离线 config 工具/PKI inventory gate、Agent 受保护 trust.json 与 `config-trust`、活动自报及 Identity Center 显示、Makefile 协议一致性检查、正式进程验收。
- 决定：固定初始完整 KeyID 只绑定持久域；独立管理员带外确认完整策略 SHA-256、实例/节点、理由及预期 generation。唯一 active 签发，overlap 可当前验证，retired/revoked 仅精确已登记历史。Hub 离线事务由既有 Fence 和 config.trust 审计绑定原始历史摘要；Agent trust.json 纳入原联合外部 Fence，重新核验 retained accepted/active，不重置 revision/UUID/身份。
- 安全验证：新增跨钥连续性、已撤销键伪造回溯时间的未知历史拒绝、单调 generation/终态不可复活、独立信任文件/数据库快照回滚拒绝、用途冲突、离线管理 scope 禁发布、旧私钥丢失后固定原公钥管理、原子写前后崩溃、无 Fence 拒绝安装。PKI shared gate 覆盖离线信任决策，已有在线 gate 保留；实际用途清单包含所有历史配置公钥。
- 实际验证：本地双模块相关单测通过；fmt-check/protocol-check/ui-check 通过。正式 Linux 进程测试已加入真实工具计划/确认/节点导出和真实 Agent 安装、保留 A anchor 后以 B 发布下一 revision；macOS 仅编译该测试并按原 Linux 限制跳过，实际执行等待本次 CI。race/vet 结果及远端结果在后续记录追加，未执行的验收不算通过。前置 Section 0 提交 e3c52fc 的 CI #67（46564446120）四项已全部通过。
- 限制/后续：F2 长期离线分段恢复、F3 完整预演发布页面、F4 性能及 F5 最终验收尚未完成；本条不代表 P10.5-F 完成。带外文件必须可信交付，摘要自身不认证来源；root 协调恢复全部独立状态仍不在保证内。无 Fence 的遗留候选迁移尚需有证据的运维流程，禁止删水位重建。
- 提交：本次提交。

102 本地验证补记：双端新增模块及原安全相关模块 `-count=1 -race` 均通过；Hub 相关模块 vet、Agent 相关模块 vet/Windows vet 通过。曾从仓库根直接调用跨模块 vet，因双模块边界正确拒绝，改为进入各模块执行；未修改模块布局或检查范围。活动界面补测撤销及信任落后状态。远端 Linux 正式程序换钥流程仍须以本次 CI 为准。

### 103 · 2026-12-01 · P10.5-F2 有界分段离线恢复及人工向前复核

- 目标：解决超过原 16 后继窗口的离线节点，不跳版、不接受中间页、不让旧配置签名代替信任更新。
- 改动：双端 recovery 协议/历史证据验证；Hub 受保护 Recovery 与独立 mTLS 机器路由；Agent 持久进度/原始页、RunSync 衔接及人工 config-check/recover/discard-progress；正式进程验收从原 17 版 gap 明确报错扩展为保留原短 Sync 409 并由真实 Agent 完成两页恢复。
- 决定：固定原 anchor、target revision/digest、全有序历史摘要、信任 generation 和 cursor；逐条原签名及独立精确退役/撤销历史证据；完整链与当前末版授权/有效期/本地策略均通过才一次提交最终候选。进度纳入独立 Fence，每次网络前持久记账，成功页只退还当次；4096 后继/64MiB/30分钟/32累计失败，单次16页60秒、单请求15秒。
- 人工路径：检查不写水位、不隐式 finalize；只向前完成已核实 pending；放弃非接受进度必须确认精确摘要及理由，并先保留受保护复核记录；不删身份、信任或主水位。仅在替换清单持久后清理其原引用且摘要吻合的页，不扫描其他文件。原正常恢复仍只向前，序列耗尽拒绝溢出。
- 实际验证：Hub/Agent recovery、原 provisioning、机器 HTTP、服务接线、协议的本地单测/race 通过；Agent 跨退役键+过期中间证据、中断重启、部分页不接受/不激活、分叉/anchor/generation/页损坏/末版过期拒绝、持久尝试/时间预算和进度回滚、只读检查/显式向前/禁止 pending-old reset、审计式进度放弃均通过。Agent vet 与 Windows vet 通过。macOS 正式 Linux 程序测试按原平台边界跳过，本次 Linux 真正执行以远端 CI 为准。
- 未完成/风险：F3 发布预演页面、F4 完整性能测量优化、F5 全阶段验收/最终交接仍待完成；本条不宣称完整 P10.5-F 完成。页恢复会重复验证完整历史，成本有界但需 F4 定量测量。缺少可信历史或所有可信状态协调丢失时无强制清水位路径，仍需带外审查。
- 提交：本次提交；F1 的远端 CI #68 尚在运行，最终结果后续追加。

102/103 远端验证补记：F1 提交 `5ee96c4` 的 CI #68（46567034622）四项已全部通过，包含 Linux 正式 Hub/Agent/离线工具换钥及原完整测试/race、漏洞检查、三节点 netns 和隔离工具容器。保留全部既有安全断言及 `-count=1`。F2 本地 fmt/protocol/ui、相关 Hub vet 和 Agent/Windows vet 均通过；F2 正式进程新增两页恢复等待其独立 CI，不用 F1 结果替代。

103 CI 修正记录：F2 提交 183be5e 的 CI #69（46568266064）中，真实 Agent 已通过两页原始证据恢复并接受/激活 v19；随后原冻结断言错误地仍以恢复前 v2 比较，导致主测试失败，其他三项通过。将冻结基线明确更新为刚验证的 v19 完整候选字节，保持冻结后字节完全一致的原安全要求，不删断言、不增加跳过；本次独立修复后重跑完整 CI。

103 CI 时钟补记：冻结基线修复提交 47d0e3c 的 CI #70（46569383258）正式 Hub/Agent 完整流程已通过（含两页恢复与冻结保持）。race 阶段触发原真实 TLS 单测的秒边界：PullSync 以实际当前时间持久接受，后续 ActivitySnapshot 却使用测试开始时截断的旧 now，跨秒后正确报告 clock rollback/local_state_unverifiable，和该测试期待的历史 gap 分类冲突。将两处真实网络后的快照观察时间改为 time.Now().UTC()，保留所有状态/原因/revision 断言，显式时钟回退拒绝测试继续保留。该修复独立提交并重跑完整 CI。

### 104 · 2026-12-01 · P10.5-F3 配置草稿、预演、复核与受控发布

- 目标：以既有轻量 Identity Center 完成两个监控参数的日常编辑/预演/发布及新 revision 回退。
- 改动：Hub ReviewContext/PublishReviewed、短期有界 review 引用、新 owner 管理路由、同源预演授权拆分（原变更入口仍要求 step-up）、双端可比较的本机能力 mask 自报、轻量 HTML/JS 编辑器及 Go/JS 回归。
- 决定：预演不签名/不持久发布/不要求 TOTP，最终发布仍复用 owner/同源/JSON/step-up/UUID/Idempotency-Key/mTLS 节点 gate；服务端保留不可变 proposal 和会话用户/节点/信任/期限绑定，不接受前端修改预演内容。最多 128 份/120 秒预演，重启丢弃；最终受保护事务重核签发信任、期限并 CAS。旧受控 publish API 保留原独立安全边界，新页面只调用 reviewed-publish。历史参数复制为新草稿，签新 revision。
- 实际验证：相关 Hub/Agent 单测通过；JS 11 项通过，覆盖未签名预演/未知策略、UUID 复核、TOTP 只在最终头部传输且清除、重试幂等键、输入失效及切换节点迟到响应隔离。真实 HTTP 新增 owner/非 owner、无 step-up、跨站、并发 CAS、重复提交仅一审计、冻结拒绝；核心测试覆盖信任变化/过期预演拒绝与新 revision 回退。曾将新 HTTP 测试作为第二个顶层共享 DB fixture，暴露原全局连接在另一 fixture 清理后关闭；将新场景并入原 fixture 的独立子测试，未删除/跳过原测试或改动安全断言，完整 race 重跑结果后续补记。
- 浏览器：本地**隔离模拟数据**检查真实 HTML/JS 的桌面及 390×844 移动布局、历史复制 5→6、未知策略差异复核、UUID/勾选及发布结果；移动页面宽 390、内容宽 390，无横向页面溢出。该检查只证明 UI，真实授权由 Go HTTP/正式进程验收证明；临时页及服务已关闭，没有访问 VPS。
- 未完成：F4 性能定位/测量优化和 F5 正式程序全阶段复核/交接仍待完成；F2 正式进程 CI #69 仍待最终结果，不把本地或模拟页面当作 Linux 部署验收。本条不声明 P10.5-F 完成。
- 提交：本次提交。

104 验证补记：修正新测试 fixture 接入后，完整 `web/machine` 及 provisioning、enrollment、router、协议的 `-count=1 -race` 全部通过；Agent provisioning/protocol/server race 及 vet 通过，11 项 UI 检查和 fmt/protocol 检查通过。未扩大任何测试跳过范围。

104 状态语义补记：准备正式 Release 模式对比时发现，管理员本地关闭 ApplyMonitoring 后，保留 active.json 的候选进程可能仍把此前活动覆盖作为当前有效参数自报。已让报告显式接收本进程 opt-in；这种情况报告 apply_disabled/monitoring_application_disabled 及实际本机基础参数，保留原活动证据/水位，不再把持久旧记录当作当前应用。新增回归验证，未修改能力边界。

104 交付前补记：为排除未提交性能优化对本切片验证的影响，已将暂存区源码归档到独立临时目录，按双模块分别执行核心 race、Agent vet/Windows vet；Hub provisioning、HTTP/机器、enrollment、router、协议及 Agent provisioning/server/protocol 全部通过。新增 apply_disabled 与策略遥测检查后 UI 共 12 项。未将临时源码、模拟状态、构建二进制或剖析文件加入仓库。

103 最终远端结果：时钟修复提交 `8047112` 的 CI #71（46570650467）四项全部通过，正式 Hub/Agent 两页恢复、冻结保持和完整 test/race/vet/公开检查、netns/容器/漏洞检查均通过。#69/#70 的失败作为诊断记录保留，不作为成功证据。104 的纯暂存区版本（尚不包含性能扫描优化及后续 F5）已在独立副本完成核心 race/vet/Windows vet，发布前检查覆盖签名瞬间的预演截止。

### 105 · 2026-12-01 · P10.5-F4 有依据的流式摘要优化与规模/Release 测量

- 目标：定位完整历史校验开销，保持每次外部持久状态复核，不扩大运行架构。
- 依据：50×10 原 workload CPU pprof 的完整摘要路径采样 8.00s、GORM ScanRows 2.59s，内存 pprof 显示逐行扫描反射分配显著；不是凭直觉删除安全检查。
- 改动：Fence 原四类表显式全部列、复用单次查询的扫描目标、仍原流式 canonical JSON/SHA-256；新增旧 ORM 编码器对照、所有 owned 字段覆盖和持久改动不被缓存遮盖验证。所有原 Fence/签名/用途/CAS/审计/WAL/FULL/崩溃恢复检查保留，无结果缓存、新服务/依赖/新存储框架。
- 实测：50×10 同 workload 主分配 5,939,173,720→3,565,265,784 bytes，CPU 20.992→16.644s，读取 P95 8.220→6.143ms，发布 P95 28.043→25.891ms；发布 P50 20.108→20.937ms 没有改善。完整五场景 1×1/10×10/50×10/50×50/100×10 本机实际执行 578.02s，全部通过；每场景八并发四十请求失败数0、相同状态审计增长0。原10×5/50×1手动测量场景保留，未删除测试。
- 边界：Store 合成测试不含真实 HTTP/mTLS/动态 PKI 材料读取，不是生产容量承诺；RSS 为进程累计峰值。50×50 读取 P95 28.958ms、五轮空闲合成 CPU 44.538s 显示完整历史仍随规模增长，建议较长历史从60–120秒同步起步，不保证无限缩短轮询。
- 产物：`docs/PROVISIONING-PERFORMANCE-2026-12-01.md` 及三份纯合成原始记录。私有 DB/CA/配置、pprof/二进制不提交。新增手动 `Provisioning release profile` workflow，实际非race/trimpath/stripped/Agent CGO=0 构建，保留完整正式程序断言；五模式本进程CPU/RSS测量推送后执行并追加结果，不拿旧race RSS当Release数据。
- 实际验证：本地 fence/trust/recovery/review race、兼容摘要/字段覆盖、相关 vet/格式检查执行；正式 Linux Release 对比及四项 CI 尚待本次提交后核验。F5完整跨退役键窗口/撤销/新revision回退与最终文档随后独立完成。
- 提交：本次提交。

104/105 验证结果补记：F3 `dec06d9` 的 CI #72（46571671387）四项全绿，含真实程序 unsigned preview→owner reviewed-publish、既有换钥/两页恢复和全部测试/race。F4 纯暂存区归档副本（不含后续F5改动）相关模块 race/vet、旧10×5/50×1手动测量复跑通过。当前macOS执行完整 make test-race 通过；make test 仍在原未改动 jsruntime 的Darwin用例失败，具体失败按最终交接记录，未降低或跳过断言。

105 Release 清单复核：候选模式的 ApplyMonitoring=false 在 Agent 的 canonical/omitempty 清单中必须省略字段，不能将 true 直接替换成显式 false。测量夹具现改为移除该 opt-in 字段，保留独立 Fence；不放宽正式解析器或改变生产权限。单独提交修正，原运行不能作为最终 Release 通过证据，后续重跑；正常CI如被新提交取消亦不计成功。

### 106 · 2026-12-01 · P10.5-F5 正式跨退役键恢复/新版本回退及交接收尾

- 目标：在明确注册的正式 Hub/Agent 进程中串起独立换钥、错过窗口、跨退役历史、长期离线和受控回退，不用mock或API成功字段替代实际运行。
- 改动：真实过程 A→B 后停止/暂停 Agent，在B签发3–10期间离线C换钥、B retired/A revoked，真实CLI将信任1→3装入原节点/水位，再由C签发11–19；恢复两页原始签名到19，复制A历史参数经owner预演/发布签成C的20，实际观察2秒报告，最后冻结/永久撤销且水位不变。真实 config-check 前后独立 Fence 字节相同。
- 最终复核修复：Agent离线 trust/discard 管理打开拒绝任何 pending，不隐式完成先前操作；原正常运行向前恢复保留。只读诊断补充恢复target/cursor/计费尝试/字节页数/年龄与预算、信任、证据、末版复核状态，不重置或访问网络。新增严格管理pending拒绝及只读预算诊断回归。
- 文档：README/PROVISIONING/CONFIG-TOOL/OPERATIONS/ARCHITECTURE/AGENT-POLICY/IDENTITY-ROADMAP/ROADMAP、性能报告和13项HANDOFF统一补充使用、换钥/泄露、恢复/回退、自报、容量、备份和真实部署边界；交接暂为验证稿，F5 CI和Release最终结果后更新。
- 实际验证：本地完整race、vet/Windows vet、12项UI/fmt/protocol/vuln/Agent全量通过；新Agent管理/诊断相关race通过。macOS完整make test仍仅原jsruntime Darwin指标/CommonJS别名两项失败，未改/跳过原断言。正式F5进程在macOS按原Linux边界编译/跳过，等待本次远端真正执行，不宣称已通过。
- 前片结果：F4规范清单修正7381bac的CI #74（46573004501）四项全绿；#73取消不计通过。Release运行2（46573301165）仍在执行，原运行1不得当作成功证据。当前源码无真实生产CA/私钥/DB/凭据；原实机证书到期仍需负责人核查，不访问服务器。
- 提交：本次提交；正式结果追加后停止，等待负责人及独立审查，不进入P10.6-B/Executor/P11/P12/AppAPI/MCP。

### 107 · 2026-12-01 · F5 预演依据的已知机器状态变化复核

- 目标：补齐复核期间已知节点自报状态变化的处理，避免审批仍展示旧本地限制/基础参数的依据。
- 改动：短期review额外绑定当时已验证config.active审计编号；最终受保护写事务核对该节点最新活动审计，同状态心跳不产生审计因此不无故失效。已知本地策略/base参数、应用状态或报告身份变化后须重新读取/预演；离线未知仍明确未知，不把自报变成授权。
- 验证：新增无报告→真实持久活动报告变化后旧review拒绝、新依据可发布的回归；核心provisioning/HTTP/机器/router race及vet执行，结果随最终CI核验。原角色/同源/step-up/UUID/CAS/信任/签发期限检查保持；Agent源码未变。
- 边界：未收到的本机变化无法由Hub推断，机器自报仍不是远程证明。此为F5内收尾，无通用审批引擎/新依赖。
- 提交：本次提交；371f6bb的中间CI如被替代取消不计最终成功。

107 正式用例同步补记：A→B 后先等待新Hub收到信任generation=1的真实活动报告，再预演下一版；避免“刚启动Agent的新信任自报”恰好在预演/发布之间改变依据而触发正确的409。保留并发变化拒绝测试，不放松服务端或扩大等待/跳过；正常流程明确读取稳定的新依据。

### 108 · 2026-12-03 · P10.5-F 正式结果确认与阶段交接

- 目标：接续12月1日开发，重新核验远端实际结果，完成13项正式交接并停止功能推进。
- 基线：本地/远端main一致为1ed37339b1275215b710ea647730e4a73e73d535，未覆盖已有未提交的交接/性能文档。无新增Go代码、依赖、VPS或CA操作。
- 远端实证：CI #77（46575820370）四项全绿；原make test/test-race/vet/fmt/protocol/ui/vuln/check-public、Fabric三节点netns及隔离配置工具容器全部保留/通过。正式Hub/Agent进程282.05秒，确认未签名预演、A撤销/B退役/C签发、原水位2跨两页历史恢复19、C新签20回退并观测实际报告、冻结/撤销不降低水位。原始时窗另存脱敏记录，1秒调度不承诺精确硬实时。
- Release实证：运行3（46575120289）361.98秒全流程通过，非race/trimpath/stripped/Agent CGO=0；五模式实际CPU/RSS及原始记录补入性能报告。Agent目录371f6bb与最终1ed3733完全一致，后续只改Hub审查依据及用例同步，最终Hub由CI #77独立核验。运行2亦通过，运行1失败、#73/#75/#76取消均不作为通过证据。
- 产物：HANDOFF-P10.5-F正式13项交接、性能补记、正式进程和Release脱敏原始记录；历史DEVLOG不改写。只保留代码/公开材料，无私钥、DB、真实清单或凭据。
- 本地验证边界：12月1日完整race/vet/Windows vet/UI12项/格式/协议/vuln及Agent全量通过；macOS完整make test仍是原jsruntime Darwin指标/CommonJS别名两项失败。原本机逐提交公开扫描曾启动但未取得结束结果，本次不补造本机通过；以已验证CI原检查和本次同规则全历史去重扫描为准。
- 实机提醒：仓库仍无11月29日之后的实际续期证据；原定12月2日14:02:14（UTC+8）叶证书到期日已过，Issuer/ServerAuth约12月6日，应由负责人核查实际状态，不能从隔离CI推断续期或实际过期。
- 结论/停止：具备P10.5-F功能及隔离代码交付条件，生产安全和真实部署仍待审查/验收。本次仅文档/记录提交，待该提交CI核验后停止；不推进P10.6-B、Executor EX0–EX6、P11/P12、AppAPI/MCP。
- 提交：本次提交。

108 格式补记：最终脱敏记录整理为单一末尾换行，修复diff-check的两处空行提示；无数据/源码变化。公开扫描沿用原规则核查当前跟踪树及111个可达提交、1771个唯一blob，零发现；交付相对链接全部有效。最终文档提交的CI结果以实际核验为准。

### 109 · 2026-12-04 · 公网五节点实机验收报告归档与文档同步

- 目标：把 2026-12-04 公网五节点实机部署与联合验收的交付物归档进仓库，并让 README 与 Fabric、配置工具文档反映实机结论；不修改任何 Go/前端源码与 CI。
- 基线：`940abe86d20fba731a46b6ecffc99e7b528ff2fb`（本地与 `origin/main` 一致），验收使用该提交的固定源码构建。
- 改动：新增 `docs/acceptance/2026-12-04-5node-940abe8/`，原样归档验收报告 PDF、测试矩阵、发现清单与性能记录（不改动数据与结论）；`README.md` 顶部增加验收入口（有条件通过结论、两项中高发现、未测/受阻项），并更正“真实 VPS/公网多节点验收未完成”一类过时表述；`docs/FABRIC.md` 新增 §9，记录 `F-FABRIC-01`（Docker 宿主 FORWARD DROP 静默阻断 `pf*` 转发的前置条件）、`F-FABRIC-02`（`rotate-key` 后 Hub IPAM 公钥未同步、revision 未递增，及实测有效的 keygen 恢复路径）、`F-FABRIC-03`（成员/分配无删除路径，无公钥分配阻断全网计划），并在 §7 轮换段落加入指向 §9 的警示；`docs/CONFIG-TOOL.md` 新增 `F-PROV-01` 实机启用摩擦与前置条件（宿主 uid 执行、`/var/lib/docker` 穿越权限、组写位、`0700` 清单目录）。
- 验证：公开内容检查沿用 `scripts/check-public.py` 的原规则（路径过滤与密钥模式未改），对当前跟踪树与全部可达提交按 blob-path 组合去重扫描，零发现（95 个提交、1648 个唯一 blob、1689 个 blob-path 组合）；原脚本逐提交重复读取同一 blob，本机单次运行超出沙箱命令时限，未取得完整单次输出，该规则同时由 CI 的 `make check-public` 独立执行。`git diff --check` 通过；人工复核 `git status`/`git diff` 仅 `README.md` 与 `docs/` 变化，归档文件为原文件逐字节复制（SHA-256 一致）。Linux CI 以本次推送后的 Run 为准。
- 边界：归档的是验收方自己的报告，不是独立第三方复核；`T-DEP-06` 管理 UI 浏览器实测、`T-OPS-09` 允许根外上传的完成阶段、`T-FAB-14` Fabric 吞吐与 `T-ID-11` 72 小时续期观察仍未完成，`F-FABRIC-02`/`F-FABRIC-03` 待修。报告“配套文件”列出的 `architecture.svg` 未随交付提供，未归档。本轮不访问服务器、不改代码，不推进 P10.6-B/Executor/P11/P12。
- 提交：本次提交。

### 110 · 2026-12-04 · 五节点实测发现修复与下一轮验收指南

- 目标/基线：从干净工作树快进到报告归档88275c2，以940abe8实测报告和现行源码为依据修复；本轮未登录或修改测试服务器，不推进P10.6-B/Executor/P11/P12。
- Fabric：keygen/rotate-key按实际节点/接口解析分配，省略network_id仍事务登记公钥并递增revision，错误显式网络派发前拒绝；同公钥重试幂等。远端换钥与SQL无法构成同一事务，登记失败明确提示通过keygen核对后向前恢复，不吞错误、不恢复旧钥。元数据写入与原计划下发串行。
- 成员：新增owner DELETE members接口，完整UUID确认、revision CAS、原同源/敏感验证；事务删除分配及相关ACL、递增revision、记录审计。新增释放地址隔离表防止离线旧Peer/ACL误命中新节点，禁止自动复用。此为期望成员删除，必须另行apply并核对存活内核Peer；不宣称删除即数据面撤权，退役/离线机器仍需带外处置。
- 其他：计划显示宿主FORWARD前置条件但不改宿主规则；节点状态读取实际期望成员并明确不是内核证明；Hub镜像同平台内置离线配置工具，CLI仅输出固定失败阶段；任务查询仅关联公开资产字段，不加载token/私有备注/计费值；横幅区分Agent服务用户与非root执行身份。没有找到源码硬编码旧域名的证据，旧Komari横幅来源需在实机另查；BasicInfo库字段为空也不能仅由查询修复证明已解决。
- 产物：docs/ACCEPTANCE-RETEST-2026-12-04.md，按优先级给出构建/快照/权限挂载、换钥恢复、无钥残留移除与地址隔离、ACL/Peer撤权、转发/状态、浏览器/根外上传/吞吐/续期/长稳及停止恢复标准；README/FABRIC/CONFIG-TOOL/ROADMAP新增入口，原报告不改写。CI保留原四项并新增实际Hub镜像内工具启动检查。
- 实际验证：本地相关Hub七包非race、Agent cmd/terminal非race通过，fmt/protocol和12项UI通过。初轮本机并行编译造成资源争用，原WebSocket心跳测试超时，停止重复测试进程并限制并行后同一完整目标集通过，未改原超时/断言。新增回归覆盖省略网络编号、旧计划拒绝、SQL失败原子性、未确认Helper回复、登记丢失不成功、成员CAS/owner/同源/2FA/审计、ACL清理/地址不复用与资产隐私；race/vet/公开扫描及最终远端结果随后补记。
- 边界：不做真实网络/吞吐/续期新结论，修复版实机复验待按指南执行。新增隔离表无自动回收路径，容量与退役节点残留需人工评审；文档前置条件不等于自动识别全部宿主防火墙。
- 对应提交：本次提交。

110 本地结果补记：相关Hub七包及Agent cmd/terminal的-count=1 -race通过；相关Hub/Agent vet、Windows cmd/terminal vet通过；Linux Agent cmd测试二进制交叉编译通过（仅编译，Linux实际执行待CI）。同原公开检查规则对全部跟踪树及114个可达提交、1787个唯一blob、1834个blob-path组合去重扫描零发现，未修改原规则；原完整检查仍由CI执行。最终提交新增的Hub镜像及Linux全套测试/漏洞/netns以对应远端Run为准，未伪称本机Docker运行或实机复验完成。

110 收尾复核：换钥同样复用启用时的敏感二次验证；成员删除在等待编排锁后重新核对owner与OTP，已取消请求不提交。新增无OTP换钥401回归；最终Fabric/路由race与vet再次通过。

110 远端结果：修复代码a231fddcfad724a2e1b2b28274e945bd2898c78d的CI #81（47323365729）五项全部成功：原完整Linux检查/测试/race、三节点netns、漏洞、独立配置工具容器，新增实际Hub镜像构建与同镜像内非root/无网络/只读工具启动。源码关口已通过；本次只把该结果补入指南和日志，无服务器访问或源码变化，实机复验仍待执行。

### 111 · 2026-12-17 · Fabric 成员操作与预览确认

- 从 47f62a2 快进至 origin/main 的 1edad44。远端新增 README 定位说明，沿用步骤 110 的后端接口和验收范围。
- hub/web/platform/fabric.html、fabric.js 为 owner 增加成员移除和换钥确认，按操作提交完整 UUID 与 revision 或 ROTATE，验证码仅经请求头传递。取消及提交清空输入，冲突或结果不明确时不自动重试。成员状态来自节点响应，计划警告单列，切换网络和重新加载时丢弃旧预览与迟到响应。
- Makefile 将 scripts/test-fabric-lifecycle.mjs 接入 ui-check。docs/ACCEPTANCE-RETEST-2026-12-04.md 补充浏览器复验，保留原始报告。
- 本地 make ui-check 18 项通过，含 6 项 Fabric 回归。首次 Go 检查受缓存写入权限限制，允许使用本机缓存后以 -count=1 复测，Hub web/router、web/fabric 通过，web/platform 编译通过且无独立测试。无头 Chrome 临时配置加载本地页面，模拟 API 验证原生模态框、核心提示、取消清空和单次 DELETE 通过。
- 未连接 VPS，真实 2FA、换钥、撤权、下发和内核收敛待实机复验。没有改变后端权限或推进其他阶段。对应提交为本次提交。

### 112 · 2026-12-17 · 修复 CI #84 的依赖扫描告警

- 步骤 111 提交 a268741，CI #84 的 Known vulnerabilities 失败。公开检查注释涉及 IDNA 和 HTTP/2。本地 Go 1.26.11 执行 make vuln 在 Hub 阶段复现 x/net v0.63.0 及标准库告警，因首个模块失败，该次未扫描 Agent。
- Hub 和 Agent 的 go.mod、go.sum 同步更新 x/net 至 v0.64.0，Hub 按依赖要求更新 x/crypto 至 v0.60.0。核对 tidy 差异后移除旧校验和。保留 CI 的 1.26.x 最新补丁策略、语言版本和原扫描门槛。
- 使用 GOTOOLCHAIN=go1.26.12 执行 make vuln，两个模块均返回 No vulnerabilities found。相同工具链下 -count=1 测试 Hub web/router、web/fabric 和 Agent server/... 通过。
- 构建验收产物时使用 Go 1.26.12 或该系列更新补丁并核对实际构建版本。依赖升级不会修复旧二进制内的标准库。本轮未部署。远端全套结果以本次提交对应的 Actions 为准。
- 对应提交为本次提交。

### 113 · 2026-12-17 · 五节点复验归档

- docs/acceptance、ROADMAP 分开记录 47f62a2 生命周期验证和 18dac64 部分升级抽查。依据现场两轮报告脱敏整理，未登录服务器。
- 核对本地和远端 main 均为 18dac64，GitHub CI #85 五项成功。未把既有阻断计为撤权证明，未把单次有效期计为续期证据。05、浏览器及 OTP 等待补验。
- 对应提交为本次提交。

### 114 · 2026-12-17 · 本人双重验证绑定

- Hub accounts、admin、public/login、访问中间件、路由、dashboard 和 docs/ACCESS 新增本人绑定。替换原 GET、明文密钥 Cookie 和 URL 验证码，使用密码复核、限流、用户与会话绑定的短期内存挑战、单次消费及带审计的条件写入。拒绝 API Key 管理个人绑定，不开放普通用户解绑或全局编排。密码登录读取账号状态失败时拒绝。
- 原路由测试准备使用强制重置导致测试会话按设计被注销，改为只初始化测试密码哈希。Go 1.26.12 下 router、api/admin、accounts、api/public、fabric 五包 race 和 vet 通过，覆盖真实 TOTP 绑定、跨会话、失效、重放、审计回滚及权限。Makefile 增加 dashboard.js 语法检查，make ui-check 原 18 项及 fmt-check 通过。隔离 Chrome 模拟响应验证弹窗、取消、清空和验证头通过。
- 旧绑定客户端需要升级。未实测线上浏览器、真实账号或换钥。本期不提供自助恢复，内存挑战要求同进程完成。对应提交为本次提交。

### 115 · 2026-12-17 · 双架构验收包交付

- 现有 v 标签工作流已编译 Agent 和 Helper，手动运行不留下载件，本地包仅有 Agent。更新 release-agent.yml 和 scripts/package-agent.sh，main 与手动任务只读构建、验证并上传 14 天 Artifact，标签发布单独保留写权限。每包包含同架构两项程序、限定模板、源码提交、工具链及内外清单。构建使用 git archive 隔离本地文件。
- 更新 README、packaging/agent/README、OPERATIONS。Go 1.26.12 对 c504049 构建两个架构成功，核对 ELF 类型、两个归档及包内摘要、提交号和程序执行位，YAML 解析通过。随后统一包名为 pierops-acceptance 前缀并更新包内说明，提交后重建复核。远端上传另查 Actions。
- 未发布正式版本或部署，交叉编译未覆盖 ARM64 运行。对应提交为本次提交。

### 116 · 2026-12-17 · 受管接口只读观测

- 依据复验中普通 Agent 观测权限不足的记录，在两端 protocol/v2、Agent server、nethelper 和示例配置增加 inspect_managed。复用 network.read 和独立验签、防重放，Helper 必须显式允许 allow_inspection。普通 status 不转发，默认关闭，不提升 Agent 权限。
- 只检查已提交且仍有所有权标记的 UP 接口，固定读取公钥、AllowedIPs 和接口转发设置，尝试读取 nft ip filter FORWARD 的默认策略。仅返回指纹、前缀及状态，不传原始命令输出。超时、超限、缺少所有权或未完成提交时不报告匹配。宿主策略摘要不代表最终包处理结果。
- Go 1.26.12 Agent nethelper、server、protocol/v2 测试和 make protocol-check 通过。新增签名、重放、隔离及解析测试。Linux amd64 集成测试交叉编译通过，撤权前后真实观测断言待远端 Linux 执行。未操作 VPS。对应提交为本次提交。

### 117 · 2026-12-17 · Fabric 成员核对与撤权证据

- Hub internal/fabric、web/fabric、router、platform 与界面测试增加 owner 主动核对。以当前计划和成员为准，派发前后核对版本，拒绝无效和过期采样。成员移除时在隔离表同事务保留公钥指纹；只对当前计划以外的历史命中键显示移除提示，原记录不推断。
- 页面分别展示发布版本、Helper 已提交版本、本机公钥、Peer、AllowedIPs、接口转发及 nft ip filter FORWARD 默认策略。无结果保留未知，切换网络或发出变更请求时丢弃旧结果。补充 FABRIC 与复验指南。
- 初始编排测试库缺少 operation_audits，按真实移除事务要求补建测试表。Go 1.26.12 下 Hub 四包和 Agent 三包 race、vet 通过；fmt-check、protocol-check 和 20 项 UI 通过。隔离 Chrome 模拟页首次在数据就绪前点击，等待加载后核对残留键、版本、本机键与 DROP 提示通过。
- 未连接实机。读数为时间点样本，不能独立证明完整 ACL 或转发通路收敛。远端 netns、完整 CI 和验收包以对应 Actions 为准。对应提交为本次提交。

### 118 · 2026-12-17 · 当前 Fabric 网络批量核对

- 基线 bda43a0。hub/web/platform/fabric.html、fabric.js 和 docs/FABRIC.md 增加 owner 手动发起的全网核对、停止、分类筛选、样本详情与本地脱敏 JSON 导出。沿用逐成员只读接口，不改 Agent、Helper、授权或数据库。
- 每批最多三个并发请求，超时和缺失观测计入未知。版本与权限冲突清批，结束时重读网络元数据复核。导出限定派生字段，不收录原始响应、指纹或成员标识。批次不是同一瞬间的内核快照。
- 按负责人要求暂不测试。只读核对远端基线、工作树、接口字段与工作流触发范围，未运行构建、自动化测试、浏览器或实机验收。独立开发分支保留待验证状态，未合入 main。后续需验证并发、取消和迟到响应、版本变化与脱敏导出。
- 对应提交为本次提交。

### 119 · 2026-12-17 · Fabric 交互式拓扑

- 在 38a12f6 的开发分支上修改 hub/web/platform/fabric.html、fabric.js 与 docs/FABRIC.md。复用现有成员、ACL、单节点及批量采样，未新增依赖、路由或后台查询。
- 星型 Peer 按已保存角色绘制，核心不唯一时不画连线。定向 ACL 围绕选择的成员展示入站和出站规则，支持翻页、成员跳转与样本详情。核对结果只标记被观测节点，保留无证据、未核对与有差异的区别。
- 核对远端开发分支与本地均为 38a12f6，main 仍为 bda43a0。按负责人要求暂不测试，未运行构建、CI、浏览器或实机验收。分页、窄屏、方向切换、缺少核心、采样失效等仍待验证。未修改现网。对应提交为本次提交。

### 120 · 2026-12-19 · Fabric 网络诊断中心

- 在 feature/fabric-batch-inspection 的 24dfb96 基础上更新 hub/web/platform/fabric.html、fabric.js 与 docs/FABRIC.md。按排查顺序汇总 Peer、撤权、配置、转发和观测提示，支持按类别与成员搜索、定位拓扑和查看已有采样。
- 复用 owner 编排页面及原有样本，区分保存配置、总览状态和内核观测。按成员统计有效、未知与未核对，未将默认 DROP 判为实际断路。没有新增网络请求、自动修复、导出字段或权限。
- 只读核对远端分支与字段来源，main 仍为 bda43a0。按负责人要求未运行测试、构建、浏览器或实机验收。筛选、采样覆盖、失效清理和跳转仍待验证。对应提交为本次提交。

### 121 · 2026-12-19 · Fabric 手动快照与跨版本对比

- 从开发分支 387c248 继续。hub/internal/fabric 新增快照表、版本核对、事务审计与每网络 30 份留存。hub/web/fabric 和 router 增加采样引用、保存、列表与详情。引用在同一 Hub 进程限时使用，拒绝混合版本和失效引用。
- hub/web/platform 增加按需加载的历史面板，对比成员、登记指纹、ACL 与实测 Peer、接口指纹、转发状态。重复采样或信息缺失不推断撤权。更新 Makefile 的前端语法检查范围与 docs/FABRIC.md。未改 Agent 或协议。
- 只做源码、路由和提交范围静态复核。按负责人要求未运行测试、构建、浏览器或实机验收。数据库迁移、事务回滚、留存淘汰、权限与引用隔离、对比交互均待验证。未部署，未合入 main。对应提交为本次提交。

### 122 · 2026-12-20 · Fabric 快照告警中心

- 以 feature/fabric-batch-inspection 的 11a1261 为基线。hub/internal/fabric 增加告警和每次分配的观测时间记录，随保存快照在同一事务更新。按类型累计，区分恢复、成员退出和角色变化。关闭记录每网络保留 200 条，旧快照不回填。
- hub/web/fabric、router、platform 增加告警查询、筛选、时间跨度、确认和审计。按最近异常快照限制确认范围，更新 Makefile 和 docs/FABRIC.md。无新增 Agent 请求或网络写操作。
- 只读核对远端开发分支 11a1261 与 main bda43a0，静态复核字段、路由、权限路径及变更范围。按负责人要求暂不测试，未构建、未做浏览器或实机验收。迁移、事务回滚、重复与倒序采样、重新加入、并发确认和跨网络隔离待验证。未部署，未合入 main。对应提交为本次提交。

### 123 · 2026-12-20 · Fabric 当前页面定时巡检

- 从 feature/fabric-batch-inspection 的 2c05203 继续。在 hub/web/platform 增加 fabric-patrol.js 和巡检面板，衔接 fabric.js 批量采样、fabric-history.js 保存与告警更新。调整嵌入脚本、Makefile 和 docs/FABRIC.md。
- 采用前台 owner 会话，默认不执行，限定轮数与间隔。只提交同批有效引用，结果不明不重试。页面隐藏或切换网络停止。未增加后台授权主体、持久计划或跨标签页互斥。执行列表仅在当前页面保留，成功快照进入既有留存周期。
- 只读核对远端开发分支 2c05203、main bda43a0，静态检查采样授权链、停止路径、快照引用和脚本嵌入顺序。按负责人要求未运行测试、构建、浏览器或实机验收。计时、后台切换、权限失效、部分采样和保存超时仍待验证。未部署或合并 main。对应提交为本次提交。

### 124 · 2026-12-20 · Hub 后台巡检计划与独立读取授权

- 从 feature/fabric-batch-inspection 的 80c8f28 继续。hub/internal/fabric 新增计划和执行记录表、带版本条件的启停与领取、过期关闭、快照和告警事务联动。hub/internal/server 接入后台循环和停止清理，hub/web/fabric、router、platform 提供 owner 管理入口和最近 30 轮历史。补充 docs/FABRIC.md。
- hub/pkg/rpc、internal/access 和 web/agent 增加受限巡检身份，仅接受绑定节点与接口的 inspect_managed，逐次核对授权。默认没有计划，不复用内部管理员身份，不保存登录信息。单进程串行执行，单轮 3 分钟，等待逾期超过一小时停止，计划最多 12 轮。关页面不撤销后台授权。
- 静态核对远端开发分支 80c8f28 与 main bda43a0、启动入口、签名和队列授权、事务与文件范围。已添加授权范围、重复领取、停用、降权、版本变化和快照提交回归用例。按负责人要求未运行测试、构建、浏览器或实机验收，迁移、并发撤销、重启、2FA 和超时仍待验证。未部署、未合入 main。对应提交为本次提交。

### 125 · 2026-12-20 · Fabric 告警通知与发送记录

- 在开发分支 43f1492 上更新 hub/internal/fabric、server、web/fabric、router、platform、utils/messageSender/webhook 和 Dockerfile.hub。新增按网络授权、快照事务内汇总排队、独立投递和发送历史，内置 Webhook 仍需显式编入，按渠道调用传递取消信号。用法见 docs/FABRIC.md。
- 默认关闭，不自动补发，不把渠道关闭的空操作当成功。仅统计新开和恢复，绑定渠道 ID，接收地址沿用当前渠道配置。已领取的请求不能保证撤回。
- 只读核对远端开发分支 43f1492、main bda43a0 与渠道注册、权限、事务和提交范围，补写默认关闭、去重、恢复、渠道变化、中断及取消回归用例。按要求未测试、构建、发送通知、部署或合入 main。实际渠道送达、前端交互及并发停用待验证。对应提交为本次提交。

### 126 · 2026-12-20 · Fabric 跨网络运维总览

- 基于 45868b7 增加 internal/fabric 的分组查询和跨网络隔离用例，更新 web/fabric、router、platform、Makefile 与 docs/FABRIC.md。通过管理权限入口按需读取 Hub 数据，跳过纯配置快照，不取快照正文。
- 前端按待确认数排序，可筛选覆盖、巡检与通知问题，支持跳转。只展示留存数据，不能推断实时健康状态。静态复核查询字段、权限路径、切网及脚本嵌入。按要求未运行用例、构建、浏览器或实机验收；查询兼容性、窄屏交互和跨网络跳转待验证。未部署或合入 main。对应提交为本次提交。

### 127 · 2026-12-20 · 全网络脱敏交接摘要

- 从 829f47e 新增 internal/fabric/handoff.go 及字段隔离用例，接入 web/fabric、router 和 platform 的下载入口，更新 docs/FABRIC.md。导出重新读取全部网络，使用专用字段清单和有限结果枚举，排除原始标识和错误文本；需先写入生成审计。
- 静态复核路由权限、JSON 字段及覆盖分类。按要求未执行测试、构建、下载或实机验收，浏览器下载与审计失败路径待验证。时间和规模仍可能关联环境。未部署或合并 main。对应提交为本次提交。

### 128 · 2026-12-20 · Fabric 管理权限和证据验收准备

- 在 a800b81 上补充 web/router、web/fabric、internal/fabric 回归用例，覆盖管理边界、跨来源请求、启用二次验证、引用范围、确认冲突、过期观测及留存。更新 docs/ROADMAP.md，新增 docs/acceptance/FABRIC-MONITORING.md 的 14 组验证和清理步骤。
- 静态比对现有角色请求夹具、路由及事务条件。未运行任何测试或实机操作，指南所有项目均未执行。保留此前五节点结论，未合入 main。对应提交为本次提交。

### 129 · 2026-12-20 · 数据恢复时暂停 Fabric 后台执行

- 基于 3da3814 修改 internal/fabric、web/fabric、platform 和 compose.yaml。提供进程级 PIEROPS_FABRIC_PAUSED 开关，暂停时跳过后台任务、阻止新授权与通知排队，保留读取和撤销。页面与交接摘要显示暂停状态。Compose 同步提供可选的内置渠道构建参数。
- 更新 docs/FABRIC.md 和验收指南 M15，新增暂停、取消及恢复用例。仅静态核对配置传递、分支和文件范围。按要求未测试、构建、重启或接触现网。多实例需逐台配置；手动和页面操作不受此开关控制。对应提交为本次提交。

### 130 · 2026-12-20 · 交接摘要离线复核

- 从 13ca133 增加 scripts/fabric-handoff.py 与离线回归用例，接入 Makefile 和验收指南。限定字段、数值、状态枚举、重复键和文件大小，先检查整份输入再输出中文 Markdown。兼容暂停状态引入前的 v1 报告。
- 静态比对 Go 交接结构和 Python 字段。按要求未运行工具、测试或构建。没有读取实际报告；输入真实性、实际导出联调与验收结论仍待复核。未部署或合入 main。对应提交为本次提交。

### 131 · 2026-12-20 · Fabric 前端完整脚本回归夹具

- 以 67097a0 为基线，更新 scripts/test-fabric-lifecycle.mjs。原夹具只读取 fabric.js，现按 Hub 内嵌脚本表达式解析顺序并校对脚本清单。保留已有断言，增加恢复暂停、通知授权、迟到响应、跨网络覆盖、页面隐藏、快照缺测与巡检授权用例。
- 静态核对页面 ID、脚本声明与接口字段。按要求未运行测试、构建或浏览器。虚拟页面仅覆盖事件与数据逻辑，不能替代真实浏览器验证。未部署或合并 main。对应提交为本次提交。

### 132 · 2026-12-20 · Fabric 通知绑定渠道配置版本

- 以 078b1f4 为基线，在 hub/database 的渠道保存流程生成随机版本。web/fabric 与 platform 启用通知时核对所见版本，后台领取时比对绑定，utils/messageSender 在同一次配置读取中完成版本核对并使用该份配置。普通 Hub 通知仍使用最新配置。
- 旧渠道没有版本时需先保存，旧网络授权需停用后重授。更新 docs/FABRIC.md、验收 M12 和渠道及页面用例。已静态核对迁移入口、权限路径和发送调用，未执行测试、构建、外发或部署。直接改数据库和已在途的请求不属于版本保护范围。对应提交为本次提交。

### 133 · 2026-12-20 · 保留通知投递结果的不确定性

- 在 e3eaa54 上更新 utils/messageSender、web/fabric、internal/fabric 和 docs/FABRIC.md。渠道返回成功、配置变化、取消或超时、明确调用失败分别记录。内置 Webhook 传输失败返回固定提示，非 2xx 不再读取并回显接收方正文。保留已结束项不可覆盖与不自动重发的约束。
- 静态核对所有 FinishNotice 调用、状态枚举和错误路径，新增分类用例。未运行测试、构建、外发或部署，实际网络中断与插件行为仍待隔离验收。对应提交为本次提交。

### 134 · 2026-12-20 · 巡检恢复与逾期领取

- 基于 de85305 调整 hub/internal/fabric/patrol.go 与 hub/web/fabric/patrol.go。等待达到一小时的任务在领取事务内记为 expired 并关闭，不再交给执行器。保留执行前检查，已领取后超时仍按 interrupted 关闭。
- 补充 patrol_test.go 的模拟重建 Store、重复领取和旧授权检查，更新 docs/FABRIC.md。已静态核对领取、状态提交、记录清理及返回路径。按要求未运行测试、构建、部署或 CI，真实进程重启仍待 M10 验证。对应提交为本次提交。

### 135 · 2026-12-20 · 最终审计失败的回滚覆盖

- 从 aae2488 在 internal/fabric 和 web/router 增加隔离故障用例，分别拒绝巡检快照最终审计和交接导出审计。覆盖留存淘汰、告警、采样时间、通知排队、巡检状态和导出失败响应，补充验收指南 M10、M14 对应关系。
- 静态比对现有 SQLite 夹具、审计表和处理顺序。仅编写用例，未执行触发器、测试、构建、CI、部署或外发。运行结果仍待隔离验收。对应提交为本次提交。

### 136 · 2026-12-20 · 补齐采样过期、巡检二次验证和通知降权用例

- 基于 1f90c2e，在 web/fabric、web/router、internal/fabric 补充过期与有效引用混合、测试 owner 动态码授权及停用、排队后角色变化用例，标注验收指南 M03、M08、M12 对应关系。
- 静态核对采样时间、身份中间件、验证入口与通知领取条件。未运行测试、构建、CI、实机操作或外发，未合入 main。用例仅为待执行材料，不能代替现场结论。对应提交为本次提交。

### 137 · 2026-12-20 · 后台授权与重入告警回归

- 基于 54803c6，补充 hub/web/router/fabric_monitoring_test.go 中有效 API Key 单独或混合 owner 会话的启停拒绝用例，以及 hub/internal/fabric/alerts_test.go 中同 UUID 退出再加入、两次采样间没有空窗快照的告警与通知用例。更新验收 M04、M08。
- 静态核对认证优先级、会话限制、分配标识和告警关闭条件。按要求未运行用例、构建、CI、部署或外发。实际结果待隔离验收。对应提交为本次提交。

### 138 · 2026-12-20 · Fabric 通知配置只读查询

- 基于 72bef61，修正 web/fabric/notices.go 原先分两次带默认值读取全局设置的行为。GetAs 在读取失败时可能回写默认值。现在通过一次 GetMany 查询开关和渠道，两个默认值均为 nil，缺失或类型不符时禁用这次投递，不改变全局设置。
- 在 web/router/fabric_monitoring_test.go 增加无全局设置、仅有开启标志时的状态查询用例。静态比对 internal/config 的读取和默认值写入分支，未运行测试、构建、CI、部署或发送通知。旧库中非布尔开关需按标准格式保存后方可生效。对应提交为本次提交。

### 139 · 2026-12-20 · 恢复期间的巡检待关闭状态

- 基于 9df0dea，internal/fabric 与 web/fabric 按 Hub 查询时间区分执行期限已到与等待满一小时。web/platform 总览筛选和计划详情显示待关闭原因，scripts/fabric-handoff.py 保留 v1 原始结果语义。补充 Store 恢复、页面筛选与暂停详情回归用例，更新 FABRIC.md 和 M10、M15。
- 静态核对调度时间边界、查询字段和页面读取路径，检查 Go 格式和差异空白。未运行测试、构建、CI、部署或通知，进程重启与浏览器验收仍暂停。对应提交为本次提交。

### 140 · 2026-12-20 · 暂停恢复时的通知记录

- 基于 5f3d9fc，internal/fabric/notices.go 在查询时按领取事务相同的时间阈值计算待关闭原因，不写入数据库。web/platform/fabric-alerts.js 区分超时未确认和排队逾期。补充 Store 与页面回归用例、FABRIC.md 和验收 M12、M15。
- 静态核对时间字段、严格超过阈值的比较、数据库忽略标记与页面字段，检查 Go 格式和差异空白。未运行测试、构建、CI、部署或发送通知。实际恢复和接收端验证仍暂停。对应提交为本次提交。

### 141 · 2026-12-20 · Fabric 可观测性第一轮隔离验收计划

- 固定代码基线 12bd8a5，新增 docs/acceptance/FABRIC-MONITORING-R1.md 并从 FABRIC-MONITORING.md 链接。按 M01–M15 安排权限、采样、浏览器、通知与暂停恢复验收，区分模拟故障、真实重启和隔离接收证据，附停止条件、清理步骤及报告模板。
- 已核对本地与远端分支、Makefile、Dockerfile.hub、巡检及通知的时间边界、拒绝码与文档链接。仅静态核对，未运行测试、构建、CI、部署或发送通知。所有验收项仍未执行。对应提交为本次提交。

### 142 · 2026-12-20 · R1.1 验收环境与失败诊断

- 基于 fd04608 的 R1 报告，agent/internal/nethelper 测试按唯一允许 UID 选择不同的模拟 UID，保留已消费票据与 unauthorized 断言。agent/server 的 Unix 命令测试预检账号数据库的主目录，缺失时明确失败，不以临时目录替换执行策略。hub/internal/provisioninge2e 记录三次构建耗时及总预算、上下文状态，不扩大超时或跳过范围。
- 静态核对 uidAllowed、PrepareCommand、测试账号初始化与超时上下文，Go 格式和差异空白检查通过。未运行测试、构建、CI、部署或通知。需以普通账号和 UID 65534 分别复验适用用例。对应提交为本次提交。

### 143 · 2026-12-20 · R1.1 巡检对照回归

- 基于 7140146，scripts/test-fabric-lifecycle.mjs 为 M07 增加有效 Peer 与逐轮采样引用，首轮保存后对比持续可见与隐藏再返回，仅接管五分钟计时器。hub/internal/fabric/patrol_test.go 为 M09 检查下一轮时间和提前领取拒绝，保留原断言。
- 静态核对采样校验、快照引用、visibilitychange、finishPatrol 的秒级时间和领取条件，Go 格式与差异空白检查通过。用例未执行，真实页面与自然等待另交 Muse。未构建、运行 CI、部署或发送通知。对应提交为本次提交。

### 144 · 2026-12-20 · R1.1 Muse 复验交接

- 新增 docs/acceptance/FABRIC-MONITORING-R1.1.md，更新 FABRIC-MONITORING.md 入口，保留 fd04608 原报告。被验提交 c53cc62，列出 UID 对照、双模块 make test-race、有效采样准入、M07 可见性对照、M09 自然两轮与清理证据。
- 静态核对测试名称、Makefile、接口字段、调度基准和文档路径。对照 12bd8a5，差异限于测试及文档。检查与 origin/main 的差异空白，未作合并。未运行测试、构建、CI、部署或发送通知。全部复验结果待 Muse 回传。对应提交为本次提交。

### 145 · 2026-12-21 · R1.1 隔离验收清理规范

- 同步 879a7ee、a14f819 两份报告。补轮披露首轮两台机器的策略规则和 nftables 表残留。新增 docs/acceptance/FABRIC-CLEANUP.md，更新 docs/OPERATIONS.md，要求逐机保留前后差异、核实所有权和监督进程，记录临时凭据副本实际失效。将 umask 对照限制在验收进程。
- 静态核对报告与运维文档，保留两轮原始结论，不追认未核实资源。仅更新文档，未登录服务器、执行清理、测试、构建、CI、部署或通知。对应提交为本次提交。

### 146 · 2026-12-21 · R1.1 验收归档与合并前代码审查

- 对照 bda43a0 至 a14f819 的分支差异及两份报告，新增 docs/acceptance/FABRIC-MONITORING-R1.1-REVIEW.md 和独立 C2 补证单。更新 ROADMAP、FABRIC 与验收指南。记录单成员可启用但无法采样、离线时间截断两项审查意见，不改变被验代码。
- 核对 c53cc62 至 a14f819 仅文档变化、调度时间、Makefile 范围、文档链接和差异空白。C2 请求数与中转副本失效待补。未取得受限日志，未运行测试、构建、CI、部署、通知或合并 main。对应提交为本次提交。

### 147 · 2026-12-21 · CR-01 巡检准入与星型计划一致

- 基于 ce50ad5，Hub internal/fabric 在启用事务内复核星型计划，web/fabric 区分未就绪 422 和旧版本 409。web/platform 限制少于两个成员的启动入口，首轮只读预览并丢弃已停止计划的迟到结果。撤销路径独立于就绪校验。同步 docs/FABRIC.md。
- 将共享测试夹具改成双成员有效星型，保持成员指纹与模拟观测一致。补充 Store、路由与 scripts/test-fabric-lifecycle.mjs 回归，覆盖无效拓扑、有效授权、旧计划停用、跨网络与隐藏后迟到预览。静态核对事务、权限、前端请求及差异空白，Go 格式检查通过。未运行测试、构建、CI、部署或通知，需定向复验。Muse 的 C2 补证仍对应原基线。对应提交为本次提交。

### 148 · 2026-12-21 · CR-02 离线交接时限保留纳秒

- 基于 8eb034d，scripts/fabric-handoff.py 将已验证的 UTC 整秒与小数部分分别换算为整数纳秒，按严格大于判断超时，保留原始读取时间。scripts/test-fabric-handoff.py 补充恰好到期、正负一纳秒、同秒倒序、跨年及非法输入。同步路线图、验收指南和收尾审查中的复验范围。
- 静态核对 UTC 解析、整数单位、输出和差异空白。未运行测试、构建、CI、部署或通知，不合并 main。两项修复均待定向复验，C2 仍待原始记录。对应提交为本次提交。

### 149 · 2026-12-28 · 核心功能生产试运行评估与 C2 归档

- 同步 5e600bf。更新 docs/acceptance/FABRIC-MONITORING-R1.1-REVIEW.md 的旧基线证据，新增 docs/acceptance/CORE-PILOT.md 和 ROADMAP 入口。按低风险节点分批试跑，区分准入与阶段通过。前端交接后置，暂不改 UI。
- 静态核对分支差异、既有五节点和 C2 报告、Hub 路由、构建入口与续期说明。main 新增工具配置，未合并。未运行测试、构建、CI、部署、通知或访问服务器。两项修复、凭据失效和恢复演练仍待验证。对应提交为本次提交。

### 150 · 2026-12-28 · 减少候选版本公开检查的重复读取

- 基于 320107c，针对 R1 逐文件启动 Git 的超时记录，scripts/check-public.py 使用常驻 cat-file 批量读取器，按对象缓存内容检查结果，保留各提交、各路径及工作树检查。Makefile 接入 scripts/test-check-public.py，更新 CORE-PILOT.md。
- 静态核对路径更名、重复对象、二进制长度、缺失对象、异常退出及原有匹配规则，差异空白检查通过。未运行测试、全历史扫描、构建、CI 或部署，耗时改善待同一检出对照。对应提交为本次提交。

### 151 · 2026-12-28 · 为首次生产试运行固定 Hub 候选来源

- 基于 d8d48d1，在 Makefile 增加独立 hub-candidate 目标。scripts/package-hub.py 使用已提交的构建输入，核对本地镜像 ID、提交、通知构建选项、用户及架构，允许额外核对 Linux Agent 包清单。仅本地构建与比对，不改 Compose 默认镜像。新增 scripts/test-package-hub.py 和 OPERATIONS、CORE-PILOT 说明。
- 静态核对 Dockerfile.hub 输入、既有 Agent 清单字段及差异空白。未运行用例、构建、CI、部署或通知。本地 Docker 对实际镜像 ID 的处理、跨机核验和试跑仍需验证。对应提交为本次提交。

### 152 · 2026-12-28 · 恢复本地验证并修复 Hub JavaScript 运行时的 macOS 兼容问题

- 7f38228 隔离副本在 Darwin arm64 执行 make test，Hub 的 TestNodeOSAndProcessMetrics 和 TestRequireLoadsAndCachesCommonJSModule 失败，Make 未继续执行 Agent。前者缺少 Darwin 指标，后者因临时目录别名与已解析的 BaseDir 不同而拒绝合法模块。
- hub/pkg/jsruntime 在 Darwin + cgo 下以 Mach、sysctl 和 getrusage 读取指标，区分当前 RSS 字节与峰值 KiB。无 cgo 时沿用原有不支持行为。CommonJS 只将配置目录的原始路径映射到同一已解析根，保留受限加载器。新增别名与相对路径共享缓存、拒绝外部模块和越界符号链接的回归。
- Go 1.26.12 隔离副本 go test -count=1 ./pkg/jsruntime/... 通过，未放宽原断言。双模块复跑和候选重建另记，不代表 Linux 实机验收。对应提交为本次提交。

### 153 · 2026-12-28 · 修复异步控制台回归中的数据竞争

- 0877e8b 的 make test-race 通过，但另跑 go test -race -count=1 ./pkg/jsruntime 发现 TestHTTPClientRequestErrorWithoutListenerStillCloses 读取 bytes.Buffer 与事件循环写入并发。问题位于测试采集器。hub/pkg/jsruntime/node_test.go 改用互斥快照和写入通知，在有界等待内检查原错误文本。相邻退出码用例在读取前先关闭事件循环。Makefile 将该包纳入常规竞态检查。
- Go 1.26.12 Darwin arm64 两个定向用例带 -race 连续运行 20 次通过，扩展后 make test-race 双模块通过。未改运行代码或削弱断言，保留 0877e8b 为产物基线。Linux 进程专项另记。对应提交为本次提交。

### 154 · 2026-12-28 · 固定本地候选证据与实机边界

- 新增 docs/acceptance/2026-12-28-CORE-LOCAL.md，更新 CORE-PILOT 与 FABRIC-MONITORING-R1.1-REVIEW。0877e8b 双模块测试、原竞态范围、vet、格式、协议、界面、公开内容检查、Go 漏洞扫描、真实前端本机构建、Linux 双架构 Agent 包及 arm64 Hub 镜像构建均通过。125566d 的扩展竞态范围另行通过。
- 本地 Linux 进程测试两次节奏超限，观察到客机时钟反复跳变，隔离重复校时后按原断言通过。记录环境、实测值与未覆盖项。临时虚拟机和数据盘已移除，产物只在本地忽略目录保存。未触发 CI、部署、外发通知或合并 main。对应提交为本次提交。

### 155 · 2026-12-28 · RC1 终端录制故障处理

- 以 7622736 开始核心链路审查。hub/internal/audit 与 web/api/terminal 原先忽略录制启动、事件写入及同步失败。现启动失败关闭当前连接对，输出或缩放写入失败停止转发，文件错误不再登记 completed，元数据丢失向上报错。沿用原有输出限额及截断标志，不新增键盘输入采集。数据库本身失效时错误审计仍可能无法落库。
- 新增回环 WebSocket 启动失败、输出/缩放失败、同步失败及元数据缺失回归，将终端包纳入 Makefile 竞态范围。独立副本 Go 1.26.12 在 hub 执行 go test -count=1 -race ./internal/audit ./web/api/terminal ./web/connection 通过。实机回放、满盘告警及恢复待验。对应提交为本次提交。

### 156 · 2026-12-28 · RC1 文件、Docker 与 Fabric 转发结果审计

- hub/web/agent 新增共用 Relay，接入 filemanager、docker、fabric。补文件操作结果审计，避免将 Docker 参数和 Agent 原始错误写入结果审计，移除旧文件操作日志中的路径。保留原授权、签名和派发前复核，在派发前检查请求取消，结果未知与明确否定分开处理。更新 ACCESS.md。
- 新增八组模拟节点回归，覆盖签名校验、成功、两类否定、无效响应、派发前后取消、超时、撤权及迟到结果。Go 1.26.12 定向 -race -count=2 和 agent、docker、filemanager、fabric、rpc/jsonrpc、router 六包竞态测试通过。结果审计写入失败只能记录固定错误，已派发的动作不保证可撤销。对应提交为本次提交。

### 157 · 2026-12-28 · RC1 运维工作台请求与当前选择一致

- hub/web/platform/ops.js、docker.js 处理切换节点、目录、容器或重新加载后迟到的响应。清理旧输入和确认信息，文件读取不携带 OTP，写入发送时清空验证码，阻止同一操作在等待中重复提交。只有执行授权而无结果读取授权时显示任务号。Docker 写入核对响应目标、动作和状态。沿用现有页面和接口。
- scripts/test-ops.mjs 新增六项模拟交互并纳入 Makefile。make ui-check 通过（Python 6 项、Node 42 项）。仅验证页面逻辑，实际浏览器、网关和容器状态仍需同版复验。忽略迟到响应不会取消已派发操作。对应提交为本次提交。

### 158 · 2026-12-28 · RC1 命令任务与回执一致性

- hub/internal/access 对重复节点在批量授权前拒绝，hub/database/tasks 同事务建立任务和待处理结果。只更新未完成结果，内容及退出码相同的重复回执可确认但不覆盖时间，冲突或历史多行歧义时回滚。没有批改历史数据。数据库事务无法保证跨机执行或断线结果必达。
- 新增重复目标、结果插入失败回滚、相同及冲突回执、重复历史行和混合完成状态用例。Go 1.26.12 在隔离副本运行 tasks、access、api/client 和 rpc/jsonrpc 的竞态测试通过；补充混合状态后再次逐文件核对副本，复跑 tasks 竞态与 tasks、access 的 vet 通过。对应提交为本次提交。

### 159 · 2026-12-28 · RC1 消除两项异步回归的计时干扰

- 暂停后确认开发分支仍为 929e07d，之前的临时副本已失效，重新独立检出。并行构建期间 make test 出现 Agent HTTPS 回环拨号超时，make test-race 暴露子进程和 fetch 取消用例时序问题。未修改运行代码、传输超时、功能断言或跳过条件。
- hub/pkg/jsruntime/node_test.go 只在测试辅助子进程取消竞态检测器退出后的额外等待。webapi_test.go 用本地服务收到请求的信号代替固定 10 毫秒延时。Go 1.26.12 下两项带 -race 各执行 10 次通过；未改动的 Agent TestVerifiedTransportForHTTPAndWSS 带 -race 重跑 5 次通过，首次拨号超时原因未单独证明。完整重跑另记。对应提交为本次提交。

### 160 · 2026-12-28 · RC1 审查收尾及 Muse 实机任务书

- 新增 docs/acceptance/RC1-REVIEW.md 与 RC1-MUSE.md，更新 ROADMAP、CORE-PILOT 和 OPERATIONS。固定 929e07d 构建基线，记录 e45d0b3 测试补丁。纠正旧回滚说明中只依赖主卷和票据密钥的假设。任务书按 R0–R9 划分版本、接入、运维、撤权、恢复、浏览器与清理证据。
- 首轮失败见 159。复测 make test（Hub 56 包、Agent 16 包）、test-race（46 包）、vet、fmt-check、protocol-check、ui-check（42+6）均退出 0。运行基线 make vuln、check-public、make all、真实主题六包复测及 make agent-linux 通过。两套 Agent 归档和包内摘要已核对，产物仅存本地忽略目录。审查报告和任务书的本地链接逐项核对。
- 未执行同版 Hub 镜像构建、Linux 正式进程与三节点 netns 专项、实机、真实浏览器、外发、远端 CI、部署或合并 main。当前仅进入隔离验收准备，不得按生产已通过交接。对应提交为本次提交。

### 161 · 2026-12-28 · RC1 同版 Linux 补验，转入实机待验

- 开发分支与远端起点 0ca7f7d。独立检出 929e07d，补充 docs/acceptance/RC1-REVIEW.md 和 RC1-MUSE.md，未变更运行代码。使用临时 Linux arm64 虚拟机。宿主默认 Go 缓存访问受限，改用独立缓存；客机 DNS 缺失按 DHCP 补齐，Docker 初始化中断后待就绪重试。
- make hub-candidate 通过，通知关闭，核对两套 Agent 清单和包内摘要通过，通知选项不符按预期拒绝。已导出本地镜像。直接比较配置与镜像 ID 失败，确认本机 ID 指向 OCI 索引，按索引复核 arm64 清单、配置及五层摘要通过。归档摘要见审查报告，产物不入库。
- Go 1.26.12 下三节点 netns 受挂载、只读 sysctl 限制两次未通过，仅调整一次性断网容器权限后原用例 PASS（21.38 秒）。另用非 root 断网容器执行正式进程 -race 用例 PASS（221.02 秒），六阶段共 24 次上报。已清理本次虚拟机和数据盘。
- 本地结果不替代目标架构镜像启动、实机身份和日常运维、C2 浏览器证据、撤权及备份恢复。未部署、外发、触发 CI 或合并。等待负责人指定隔离环境及窗口。对应提交为本次提交。

### 162 · 2026-12-28 · RC1 分支核对与本地主线同步

- GitHub 默认分支为 main，本地与远端均仅 main 和 feature/fabric-batch-inspection，无开放 PR、额外工作树或失效远端跟踪引用。整理前 main 独有 cb1a6b2，开发分支截至 f870df0 独有 48 个提交。两边均有未合入内容，保留原名及历史。
- 验证祖先关系后只快进未检出的本地 main 至 origin/main，复核两分支跟踪状态，远端清理预演无输出。保留工作区修改及两份 stash。更新 docs/ROADMAP.md 的分支和验收入口，未删除或合并分支，未更换验收基线。仅文档和引用整理，未运行产品测试。对应提交为本次提交。

### 163 · 2026-12-28 · 重写 RC1 项目首页与接入指引

- 重写 README.md，按当前能力、架构、安全边界、Docker 体验、节点注册、验收证据和开发文档组织。保留长期愿景与上游分发说明，明确开发分支、929e07d 实机基线和旧标签的区别。前端截图待重写验收后补入。
- 对照 Hub 路由、节点列表过滤、Docker handler 与 Grantable 修订 docs/ACCESS.md 的旧权限表。Docker 页面通过 node.read 列出节点，通过 docker.read 查询容器。默认 Compose 未配置机器入口，体验示例显式暂停 Fabric 后台巡检。
- Marked 解析出三张表，Mermaid 11 解析架构图成功。首次检查没有解码中文锚点，修正校验方式后 34 处仓库链接和页内锚点通过，四段 Shell 示例通过 sh -n。Compose config 核对回环映射、通知关闭与巡检暂停通过。未运行安装示例、产品测试或部署，未验证 GitHub 最终页面展示，未合并 main。对应提交为本次提交。

### 164 · 2026-12-29 · RC1.1 修复双因素网页登录并移除网关 Basic Auth

- 对照 main 的 c7e7e9f 验收发现，在 4ce7029 开发分支上修复。原三个表单依赖后端不返回的英文提示才显示动态码。scripts/brand-frontend.mjs 与 frontend-login.mjs 在构建时适配固定上游的管理页、首页弹窗、受限弹窗和五种语言。显示可选动态码，保留前导零，提交结束清空，不跟随登录重定向。保留统一 401、限流、会话和敏感操作二次验证。未改变服务端认证协议。
- deploy/gateway 移除 Basic 及其账号变量，继续使用 HTTPS，默认绑定从所有地址改为 127.0.0.1，向下行 Cookie 添加 Secure。可信代理须显式配置。更新 README、docs/ACCESS.md 和网关迁移说明。旧公网绑定、临时 HTTP 代理和既有会话需另行核对。
- 固定上游 0321789bc1989e53df729dfc98bed2a2800c39c6 临时检出。空离线缓存缺包，按锁文件 npm ci 后 make frontend 通过，重复执行适配器输出一致。新 scripts/test-login-browser.mjs 初版缺 CSS 输出和 Theme 上下文，修正测试装配后 Chrome 真实组件配模拟接口三入口各普通和双因素两组均通过，含拒绝、清空和前导零。make ui-check 42 项 Node 和 6 项 Python 通过。
- 新增 hub/web/api/public 登录回归，使用临时生成的 TOTP 验证统一拒绝、失败无 Cookie 和成功发放安全会话。真实主题下 Go 1.26.12 对 web/api/public、web/router、internal/server 和 utils 的 -race -count=1 全通过。Compose 解析确认无 Hub 发布端口、无门禁变量、网关回环绑定。Caddy 2.11.9 原配置 validate 通过；临时回环端口、一次性证书和模拟 Hub 下 200/401 均无 Basic 挑战，Cookie 含 Secure 与 HttpOnly。
- 原 929e07d 验收结论保持。未连接 VPS、部署、合并 main 或修改现场代理。新版本仍需经实际 HTTPS 网关完成登录、退出、旧会话失效和巡检复验。对应提交为本次提交。

### 165 · 2026-12-29 · RC1.1 身份中心区分 Fence 与撤销水位

- 针对 c7e7e9f 的 R8 发现，hub/internal/pki 提取签发已有的水位检查。machine.ListNodes 对每页额外核对一次外部账本，保留节点认证模式并分别报告 Fence 和水位，integrity_ok 取两者交集。更新身份中心、docs/MTLS.md。两项一致不保证证书可用。
- enrollment 在普通及迁移 Grant 共用事务中先检查水位，异常时不落待兑换记录、不改迁移状态，继续保留签发时复核。注册接口对账本故障只返回固定 503，迁移沿用 409。未自动修复或重置账本。
- 独立副本 Go 1.26.12 运行 -race -count=1，internal/pki、machine、enrollment 及 web/enrollment 通过，web/platform 编译通过无 Go 测试。覆盖双向水位回退、账本缺失、模式正常但证书不可用、两类 Grant 拒绝。身份中心 Node 回归 13 项通过。未执行现场恢复或部署，原验收基线保持。对应提交为本次提交。

### 166 · 2026-12-29 · RC1.1 文件越界拒绝与下载错误脱敏

- 针对 c7e7e9f 的 R4 发现，hub/web/filemanager 对 Agent v2 两种固定路径策略回执精确分类，拒绝时 HTTP 403 且不重试，文件 RPC 返回通用 PermissionDenied。保留 413 分块调整、旧 Agent 不支持及超时分类。未改传输协议、文件根或 Agent 执行逻辑。
- 下载失败日志去除文件路径与原始错误，传输错误响应及 Gin 错误列表使用固定描述，已提交响应中断时不追加 JSON。更新 docs/ACCESS.md，增加 Agent 根外 stat、Hub 误匹配、脱敏、重试与 RPC 回归。
- 独立副本 Go 1.26.12 下 -race -count=1，Hub web/filemanager、web/rpc/jsonrpc、web/router 及 Agent internal/localpolicy、server 五包通过。尚需在新版真实节点复核下载、预览和审计，未部署。对应提交为本次提交。

### 167 · 2026-12-29 · RC1.1 执行用户预检与终端身份提示

- 对照 R3 现场记录，旧 MOTD 中 root 指服务账号，终端按主目录子串选择 Shell 还可能误选共用目录的另一账号。agent/internal/localpolicy、cmd、terminal 在启动和运行时检查主目录，Linux 交互终端精确核对本地用户记录和 Shell，禁用或不可用时拒绝。命令执行沿用非 root 凭据和环境过滤。Linux MOTD 区分服务身份与执行账户。更新 docs/AGENT-POLICY.md。
- Go 1.26.12 本机 cmd、internal/localpolicy、terminal、server 四包竞态通过。独立临时 Linux arm64 虚拟机非 root 执行前三包测试程序，23 项通过，无跳过，含共享主目录、失效 Shell、MOTD 提示与恢复。未改真实账户或服务。仅目录服务提供的 Linux 账号不满足交互终端新前提，实机还需验证服务沙箱和身份切换。对应提交为本次提交。

### 168 · 2026-12-29 · RC1.1 网络助手调用方 UID 只读预检

- 针对验收中 keygen 被拒的配置问题，agent/cmd/net-helper 增加 --check-agent-uid，解析本机配置后直接返回，先于管理器、状态恢复和 Socket 初始化。与 agent/internal/nethelper 共用 UID 判定，保留 SO_PEERCRED、票据和防重放。未显式列出 UID 时对非 root 预检提示无法推断助手运行身份。packaging/agent/README.md 说明示例 [0] 与普通 Agent 账户的区别。
- 新增子进程检查允许、拒绝、空参数、负数和无效 UID，检查未创建状态或 Socket。Go 1.26.12 下 cmd/net-helper、internal/nethelper、server 竞态通过；临时 Linux arm64 非 root 执行前两包 11 项通过，含 Unix 凭据和重放测试。检查不证明真实目录与 Socket 可达，未改系统权限、网络或现网。对应提交为本次提交。

### 169 · 2026-12-29 · RC1.1 同版构建、Linux 复核与 Muse 交接

- 固定运行源码 dcccca4，含登录修复 8edaba2 及 165–168。新增 docs/acceptance/RC1.1-MUSE.md，更新 README、ROADMAP 和 CORE-PILOT。分开记录旧版自然续期、临时 HTTP 入口回收、C2 代理计数、同点备份与新候选的 A–H 复验。旧版证据保留在 main 的 c7e7e9f。
- 独立检出 Go 1.26.12 的 make test、test-race、vet、fmt-check、protocol-check、ui-check、vuln 通过。make agent-linux 双架构包内外校验通过。2 CPU、2 GiB 临时机 make hub-candidate 因前端堆耗尽失败，改用 4 CPU、6 GiB 同版重建成功。仅产出 arm64 Hub，离线镜像、双端清单和通知开关负对照通过，未运行交付镜像。产物在本地忽略目录，摘要见任务书。
- 隔离 Linux arm64 的三节点 netns（22.58 秒）和非 root 正式进程竞态联合测试（219.61 秒）均通过。实收上报验证签名配置、重启恢复和过期回退，临时身份续期不替代现场观察。已清理本轮临时机。未部署、外发、合并或修改旧现场，真实浏览器和分域恢复等仍待复验。对应提交为本次提交。

### 170 · 2026-12-31 · Clarity 与 RC1.1 后端能力对照

- 新增 docs/CLARITY-BACKEND-REVIEW.md，在 docs/ROADMAP.md 增加入口。固定 main 的 94136b3 设计与开发分支 150ecfe 实现，对照 19 页原型及四个流程，核查 REST、RPC、WS、Hub 权限、Agent 操作和构建路径。未改运行代码。
- 优先安排登录响应与终端凭据传递、公开数据过滤及专项授权范围。多来源统计复用已有指标查询。区分现有接口、建议变更和延期能力，列出四轮交付与待补回归。静态观察不代表已发生数据泄露，提案尚未实施。
- 已核对远端分支、候选到开发基线的文档差异、19 页覆盖、49 个链接目标与表格列数。未运行产品测试、构建、原型演示或实机验收。仍需核对历史客户端兼容性及真实环境配置。对应提交为本次提交。

### 171 · 2026-12-31 · Clarity 第一轮 A1 登录会话

- Hub 登录成功只通过 Cookie 下发凭据，正文保留空 data。退出禁缓存，服务端撤销错误不报告成功。账户模块统一过期判断，随机生成失败不创建空会话。管理员 REST/RPC 会话列表改用域分隔的 SHA-256 管理标识，单条删除只接受标识。保留原 UI 的 current 比较与删除字段，不改表。单条删除需扫描会话标识，后续大规模场景考虑索引。
- 更新 docs/ACCESS.md。检查仓库脚本和本地上游源码，未发现读取登录正文凭据的依赖。外部客户端兼容性尚未验证。终端握手留到第二轮。
- 独立源码副本，Go 1.26.12。原基线四包通过，新回归在旧实现上四项失败。修复后 web/api/public、web/router、web/rpc/jsonrpc、database/accounts 均通过 -race -count=1。覆盖 TOTP、Cookie、退出失效、过期会话、列表脱敏和按标识撤销。未部署或验收。对应提交为本次提交。

### 172 · 2026-12-31 · Clarity 第一轮 A2 公开监控数据隔离

- 在 a47765f 的会话修复之上，Hub database/clients、web/api 与 web/rpc/jsonrpc 统一按当前存在且未隐藏的节点提供公开数据。owner 公开预览同访客，私有管理路由保留。公开节点按展示列读取，上报移除控制策略及自由消息。拨测按任务和来源的当前交集过滤记录、汇总、缓存及原始和聚合时序。任务名改为 Probe #编号，仅展示内置指标和限定标签。未增加别名配置或私有历史查询。
- 私有站点 WS 读取复核凭据，RPC 长连接不沿用已撤销的登录或临时分享。web/router 回归覆盖访客、operator、owner、隐藏/删除来源、任务取消分配、可见性变化、真实本地 WS 和临时 SQLite 指标统计。更新 ACCESS 与 CLARITY-BACKEND-REVIEW，记录客户端差异。管理摘要字段按专项权限细分留待第二轮。
- 旧实现三项新增公开回归失败。补齐过滤后定向回归通过。首次全 Hub 竞态执行因临时副本缺 agent 目录无法构建测试 Agent，补齐同版源码后重新执行。独立副本 macOS arm64 Go 1.26.12、占位主题，Hub go test -race -count=1 ./... 通过（56 个有测试的包），go vet ./... 通过。未运行真实浏览器、Linux 专项、外部数据库或现场验收，未部署。对应提交为本次提交。

### 173 · 2026-12-31 · Clarity 第二轮终端握手与同会话重连

- Hub web/api/terminal、平台白名单与路由增加同源用户 POST prepare，启用的 TOTP 仅通过请求头验证。使用有容量上限的 30 秒单次记录。升级重查授权与控制能力，重连按登录会话、节点、主体及因子绑定检查，保留机器端入口、签票和转发复核。浏览器终端不再接受 API Key 或旧握手。
- scripts/frontend-terminal.mjs、brand-frontend、Makefile 与 docs/ACCESS.md 同步。适配器不缓存 OTP，组件卸载时取消准备请求。测试原型仅用合成片段，不提交上游源码。临时副本首次构建因本地依赖不全失败，按锁文件 npm ci --offline 后重复适配并 npm run build 成功，未改工作区上游副本。
- Go 1.26.12 临时副本五包 -race 通过（web/router、web/api/terminal、web/agent、internal/access、web/security），覆盖临时签名密钥验票、真实回环 WS、并发消费、超时、错绑、撤权、因子变更、Agent 能力消失与重连。Node 适配测试 2 项通过。未在真实浏览器或服务器验收。对应提交为本次提交。

### 174 · 2027-01-01 · Clarity 第二轮工作台节点与动作隔离

- 承接终端握手 5263bd7。Hub web/platform、web/agent、web/api 和 router 增加 access/capabilities，按角色过滤既有授权。总览与选择器共享节点范围，仅 node.read 可见监控，只有 owner 可见签名详情。在线状态使用当前连接和未过期心跳。指定节点按需读取控制条件，不签票、不探测。实际操作仍经过原授权、身份与本地策略检查。
- Dashboard、Ops、Docker、Fabric、账户说明和主题终端选择器按动作显示入口。无权访问指定节点时不改选其他目标。新增 router/workspace_test.go 与脚本回归，覆盖四种角色、跨节点、撤权、残留授权、API Key、心跳失效、错误密钥、异步旧响应和模块隔离。权限矩阵与接入约束见 ACCESS，审查文档保留初始快照。
- 临时副本重复应用主题适配并 npm run build 通过。界面测试初次缺少 pagehide 的 window 模拟，补齐后 make ui-check 通过（Python 6 项、Node 49 项）。Hub 使用独立副本、Go 1.26.12、占位主题，go vet ./... 通过。首次全量竞态通过，补充在线状态与 API Key 回归后再次执行时 55 包通过，utils/geoip 的 TestIpInfo 外部请求超时后测试自身空指针异常。未调整该测试或跳过条件。
- 最终同版 go test -race -count=1 ./... 重跑全部通过（56 个有测试的包，含 GeoIP），git diff --cached --check 与 make check-public 通过。外部 GeoIP 依赖仍可能波动。未部署、未实机验收、未合并 main。对应提交为本次提交。

### 175 · 2027-01-01 · Clarity 第三轮私有监控与历史查询

- Hub web/platform、router 与 api 增加节点探测任务发现和有界私有历史查询。复用 metricstore 的 SeriesBatch，读取前后核验节点存在性、node.read 和当前任务分配。混合越权整批拒绝。响应只含获准序列，无原始标签、任务目标或其他来源。接口样例、错误与缓存规则见 ACCESS。
- database/models 与 tasks 为探测任务增加默认零的 private_history_after。编辑目标、协议、来源集合时划定私有查询边界。历史存储不含探测配置版本，旧数据与迟到上报无法事后确证归属，不回填虚构版本。未改变公开接口、Agent 协议或旧数据。
- 独立副本 Go 1.26.12、占位主题、临时 SQLite 与指标库。web/router、web/platform、database/tasks、web/rpc/jsonrpc、internal/metricstore 五包 go test -race -count=1 通过，覆盖隐藏节点、跨来源、三协议、空值与零值、近似丢包、混合失败、预算、任务编辑、撤权及公开隔离。未部署、未实机验收，其他数据库升级未验证。对应提交为本次提交。

### 176 · 2027-01-01 · Clarity 第三轮授权策略并发保护

- 承接私有监控 c95ba0e。database/models、internal/access 与 web/rpc/jsonrpc 增加账户策略版本。单次联表读取角色、授权与版本，REST 和直连 RPC 写入均必须带 expected_version。事务首条条件更新排除 owner 并锁定版本，校验、完整替换、停用撤销会话与变更审计失败一起回滚。过期返回 HTTP 409 或 RPC -32045。
- web/platform/access.js 绑定草案与当前账户，忽略迟到读取，冲突后停止保存并要求重载。scripts/test-access.mjs 纳入 make ui-check。ACCESS 与 CLARITY-BACKEND-REVIEW 记录样例、错误及兼容边界。旧写入方缺版本会被拒绝，需同步升级。未改公开查询与 Agent 协议。
- 临时副本 Go 1.26.12、macOS arm64、占位主题，核对 Hub 文件与本地一致。go test -race -count=1 ./... 通过（57 个有测试的包），go vet ./... 通过。并发编辑与审计故障回滚用例另以 -race -count=20 通过。覆盖旧账户迁移、REST/RPC 交叉冲突、禁止无版本覆盖、账户切换、过期草案与验证码清理。make ui-check 通过（Node 52 项、Python 6 项），git diff --cached --check 和 make check-public 通过。未在真实浏览器、外部数据库或服务器验收，未部署、未合并 main。对应提交为本次提交。

### 177 · 2027-01-01 · Clarity 第四轮前端交接与冻结准备

- 核对远端 feature/fabric-batch-inspection 的 0964f77 与 main 的 94136b3。docs/CLARITY-FRONTEND.md 逐页区分拟定前端位置、已注册接口、可接能力、只读与隐藏范围，汇总权限、组件切换、风险操作、构建及回退。README、ROADMAP 与初始审查文档增加入口。
- 运行时仍固定 0964f775f3ae2cb94d478f995e82b47c78106abe。记录 Hub / Agent 源码树标识及相对 dcccca4 的六组新增待验差异。旧任务书和构建证据保留原 SHA，未签收新候选。设计只读引用，未并入开发分支。
- 新增 docs/fixtures/clarity.mjs 和 scripts/check-clarity-handoff.mjs，使用虚构场景，无网络调用。Node 语法检查及交接校验通过，覆盖 19 个设计文件、79 处标记的方法与路径引用、20 个离线场景、文档相对链接和候选源码树。检查不验证完整响应、角色授权运行结果或真实页面。git diff --cached --check 与 make check-public 通过。
- 本次仅交接材料与离线检查，不改应用代码，不重跑构建或实机验收，不部署、不打标签、不合并 main。待正式界面实现后另定集成版本，数据库迁移、浏览器、回退和 C2 等证据仍待复验。对应提交为本次提交。

### 178 · 2027-01-01 · Clarity 首批前端与可选主题构建

- 在交接提交 e3fc790 上开发 web/clarity。使用设计 94136b3 的图形和双栏结构，实现公开状态、同源密码与动态码登录、受权限约束的私有总览、节点详情、资源历史及按需拨测。主题偏好可持久化，私有数据只在内存。运维与管理链接仍指向原页面。组合工作区、独立拨测矩阵及完整 19 页替换尚未完成。
- scripts/build-frontend.sh 与 Dockerfile.hub 增加 PIEROPS_FRONTEND=clarity，默认 legacy。复用原锁文件的 esbuild，独立页面与原主题同包。hub/web/public 仅在普通监听器选择对应默认主题时提供三个新入口，单次 legacy=1 可回退。补路由回归与 scripts/test-clarity-browser.mjs。README、ROADMAP 及前端指南同步。
- 使用独立临时工作区和已有本地上游前端副本，npm ci --offline。构建 Clarity 后核对归档与页面字节一致。Go 1.26.12 本地 Hub 构建通过，web/public、web/router、web/platform 三包竞态通过。再次构建默认主题，确认原 index 保留且无 Clarity 入口。原仓库的上游副本与主题产物未覆盖。
- Chrome 离线拦截响应，第一次退出跟随 302 导致跳转超时，调整为手动处理重定向并复查 me 后重跑。1440 与 375 像素用例通过，检查深浅主题、公开和私有隔离、登录失败与动态码、迟到响应、无权读取、密钥不匹配、混合拨测与退出。截图仅本地留存。make ui-check（Node 52、Python 6）、交接脚本、git diff --cached --check 和 make check-public 通过。
- 本轮未验证干净上游抓取、容器构建、真实后端浏览器联调或外部环境。未部署、未实机验收、未合并 main。运行时已改变，旧冻结准备记录不能用于新产物签收。对应提交为本次提交。

### 179 · 2027-01-01 · Clarity 节点工具与定时拨测

- 基于开发分支 8db8395。web/clarity 在可选 dashboard 下接入 terminal、files、docker、probes 四个视图，保留默认主题和旧直达页。按模块、动作及选中节点 readiness 挂载。切换或失权取消旧请求，隐藏页面关闭终端。复用锁文件中的 xterm 和 addon-fit，构建附带许可。README、ROADMAP 及 CLARITY-FRONTEND 同步入口与限制。
- 终端仅显式连接，准备与恢复引用分开，动态码仅走请求头。文件从授权根开始，限长文本、下载、目录内确认写入、分块回执与取消。容器仅展示选定字段和有限日志，按短 ID 确认启停。拨测每页 8 任务，区分缺样、丢包、历史边界。无主动探测。
- scripts/test-clarity-tools.mjs 和既有浏览器回归均在本机 Chrome、1440 与 375 像素、拦截请求的虚构数据下通过。覆盖无权深链接、终端准备与恢复、二进制按键、文本转义、越界条目过滤、分块异常及手动取消、容器确认与迟到日志、只读和撤权。修复末页游标 0 被误拒、离页重复清理、标题插值问题。截图仅本地保存。
- 临时副本首次复制遗漏部分依赖的 dist，类型检查失败。按上游锁文件 npm ci --offline 后完整前端构建通过，归档 HTML 与离线回归使用的文件逐字节一致。Go 1.26.12 构建 Hub 与 web/public、web/router、web/platform、web/api/terminal、web/docker、web/filemanager 六包竞态通过。make ui-check 通过 Node 52、Python 6，交接校验通过 19 页、79 路由引用、20 场景。
- 未做真实后端联调、部署、实机验收或 main 合并。切换标签会断开终端。慢上传可能因动态码过期失败，取消不证明 Agent 已清理。分屏和管理页仍待后续开发。对应提交为本次提交。

### 180 · 2027-01-01 · Clarity 第三轮管理工作台

- 基线为开发分支 2296438。web/clarity 在原 dashboard 下增加 fabric、identity、enrollment、access、audit 五个视图和共用的提交确认、请求清理与临时凭据显示。README、ROADMAP、CLARITY-FRONTEND 更新入口及保留流程。未更改 Hub、Agent 接口和默认主题。
- Fabric 仅向 owner 呈现期望拓扑、ACL 清单、成员分配与配置、密钥登记与轮换、按 revision 移除。非 owner 仅手动查询授权节点观测。身份页面区分模式、连接、证书、Fence、账本及历史记录。迁移保留 UUID，新注册单独签发。凭据仅短时展示。权限页比较完整策略差异，冲突后强制重读。审计按条件查询、显式导出 JSON、只回放录制输出帧。
- 新增 scripts/test-clarity-admin.mjs。Chrome 离线拦截请求，1440 与 375 像素验证模块拒绝、成员目标与版本、迟到身份记录、证书和迁移请求、PKI 禁用、凭据隐藏、策略冲突、密码与动态码分离、录制转义和撤权。截图发现窄屏表格误用总览的资源标签，已限定样式并增加列名断言。补签发后重读遇 401/403 清空凭据，403 回归通过。前两轮浏览器脚本同样通过，截图仅本地保存。
- 独立副本复用本地上游源码和锁文件，npm ci --offline 后构建完整 Clarity 主题，归档 HTML 与浏览器回归输入逐字节一致。Go 1.26.12 编译 Hub 并通过十包竞态回归（web/public、router、platform、fabric、enrollment 和 internal/access、machine、audit、fabric、enrollment）。make ui-check 通过 Node 52、Python 6，交接校验通过 19 页、79 路由引用、20 场景。
- 仍需真实联调验证密钥轮换、Grant 兑换、首次 mTLS、撤销与录制可用性。网络计划下发、ACL 修改、配置发布和录制清理沿用原版。未部署、未验收、未合并 main。对应提交为本次提交。

### 181 · 2027-01-01 · Clarity 第四轮网络、分屏与账户

- 开发分支基线 165046d。web/clarity 新增 health、planning、settings，扩展 workspace、fabric、detail、manage、main、common 和样式。同步 README、ROADMAP、CLARITY-FRONTEND。复用 Hub 接口，默认主题保持不变。
- owner 查看 Fabric 采样覆盖、巡检历史、两次快照的成员与规则差异、告警和投递摘要。确认告警绑定 last_snapshot，知悉不等于关闭。预览核对网络、版本、摘要格式和成员。ACL 只支持显式新增和删除，不能原子替换，保存后仍需重新预览并从原版下发。未新增自动巡检或通知动作。
- 同节点双窗复用第二轮工具，分别取消请求和关闭连接。统一权限导航、目标切换和敏感操作确认。本机可切换列表密度。个人绑定双因素时限制二维码显示时间，owner 可管理会话。设置页只读公开配置和版本，仅提交站点名称与描述的差异。
- 新增 scripts/test-clarity-four.mjs。首跑因文本命中隐藏筛选项而超时，改为定位可见的告警摘要。四套 Chrome 离线脚本均通过 1440 与 375 像素回归，覆盖跨网络拒绝、旧计划、告警冲突、ACL 校验、双终端独立清理、授权变化、绑定取消、会话保护和设置字段隔离。截图仅本地保存。
- 独立副本离线安装锁定依赖并打包完整主题，归档 HTML 与回归输入逐字节一致。上游构建提示大包和 Browserslist 数据陈旧。Go 1.26.12 编译 Hub，通过 web/public、router、platform、fabric、api/admin、rpc/jsonrpc、internal/access、internal/fabric、database/accounts 九包竞态回归。make ui-check 通过 Python 6、Node 52，交接校验通过 19 页、79 路由引用、20 场景。
- 浏览器使用模拟接口和连接，真实设备的告警收尾、网络收敛、双终端并发、验证器绑定与会话失效仍需后续联调。未部署、未验收、未合并 main。对应提交为本次提交。

### 182 · 2027-01-01 · Clarity 集成收尾与候选冻结准备

- 基线 27c16a0。web/clarity 清理重复的旧版登录、控制台和管理入口，仅向具备相应动作的节点展示命令入口。管理页统一返回总览，保留有明确用途的专用操作。优化导航刷新、移动菜单键盘关闭和临时分享参数清理。README、ROADMAP、CLARITY-FRONTEND 记录范围、回退与候选输入。
- 修复跨页后默认选错网络的风险。新增 network.js，拓扑、巡检、告警与 hub/web/platform/fabric.js 共用 network 目标约定。错误、重复或不可见目标不加载其他网络详情。扩充 test-clarity-four 和 test-fabric-lifecycle，覆盖失效目标、跨页选择、按动作导航和焦点保留。
- hub/web/router/clarity_test.go 与 scripts/test-clarity-contract.mjs 通过标准输入回放 21 个实际 GET 响应。初次测试遇到缺少主题归档、测试网络名称不合法和未初始化指标库导致 public 返回 500，按实际依赖构建主题、改用合法名称并初始化隔离指标库后通过。未修改接口或放宽验证。
- 修复 scripts/package-hub.py 未归档 Dockerfile 所需 web/clarity 的问题。候选构建、清单、镜像标签和核对命令统一记录前端选项。默认仍为 legacy。新增标签缺失、选项不匹配及打包输入回归。已从暂存树生成 Git 归档并核对 Dockerfile 本地 COPY 来源。
- 隔离目录重新获取固定上游 0321789，npm ci 离线安装，打包完整主题。保留上游大包与 Browserslist 提示。make clarity-check 通过源码、测试页和归档页面字节比对、四套双宽度 Chrome 模拟回归及真实路由回放。make ui-check 通过 Python 10、Node 53，交接检查通过 19 页、79 路由引用、20 场景。Go 1.26.12 编译 Hub 并通过 13 包竞态回归。
- 本机 Colima 套接字不存在。未启动虚拟机，镜像标签和清单仅完成脚本模拟，实际容器构建与运行仍待验证。未签发真实证书、未部署、未验收、未创建标签、未合并 main。对应提交为本次提交。

### 183 · 2027-01-01 · 候选版本标识与自动备份修复

- 核对开发分支 4cd65f3 与 DEVLOG 182 的四项树标识一致。专用 Colima 构建机启动时缺少 DNS 文件，仅在该客机 /run 下用其 DHCP 解析器恢复。构建了 Linux arm64 Clarity Hub 和两架构 Agent、Helper。发现 Hub 镜像标签有提交号但二进制仍是 unknown，影响版本接口、日志级别与升级识别，首批产物不交付。
- Dockerfile.hub、scripts/package-hub.py 及测试改为候选编译时将完整 Git SHA 注入 utils.VersionHash。保留兼容版本号。前端在构建机原生平台生成，Hub 和配置工具使用目标架构。默认前端和通知选项不变。
- 因版本变化会触发数据归档，复查 hub/database/dbcore。快照文件改为 0600 排他创建，拒绝跟随链接，清除失败残件。原先恢复前快照失败后仍会清理数据，改为先在备份目录内暂存并检查 ZIP，保护既有归档，成功保存快照后才能替换。拒绝失效输入并保留原包。最终按顶层条目替换，不具备跨文件原子性，仍须停写并另做分域备份。
- scripts/test-package-hub.py 四项通过。Go 1.26.12 在临时目录验证恢复成功、归档权限、越界与保留路径、缺库、快照失败和原件保留。database/dbcore、web/backup、web/api/admin、web/router、web/public、internal/server 六包竞态回归通过。修复后须从本次提交重新制作全部产物，未运行 Hub 或 Agent，未部署或验收。对应提交为本次提交。

### 184 · 2027-01-01 · Clarity 双架构构建、冻结审查与 Muse 交接

- 固定运行代码 8c4163b134f4c3f182d2f96e8e23ed5f765d7642。仅更新 README、ROADMAP、CLARITY-FRONTEND、DEVLOG 与 docs/acceptance/CLARITY-RC-MUSE.md。交接提交不用于重建。未新增产品功能，未打标签。
- 用隔离 Colima 与 Docker 29.5.2 构建 Linux arm64、amd64 的 Hub 镜像，Clarity 开启、通知关闭。amd64 首次在默认模拟器执行 go mod download 时 Go runtime 崩溃，改用本机已有 Rosetta 后同一提交重建成功。上游 npm 弃用、大包及 Browserslist 警告保留。仅检查本地离线镜像，未启动业务容器，导出后确认容器和卷为空，已移除临时构建机。
- 用 Go 1.26.12 构建同版双架构 Agent 与 Helper。核对 ELF、GOARCH、CGO、Agent 内置版本、内外层摘要。两种镜像与两份 Agent 清单的四种组合通过，通知开启或 legacy 负对照均拒绝。离线读取 OCI 索引、配置和各内容摘要，核实 pierops 用户、入口、二进制架构与内置完整 SHA，两个嵌入页面与 182 的 HTML 摘要一致。独立解包复核通过。外包与各项 SHA-256 见本轮任务书，产物仅本地保存。
- 独立副本 fmt-check、protocol-check、vet、ui-check（Python 10、Node 53）通过。并行竞态首轮 jsruntime 的 Fetch Promise、异步 XHR 在 1 秒限制下超时。保留断言和超时，两个用例单独重复三次通过，GOFLAGS=-p=2 重跑 make test-race 通过，47 包有测试、1 包无用例。make vuln 两个 Go 模块未报告漏洞，不涵盖 npm 或系统镜像。镜像提取页面四套 Chrome 离线回归通过 1440/375 像素，真实路由回放 21 项通过。交接校验 19 页、79 路由引用、20 离线场景。
- 本轮仅固定开发候选。未进行现场签收、镜像运行、部署或合并 main，未向外发送产物或通知。跨架构实际运行、身份与续期、C2 独立代理计数、分域恢复及清理仍待 Leo 另行批准。对应提交为本次提交。

### 185 · 2027-01-02 · 关闭候选复审 CR-01 至 CR-03

- 撤回 8c4163b 的交付建议。复查发现标准包恢复清空独立文件、非空损坏库可被安装、升级归档晚于迁移。本次仅修正恢复、导出和升级路径及回归。对应提交为本次提交。
- CR-01：hub/database/dbcore 按验证后的包替换受管顶层项，保留独立票据、身份、录制及包外文件，仅清除被替换库的旧旁文件。替换失败逆序撤回，中断标志阻止自动重试。web/api/admin 指标库改用 VACUUM INTO，避免单拷主文件遗漏 WAL 提交。
- CR-02：hub/internal/restorecheck 和 web/backup 共用受限解包、标记、只读 SQLite 完整性及核心表列检查。上传校验成功后才发布，启动重复验证。标准恢复只支持默认主库。无法由结构检查证明备份来源可靠或跨域时间点一致。
- CR-03：在 migrations.Run、config.SetDb 和模型迁移前读取版本、检查 WAL 并归档，覆盖无版本旧库与自定义外部主库。归档失败停止，迁移全部成功才写标志。
- 隔离副本复跑原审查样例，真实 DownloadBackup 包恢复成功，三个独立标记与快照均保留，缺库与损坏库上传拒绝。Go 1.26.12 对 database/dbcore、web/backup、web/api/admin、web/install 跑 -race -count=1 通过，含重命名失败回退、中断保护、非 Hub 库、WAL 读回、迁移前结构与失败版本断言。多文件操作不承诺断电原子性。未部署、未实机验收，双架构和完整自检另记。

### 186 · 2027-01-02 · Clarity 重新冻结、独立复查与隔离复验提审

- 只交付运行提交 dc321e80aa207f716fb11f2dfeb8efcc5a453992。更新 README、ROADMAP、CLARITY-FRONTEND、OPERATIONS、CLARITY-RC-MUSE 和本记录，新增 CLARITY-RC-APPROVAL。本文档提交不作为构建输入。对应提交为本次提交。
- 在冻结副本中以 Go 1.26.12 执行格式、协议、vet、UI（Python 10、Node 53）、make test-race（47 包）和 make vuln 通过。额外对 dbcore、web/backup、web/install 跑竞态通过。双架构编译同时首轮 make test 中 TestFetchResponseBodyLimit、TestFetchPromiseResolvesOnEventLoop、TestAsyncXHRCallbackRunsOnEventLoop 触发 1 秒超时。未改断言及超时，三项各独立重复三次通过，GOFLAGS=-p=1、GOMAXPROCS=3 完整重跑 74 个有测试的包通过。未确证超时根因。
- 独立临时测试在创建、恢复、再次打开三个进程使用真实导出和上传函数、合成签名密钥及录制，导出后删除测试库录制索引以验证还原。公钥和录制内容一致，合成撤销账本与水位 7 匹配，测试库改成 6 后检查拒绝。仅测试副本使用，未创建生产 CA。
- 隔离 Colima 复建两架构，检查 OCI 摘要、配置、ELF、版本、页面字节、Agent 与 Helper 内外摘要、四组配对与负对照。离线镜像提取页面通过 Chrome 四套 1440/375 像素回归与本地路由契约。离线包独立解包、7 项及嵌套清单通过，摘要见任务书。临时构建机确认无容器和卷后清理。产物只保留本地。
- 开发侧未发现阻断限定复验的重大问题。审批待 Leo 决定。跨域恢复、断电场景、实机运行及 G0–G9 仍待现场证据。未部署、未现场验收、未合并 main。
