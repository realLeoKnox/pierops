// All requests stay inside this synthetic browser context. No Hub or Agent runs.
import { chromium } from "playwright-core";
import { readFile } from "node:fs/promises";
import assert from "node:assert/strict";
const html = await readFile(new URL("../frontend/dist/pierops-clarity.html", import.meta.url), "utf8");
const host = "https://clarity.invalid";
const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN });
const issues = [];
try {
  for (const width of [1440, 375]) {
    const page = await browser.newPage({ viewport: { width, height: 960 }, serviceWorkers: "block" });
    page.setDefaultTimeout(4600);
    page.on("pageerror", (e) => issues.push(e.stack));
    page.on("console", (m) => {
      if (m.type() === "error" && m.text().includes("Content Security Policy")) issues.push(m.text());
    });
    page.on("dialog", (d) => d.accept());
    const epoch = "2027-01-01T02:30:00Z";
    const nodes = ["Atlas", "Boreal"].map((name, i) => ({
      name,
      uuid: "demo-" + i,
      actions: ["network.read", "file.read", "terminal.open"],
      modules: ["fabric", "ops", "terminal"],
      readiness: { "file.read": "ready", "terminal.open": "ready" },
    }));
    const net = { id: 3, name: "Lab", cidr: "10.11.0.0/24", revision: 8, interface_name: "pf1" };
    const members = nodes.map((n, i) => ({
      node_uuid: n.uuid,
      network_id: 3,
      role: i ? "spoke" : "hub",
      address: "10.11.0." + (i + 1),
      public_key: "example",
      listen_port: 51820,
    }));
    const snaps = [42, 41].map((id, i) => ({
      network_id: 3,
      id,
      revision: 8 - i,
      created_at: epoch,
      members: 2,
      samples: 1,
    }));
    const alert = {
      id: 2,
      network_id: 3,
      node_uuid: "demo-0",
      kind: "missing",
      last_snapshot: 42,
      first_seen: epoch,
      last_seen: epoch,
      hits: 2,
      count: 1,
    };
    const rule = {
      network_id: 3,
      id: 9,
      src_node_uuid: "demo-0",
      dst_node_uuid: "demo-1",
      protocol: "tcp",
      ports: "443",
    };
    const config = {
      sitename: "Lab status",
      description: "Example fleet",
      private_site: false,
      theme: "default",
      custom_head: "UNRELATED",
      record_preserve_time: 168,
    };
    const current = "sid_" + "a".repeat(64),
      other = "sid_" + "b".repeat(64);
    let role = "viewer",
      stale = true,
      badSnapshot = true,
      conflict = true,
      ack = false,
      enabled = false,
      binding = 0,
      removed = false,
      revoked = false;
    const writes = [],
      closes = [],
      connections = [];
    await page.routeWebSocket("**/*", (socket) => {
      const u = new URL(socket.url());
      assert.equal(u.origin + u.pathname, "wss://clarity.invalid/api/admin/client/demo-0/terminal");
      const id = u.searchParams.get("prepare_id");
      connections.push(id);
      socket.onMessage((data) => {
        if (typeof data === "string" && JSON.parse(data).type === "close") closes.push(id);
      });
      socket.send(JSON.stringify({ request_id: "request-" + id }));
      socket.send(Buffer.from("Atlas $ "));
    });
    await page.route("**/*", async (route) => {
      const req = route.request(),
        url = new URL(req.url()),
        key = url.pathname.replace("/api/admin/", "");
      const send = (json, status = 200) => route.fulfill({ json, status });
      const ok = (data) => send({ status: "success", data });
      const denied = () => {
        issues.push(req.method() + " " + key);
        return route.abort();
      };
      const otp = () => assert.equal(req.headers()["x-2fa-code"], "012345");
      if (url.origin !== host) return denied();
      assert.doesNotMatch(url.href, /012345|sid_|binding-/);
      if (key === "/admin/dashboard") return route.fulfill({ contentType: "text/html", body: html });
      if (key === "/favicon.ico") return route.fulfill({ status: 204 });
      if (key === "/api/me")
        return send({ username: "demo", uuid: "sample", access_role: role, logged_in: true });
      if (key === "/api/public") return ok(config);
      if (key === "dashboard/summary")
        return ok({
          role,
          modules: [
            "account",
            "dashboard",
            "fabric",
            "ops",
            "terminal",
            ...(role === "owner" ? ["settings"] : []),
          ],
          nodes: revoked ? [] : nodes,
        });
      if (key === "access/capabilities") {
        assert.equal(url.search, "?node=demo-0");
        return ok({ role, nodes: [nodes[0]] });
      }
      if (key === "2fa/status") return ok({ username: "demo", enabled });
      if (req.method() !== "GET") {
        const body = req.postData() ? req.postDataJSON() : null;
        assert.ok(!req.postData()?.includes("012345"));
        writes.push(key);
        if (key === "2fa/generate") {
          assert.deepEqual(body, { password: "fixture only" });
          binding++;
          // 1px PNG, contains no QR data.
          return route.fulfill({
            contentType: "image/png",
            headers: { "X-Binding-ID": "binding-" + binding },
            body: Buffer.from(
              "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=",
              "base64",
            ),
          });
        }
        if (key === "2fa/cancel" || key === "2fa/enable") {
          assert.equal(req.headers()["x-binding-id"], "binding-" + binding);
          if (key === "2fa/cancel") return route.fulfill({ status: 204 });
          otp();
          enabled = true;
          return ok({});
        }
        if (role !== "owner") return denied();
        if (key === "2fa/disable") {
          otp();
          enabled = false;
          return ok("");
        }
        if (key === "session/remove") {
          otp();
          assert.deepEqual(body, { session: other });
          removed = true;
          return ok({});
        }
        if (key === "settings/") {
          otp();
          assert.deepEqual(body, { sitename: "New title" });
          Object.assign(config, body);
          return ok({});
        }
        if (key === "fabric/networks/3/acls") {
          assert.deepEqual(body, {
            src_node_uuid: "demo-0",
            dst_node_uuid: "demo-1",
            protocol: "tcp",
            ports: [80, 443],
            description: "",
          });
          return ok({ ...rule, ports: "80,443" });
        }
        if (key === "fabric/networks/3/acls/9") {
          assert.equal(req.method(), "DELETE");
          return ok({ deleted: 9 });
        }
        if (key === "fabric/networks/3/alerts/2/ack") {
          assert.deepEqual(body, { last_snapshot: 42 });
          if (conflict) return send({ status: "error" }, 409);
          ack = true;
          return ok({ acknowledged: true });
        }
        if (key === "/api/rpc2") {
          assert.equal(body.method, "admin:fileListRoots");
          return send({ id: body.id, jsonrpc: "2.0", result: [{ path: "/demo", is_dir: true }] });
        }
        if (key === "client/demo-0/terminal/prepare") {
          otp();
          return ok({
            prepare_id: "socket-" + (connections.length + 1),
            expires_at: new Date(Date.now() + 30000).toISOString(),
          });
        }
        return denied();
      }
      if (role !== "owner") return denied();
      if (key === "/api/version") return ok({ version: "test", hash: "fixture" });
      if (key === "session/get") {
        otp();
        return send({
          status: "success",
          current,
          data: (removed ? [current] : [current, other]).map((session, i) => ({
            session,
            uuid: "user-" + i,
            login_method: "password",
            latest_online: epoch,
            expires: epoch,
          })),
        });
      }
      if (key === "fabric/networks") return ok([net]);
      if (key === "fabric/networks/3/allocations") return ok(members);
      if (key === "fabric/networks/3/acls") return ok([rule]);
      if (key === "fabric/networks/3/plan")
        return ok({
          network_id: 3,
          interface_name: "pf1",
          plan_digest: "a".repeat(64),
          base_revision: stale ? 7 : 8,
          target_revision: 9,
          ready: true,
          nodes: members,
          warnings: ["Demo FORWARD warning"],
        });
      if (key === "fabric/overview")
        return ok({
          as_of: epoch,
          paused: false,
          networks: [
            {
              network_id: 3,
              name: "Lab",
              revision: 8,
              active: 1,
              unread: ack ? 0 : 1,
              members: 2,
              evidence: snaps[0],
              delivery_issues: 0,
              queued: 0,
            },
          ],
        });
      if (key === "fabric/networks/3/patrol")
        return ok({
          plan: { network_id: 3, remaining: 2 },
          runs: [
            {
              network_id: 3,
              outcome: "partial",
              members: 2,
              samples: 1,
              snapshot: 42,
              revision: 8,
              started: epoch,
            },
          ],
        });
      if (key === "fabric/networks/3/snapshots") return ok(snaps);
      if (key.startsWith("fabric/networks/3/snapshots/")) {
        const row = snaps.find((s) => s.id === Number(key.split("/").pop()));
        return ok({
          ...row,
          network_id: badSnapshot ? 99 : 3,
          rules:
            row.id === snaps[0].id
              ? [{ source: "demo-0", destination: "demo-1", protocol: "tcp", ports: "443" }]
              : [],
          nodes: members.map((m, i) => ({
            ...m,
            uuid: m.node_uuid,
            sample: i
              ? null
              : { observed_at: epoch, committed_revision: row.revision, peer_issues: { missing: 1 } },
          })),
        });
      }
      if (key === "fabric/networks/3/alerts")
        return ok([
          { ...alert, acknowledged_at: ack ? epoch : null },
          { ...alert, id: 3, closed_at: epoch, closure: "left" },
        ]);
      return denied();
    });
    const tool = page.locator("#tool");
    const btn = (name) => tool.getByRole("button", { name, exact: true });
    const goto = (view) => page.goto(host + "/admin/dashboard?view=" + view);
    const wait = (t) => tool.getByText(t).first().waitFor();
    const open = (t) => tool.locator("summary").filter({ hasText: t }).first().click();
    const code = (parent) => parent.getByLabel("动态验证码").fill("012345");
    const shot = async (name) => {
      assert.ok(
        await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
        name + " overflow",
      );
      if (process.env.CLARITY_SHOTS)
        await page.screenshot({ path: process.env.CLARITY_SHOTS + "/" + name + "-" + width + ".png" });
    };
    for (const v of ["fabric-health", "alerts", "settings"]) {
      await goto(v);
      await wait("该模块或指定节点不可用");
    }
    await goto("account");
    await wait("未启用");
    assert.equal(
      await page.locator('a[href*="legacy="], a[href*="/ops/ui"], #tool a[href*="/ui"]').count(),
      0,
    );
    const currentLink = page.locator('#nav a[aria-current="page"]');
    if (width === 375) {
      const menu = page.getByLabel("切换导航");
      await menu.click();
      assert.equal(await menu.getAttribute("aria-expanded"), "true");
      await page.keyboard.press("Escape");
      assert.equal(await menu.getAttribute("aria-expanded"), "false");
      assert.equal(await menu.evaluate((e) => e === document.activeElement), true);
    } else {
      await currentLink.focus();
      await page.locator("#refresh").evaluate((b) => b.click());
      await page.locator("#notice").filter({ hasText: "权限更新于" }).waitFor();
      assert.equal(await currentLink.evaluate((e) => e === document.activeElement), true);
    }
    assert.equal(await btn("读取会话").count(), 0);
    await tool.getByLabel("紧凑列表").check();
    for (const finish of [false, true]) {
      await tool.getByPlaceholder("当前账户密码").fill("fixture only");
      await btn("生成绑定二维码").click();
      await tool.locator("canvas").waitFor();
      if (!finish) {
        await btn("取消绑定").click();
        await tool.locator("canvas").waitFor({ state: "hidden" });
        assert.equal(await tool.locator("canvas").getAttribute("width"), "0");
      } else {
        await code(tool);
        await btn("启用双因素认证").click();
        await wait("已启用");
        assert.equal(await tool.locator("canvas").count(), 0);
      }
    }
    assert.deepEqual(writes, ["2fa/generate", "2fa/cancel", "2fa/generate", "2fa/enable"]);
    assert.equal(await tool.locator("summary").count(), 0);
    role = "owner";
    await goto("account");
    await tool.getByLabel("紧凑列表").waitFor();
    assert.ok(await tool.getByLabel("紧凑列表").isChecked());
    await tool.getByLabel("紧凑列表").uncheck();
    await code(tool.locator(".sessions"));
    await btn("读取会话").click();
    await wait("当前会话");
    await open("其他会话");
    assert.doesNotMatch(await tool.innerHTML(), /sid_/);
    await shot("account");
    await code(tool.locator(".results"));
    await btn("撤销此会话").click();
    await wait("已提交撤销");
    await open("停用双因素认证");
    await code(tool.locator(".factor"));
    await btn("确认停用").click();
    await wait("未启用");
    await goto("settings");
    await tool.locator("h2").filter({ hasText: "站点信息" }).waitFor();
    await shot("settings");
    assert.doesNotMatch(await tool.innerText(), /UNRELATED/);
    await tool.locator("[name=sitename]").fill("New title");
    await code(tool);
    await btn("保存站点信息").click();
    await tool.locator("[name=sitename]").waitFor();
    await wait("操作已提交");
    assert.equal(await tool.locator("[name=sitename]").inputValue(), "New title");
    for (const v of ["fabric&network=404", "alerts&network=3&network=3", "fabric-health&network=-1"]) {
      await goto(v);
      await wait("指定网络不可用");
      assert.equal(await tool.locator("a[data-network]:visible,form").count(), 0);
    }
    await goto("fabric-health&network=3");
    await wait("已采样 1 / 2");
    await btn("查看快照").click();
    await wait("状态已变化");
    badSnapshot = false;
    await btn("对比两次采样").click();
    await wait("未采样");
    await wait("缺少 Peer");
    await wait("快照中的访问规则");
    await wait("未配置");
    await shot("health");
    assert.equal(
      await tool.locator("a[data-network]").getAttribute("href"),
      "/api/admin/fabric/ui?network=3",
    );
    await tool.getByText("告警中心", { exact: true }).click();
    assert.equal(new URL(page.url()).searchParams.get("network"), "3");
    await open("未确认");
    await btn("确认已知悉").click();
    await wait("版本冲突");
    conflict = false;
    await btn("重新读取").click();
    await open("未确认");
    await btn("确认已知悉").click();
    await tool.locator("summary").filter({ hasText: "已确认未关闭" }).waitFor();
    await open("已关闭");
    await wait("成员退出");
    await shot("alerts");
    await tool.getByText("网络拓扑", { exact: true }).click();
    assert.equal(new URL(page.url()).searchParams.get("network"), "3");
    await btn("预览网络计划").click();
    await wait("状态已变化");
    stale = false;
    await btn("预览网络计划").click();
    await wait("Demo FORWARD warning");
    assert.equal(
      await tool.getByText("查看网络健康").getAttribute("href"),
      "/admin/dashboard?view=fabric-health&network=3",
    );
    await shot("plan");
    await open("访问规则");
    const ports = tool.getByPlaceholder("端口，用逗号分隔");
    await ports.fill("65536");
    await btn("添加放行规则").click();
    await wait("有效端口");
    await ports.fill("443,80,443");
    await btn("添加放行规则").click();
    await wait("规则已登记");
    await open("访问规则");
    await btn("删除规则").click();
    await wait("规则已登记");
    await tool.locator(".topology").waitFor();
    await goto("workspace&node=demo-0");
    const panels = tool.locator(".panes > section");
    await wait("/demo");
    assert.equal(connections.length, 0);
    await code(panels.first());
    await panels.nth(1).getByLabel("面板工具").selectOption("terminal");
    assert.equal(await panels.nth(1).getByLabel("动态验证码").inputValue(), "");
    for (const i of [0, 1]) {
      const panel = panels.nth(i);
      if (i) await code(panel);
      await panel.getByText("连接终端").click();
      await panel.getByText("已连接 · 录制中").waitFor();
    }
    await shot("workspace");
    await btn("上下排列").click();
    await panels.first().getByText("关闭面板").click();
    await wait("已连接 · 录制中");
    assert.deepEqual(connections, ["socket-1", "socket-2"]);
    assert.deepEqual(closes, ["socket-1"]);
    revoked = true;
    await page.locator("#refresh").click();
    await wait("指定节点不可用");
    assert.deepEqual(closes, connections);
    assert.ok(
      await page.evaluate(
        () =>
          ![location.href, JSON.stringify(localStorage), JSON.stringify(sessionStorage)]
            .join("")
            .includes("binding-"),
      ),
    );
    await page.close();
    console.log(width + " px: health, history, alerts, planning, ACL, split, 2FA, sessions, settings OK");
  }
  assert.deepEqual(issues, []);
} finally {
  await browser.close();
}
