# C2 HTTP 入口临时去 Basic Auth（脱敏）

- 时间：2026-12-29T00:09Z
- 现象：云浏览器走 http://<M03-IP> 卡网关 Basic Auth 空白页（chrome-error，无表单可填），到不了 Hub 登录。
- 做法：只改隔离 Hub 的临时 HTTP 网关容器 `pierops-rc1-http-gateway` 配置 `/tmp/rc1-http-gateway/Caddyfile`：
  - 原配置备份为 `/tmp/rc1-http-gateway/Caddyfile.with-basicauth`（反代 https://127.0.0.1:25774 网关，Basic Auth 在网关层）。
  - 新配置反代直连 Hub `http://127.0.0.1:25776`（hub 容器 25774 的 loopback 映射），绕过 Basic Auth 网关；保留 header_down 剥 Set-Cookie 的 `; Secure` 与去 Alt-Svc。重启该临时容器生效。
  - 只保留 Hub 登录+TOTP。HTTPS 443 REDIRECT 与 25774 网关 Basic Auth 未动（仍 401）。未碰业务容器。凭据未落盘。
- 外网验证（2026-12-29T00:09Z，本机出口直连）：
  - `http://<M03-IP>/` 无认证 → 200，Hub 登录页 HTML（3008B SPA），无 WWW-Authenticate Basic 挑战。
  - `http://<M03-IP>/api/admin/fabric/ui` 无认证 → Hub 401 JSON（待 Hub 登录，正常）。
  - `https://<M03-IP>/` → 401，网关完好。
- 恢复 Basic Auth（C2 测完执行，M03 上）：
  ```
  sudo cp /tmp/rc1-http-gateway/Caddyfile.with-basicauth /tmp/rc1-http-gateway/Caddyfile
  sudo docker restart pierops-rc1-http-gateway
  ```
  恢复后 http://<M03-IP>/ 无认证应回 401 Basic Auth。R9 清理时该容器与 /tmp/rc1-http-gateway 整体删除，恢复可并入清理。
