# 公网测试网关（Caddy）

用于把 Hub 暴露到公网做验收：Hub 容器不再映射主机端口，只由同一 Compose 网络中的 Caddy 转发。

- **HTTPS**：`tls internal` 由 Caddy 本地 CA 为公网 IP 或主机名签发证书。浏览器会提示不受信任；Agent 机需要把本地 CA 根证书加入系统信任，**不要使用 `--ignore-unsafe-cert`**。
- **小鉴权**：除 `/api/clients/*` 以外的路径都要求 HTTP Basic 认证，再进入 Hub 自身的登录。`/api/clients/*` 是 Agent 上报、RPC、文件传输与终端转发入口，由 Hub 校验节点 token；Agent 无法携带 Basic 认证。
- 这是验收用的前置门禁，不替代防火墙、Hub 账户口令与 2FA，也不是正式部署方案。Hub 看到的客户端地址是网关容器地址。

## 使用

在仓库根目录创建 `.env`（已被 Git 忽略，权限 600）：

```sh
docker run --rm -it caddy:2-alpine caddy hash-password   # 交互输入口令，输出 bcrypt 哈希
cat > .env <<'EOF'
PIEROPS_PUBLIC_HOST=<Hub 公网 IP 或域名>
PIEROPS_GATE_USER=<门禁用户名>
PIEROPS_GATE_HASH='<上一步输出的哈希，必须用单引号包住>'
EOF
chmod 600 .env
docker compose -f compose.yaml -f deploy/gateway/compose.yaml up -d --build
```

可选：`PIEROPS_GATEWAY_BIND`（默认 `0.0.0.0`）、`PIEROPS_GATEWAY_PORT`（默认 `25774`）。

导出 Agent 需要信任的根证书（公开证书，不含私钥）：

```sh
docker compose -f compose.yaml -f deploy/gateway/compose.yaml exec gateway cat /data/caddy/pki/authorities/local/root.crt
```

在 Agent 机保存为 `/usr/local/share/ca-certificates/pierops-gateway-root.crt` 后执行 `update-ca-certificates`。网关数据卷 `pierops-gateway-data` 保存 CA 私钥，删除该卷会生成新 CA，Agent 机需要重新信任。

停止：`docker compose -f compose.yaml -f deploy/gateway/compose.yaml down`（不带 `-v` 保留 Hub 数据和 CA）。
