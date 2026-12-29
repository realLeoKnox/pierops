# PierOps 验收网关（Caddy）

浏览器通过 HTTPS 直接进入 PierOps。只使用 Hub 账户登录，开启双因素认证的账户同时填写动态验证码。无需第二套网关账号。注册凭证、机器 mTLS、API 权限和敏感操作二次验证各自保留。

## 新建本地验收环境

先在本机完成初始化，或将访问范围限定在可信管理通道内。使用支持 `!reset` 的 Docker Compose，在仓库根目录执行：

```sh
export PIEROPS_PUBLIC_HOST=localhost
export PIEROPS_FABRIC_PAUSED=true
docker compose -f compose.yaml -f deploy/gateway/compose.yaml config --quiet
docker compose -f compose.yaml -f deploy/gateway/compose.yaml up -d --build
```

默认只发布网关的 `127.0.0.1:25774`，Hub 端口留在 Compose 网络内。入口为 `https://localhost:25774/admin/login`。如需远程访问，明确配置 `PIEROPS_GATEWAY_BIND`、`PIEROPS_GATEWAY_PORT` 和与访问地址一致的 `PIEROPS_PUBLIC_HOST`，先核对来源限制。移除 Basic Auth 后，可达客户端也能访问 Hub 的公开页面与初始化入口，请检查站点公开范围。不要用明文 HTTP 传输密码、动态码或会话。

Caddy 使用内部 CA。通过可信通道取出公开根证书，核对指纹后给测试浏览器或注册客户端配置信任。不要跳过证书校验。

```sh
docker compose -f compose.yaml -f deploy/gateway/compose.yaml exec -T gateway cat /data/caddy/pki/authorities/local/root.crt
```

网关数据卷 `pierops-gateway-data` 包含 CA 私钥。停止时使用 `docker compose -f compose.yaml -f deploy/gateway/compose.yaml down`，保留卷。机器连接使用[独立的 mTLS 入口](../../docs/MTLS.md)，本叠加文件只配置管理和注册入口。

## 旧网关迁移

1. 保留独立管理入口。先确认现有 Compose 项目名、卷、叠加文件和绑定地址。以前未显式设置绑定地址的实例升级后只监听回环地址。旧配置若显式绑定公网，必须先收窄访问范围。
2. 删除本地环境里过时的 `PIEROPS_GATE_USER` 和 `PIEROPS_GATE_HASH`。如需 Hub 识别源 IP 和外部 HTTPS 协议，按[运维说明](../../docs/OPERATIONS.md)将 `PIEROPS_TRUSTED_PROXIES` 限定为实际代理地址。默认不信任转发头。网关为下行 Cookie 添加 Secure 标志。
3. 在获准窗口内重建含新前端的 Hub 和网关容器。只重启进程可能仍挂载旧 Caddyfile。另行启动的临时 HTTP 代理、重定向规则和浏览器缓存不会因仓库更新而消失。关闭临时明文入口，撤销曾经通过该入口传输的测试会话并轮换相关测试凭据。
4. 用新浏览器会话复核。登录页不应出现 HTTP 认证弹窗，未登录的受限接口仍由 Hub 拒绝。分别验证普通账号和双因素账号，检查会话 Cookie 的 Secure 和 HttpOnly。使用获准的测试账号复核巡检配置，确认浏览器没有附带 Basic Authorization。不能通过放宽 Hub 的请求检查来兼容旧网关。
