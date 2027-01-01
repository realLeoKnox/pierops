// Offline control-plane fixtures. Refuse all unhandled traffic.
import { chromium } from "playwright-core";
import { readFile } from "node:fs/promises";
import assert from "node:assert/strict";
const html = await readFile(new URL("../frontend/dist/pierops-clarity.html", import.meta.url), "utf8");
const host = "https://clarity.invalid";
const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN });
const errors = [];
try {
  for (const width of [1440, 375]) {
    const p = await browser.newPage({ viewport: { width, height: 940 }, serviceWorkers: "block" });
    p.setDefaultTimeout(4500);
    p.on("pageerror", (e) => errors.push(e.stack));
    p.on("console", (m) => {
      if (m.type() === "error" && m.text().includes("Content Security Policy")) errors.push(m.text());
    });
    p.on("dialog", (d) => d.accept());
    await p.routeWebSocket("**/*", (ws) => {
      errors.push("unexpected socket");
      ws.close();
    });
    const modules = ["fabric", "identity", "enrollment", "audit", "access"];
    const nodes = ["Atlas", "Boreal", "Cedar", "Delta"].map((name, i) => ({
      uuid: "demo-" + i,
      name,
      actions: ["network.read"],
      modules: ["fabric"],
    }));
    const members = nodes.slice(0, 3).map((n, i) => ({
      network_id: 4,
      node_uuid: n.uuid,
      role: i ? "spoke" : "hub",
      address: "10.0.0." + (i + 1),
      listen_port: 51820,
      public_key: i === 2 ? "" : "example",
    }));
    const grant = {
      grant_id: "demo-grant",
      node_name: "Atlas",
      node_uuid: "demo-0",
      status: "pending",
      trust_domain: "demo.invalid",
      enrollment_purpose: "new_node",
    };
    const users = [
      { uuid: "original", username: "Owner", access_role: "owner" },
      { uuid: "member", username: "Mira", access_role: "operator" },
    ];
    const rec = {
      id: "rec-demo",
      actor: "Mira",
      client_uuid: "demo-1",
      started_at: "2026-12-01T00:00:00Z",
      status: "completed",
      truncated: true,
    };
    let role = "viewer",
      pki = false,
      deniedAfterIssue = false,
      conflict = true,
      hold = false,
      release;
    const writes = [];
    await p.route("**/*", async (route) => {
      const req = route.request(),
        url = new URL(req.url()),
        key = url.pathname.replace("/api/admin/", "");
      const reply = (json, status = 200) => route.fulfill({ json, status });
      const ok = (data) => reply({ status: "success", data });
      const deny = () => {
        errors.push(req.method() + " " + key);
        return route.abort();
      };
      if (url.origin !== host) return deny();
      if (key === "/admin/dashboard") return route.fulfill({ contentType: "text/html", body: html });
      if (key === "/favicon.ico") return route.fulfill({ status: 204 });
      if (key === "/api/me")
        return reply({ logged_in: true, uuid: "original", username: "Demo", access_role: role });
      if (key === "/api/public") return ok({});
      if (key === "dashboard/summary")
        return ok({ role, modules: role === "owner" ? modules : ["fabric"], nodes });
      if (key === "fabric/nodes/demo-0/status")
        return ok({
          node_uuid: "demo-0",
          planned_state: "configured",
          observed: { status: "permission_denied" },
        });
      if (role !== "owner") return deny();
      if (req.method() !== "GET") {
        assert.equal(req.headers()["x-2fa-code"], "654321");
        assert.ok(!url.href.includes("654321") && !req.postData().includes("654321"));
        const body = req.postDataJSON();
        writes.push(key);
        if (key === "fabric/networks/4/allocate") {
          assert.deepEqual(body, { node_uuid: "demo-3", preferred_ip: "" });
          return ok({ node_uuid: "demo-3", network_id: 4, address: "10.0.0.4" });
        }
        if (key === "fabric/networks/4/members/demo-2") {
          assert.equal(req.method(), "PUT");
          assert.deepEqual(body, { role: "spoke", listen_port: 51821, endpoint: "" });
          return ok({ ...members[2], ...body });
        }
        if (key === "fabric/nodes/demo-2/keygen") {
          assert.deepEqual(body, { network_id: 4, interface: "pf0" });
          return ok({ interface: "pf0", public_key: "example" });
        }
        if (key === "fabric/networks/4/members/demo-1") {
          assert.equal(req.method(), "DELETE");
          assert.deepEqual(body, { base_revision: 9, confirm_uuid: "demo-1" });
          return ok({ removed_uuid: "demo-1", address_quarantined: true, requires_plan_apply: true });
        }
        if (key === "fabric/nodes/demo-1/rotate-key") {
          assert.deepEqual(body, { network_id: 4, interface: "pf0", confirm: "ROTATE" });
          return ok({ interface: "pf0", public_key: "new-example" });
        }
        if (key === "identity/nodes/demo-0/manage") {
          assert.deepEqual(body, { action: "migration", confirm_uuid: "demo-0", reason: "demo" });
          return ok({ grant, token: "fictional-grant" });
        }
        if (key === "identity/nodes/demo-1/manage") {
          assert.deepEqual(body, {
            action: "revoke-cert",
            confirm_uuid: "demo-1",
            reason: "demo",
            serial: "example-1",
          });
          return ok(null);
        }
        if (key === "enrollment/grants") {
          assert.deepEqual(body, {
            node_name: "Atlas",
            enrollment_purpose: "new_node",
            ttl_minutes: 15,
            allowed_initial_capabilities: ["monitoring"],
          });
          return ok({ grant, token: "fictional-grant" });
        }
        if (key === "enrollment/grants/demo-grant/revoke") {
          assert.deepEqual(body, { reason: "demo" });
          return ok({ grant_id: "demo-grant", revoked: true });
        }
        if (key === "access/users/member") {
          assert.equal(req.method(), "PUT");
          assert.deepEqual(body, {
            role: "viewer",
            grants: [{ client_uuid: "demo-0", action: "node.read" }],
            expected_version: 3,
          });
          if (conflict) return reply({ status: "error" }, 409);
          return ok({ version: 4 });
        }
        if (key === "access/users") {
          assert.equal(body.password, "offline example only");
          assert.equal(body.username, "new-user");
          return ok({ uuid: "created" });
        }
        return deny();
      }
      if (key === "fabric/networks")
        return ok([{ id: 4, name: "lab", interface_name: "pf0", cidr: "10.0.0.0/24", revision: 9 }]);
      if (key === "fabric/networks/4/allocations") return ok(members);
      if (key === "fabric/networks/4/acls")
        return ok([{ network_id: 4, src_node_uuid: "demo-0", dst_node_uuid: "demo-1", protocol: "icmp" }]);
      if (key === "identity/nodes") {
        assert.equal(url.search, "?page=0");
        return ok(
          nodes.map((n, i) => ({
            node_uuid: n.uuid,
            name: n.name,
            auth_mode: i ? "mtls_only" : "legacy",
            integrity_ok: true,
            fence_ok: true,
            revocation_watermark_ok: true,
            current_serial: "example-" + i,
            certificates: i
              ? [{ serial: "example-" + i, status: "active", fingerprint: "example-only" }]
              : [],
          })),
        );
      }
      if (key.endsWith("/audits")) {
        if (hold) {
          await new Promise((resolve) => {
            release = resolve;
          });
          return ok({ machine: [{ event: "STALE" }] }).catch(() => {});
        }
        return ok({ machine: [{ event: "identity.checked" }] });
      }
      if (key === "enrollment/grants")
        return deniedAfterIssue ? reply({ status: "error" }, 403) : ok({ grants: [grant], pki_enabled: pki });
      if (key === "access/users") return ok(users);
      if (key === "access/users/member")
        return ok({
          user: users[1],
          version: 3,
          grants: [
            { client_uuid: "demo-0", action: "node.read" },
            { client_uuid: "demo-0", action: "terminal.open" },
          ],
        });
      if (key === "audit/events")
        return ok({
          total: 1,
          items: [
            {
              time: rec.started_at,
              actor: "Mira",
              action: "terminal.open",
              outcome: "allowed",
              reason: "<img src=x>",
              details: url.searchParams.get("q"),
            },
          ],
        });
      if (key === "audit/recordings") return ok({ total: 1, items: [rec] });
      if (key === "audit/recordings/rec-demo")
        return ok({
          recording: rec,
          events: [
            { t: 0, e: "i", d: "PRIVATE_INPUT" },
            { t: 1, e: "o", d: "<img src=x> output" },
          ],
        });
      return deny();
    });
    const goto = (view) => p.goto(host + "/admin/dashboard?view=" + view);
    const tool = p.locator("#tool");
    const btn = (name) => tool.getByRole("button", { name, exact: true });
    const wait = (text) => tool.getByText(text).first().waitFor();
    const open = (text) => tool.locator("summary").filter({ hasText: text }).first().click();
    const code = async (label) => {
      const b = btn(label);
      await b.locator("xpath=ancestor::form").getByLabel("动态验证码").fill("654321");
      await b.click();
    };
    const shot = async (name) => {
      assert.ok(
        await p.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
        name + " overflow",
      );
      if (process.env.CLARITY_SHOTS)
        await p.screenshot({ path: process.env.CLARITY_SHOTS + "/" + name + "-" + width + ".png" });
    };
    for (const key of modules.slice(1)) {
      await goto(key);
      await wait("该模块或指定节点不可用");
    }
    await goto("fabric&node=other");
    await wait("该模块或指定节点不可用");
    await goto("fabric&node=demo-0");
    await btn("读取节点状态").click();
    await wait("permission_denied");
    assert.equal(await tool.locator(".topology").count(), 0);
    role = "owner";
    await goto("fabric");
    await wait("Boreal");
    await shot("topology");
    assert.equal(writes.length, 0);
    await open("添加成员");
    await code("分配地址");
    await wait("登记已更新");
    await wait("Cedar");
    await tool.locator("[data-member=demo-2]").click();
    await tool.getByLabel("监听端口").fill("51821");
    await code("保存成员配置");
    await wait("登记已更新");
    await wait("Cedar");
    await tool.locator("[data-member=demo-2]").click();
    await code("在节点生成或登记公钥");
    await wait("登记已更新");
    await wait("Cedar");
    for (const rotate of [true, false]) {
      await tool.locator("[data-member=demo-1]").click();
      await open("轮换密钥或移除成员");
      if (rotate) await tool.getByLabel("成员操作").selectOption("rotate");
      const field = tool.getByPlaceholder("输入确认内容");
      await field.fill("wrong");
      await btn("确认成员操作").click();
      await wait("确认内容不匹配");
      await field.fill(rotate ? "ROTATE" : "demo-1");
      await code("确认成员操作");
      await wait("登记已更新");
      await wait("Boreal");
    }
    await goto("identity");
    hold = true;
    await tool.locator(".choices button").first().click();
    for (let i = 0; i < 80 && !release; i++) await p.waitForTimeout(20);
    assert.ok(release);
    hold = false;
    await tool.locator(".choices button").nth(1).click();
    await wait("identity.checked");
    release();
    await open("当前登记");
    await shot("identity");
    assert.doesNotMatch(await tool.innerText(), /STALE/);
    for (const [index, action] of [
      [1, "revoke-cert"],
      [0, "migration"],
    ]) {
      await tool.locator(".choices button").nth(index).click();
      await open("迁移与身份管理");
      await tool.getByLabel("身份操作").selectOption(action);
      await tool.getByPlaceholder("输入完整节点 UUID").fill("demo-" + index);
      await tool.getByPlaceholder("操作原因").fill("demo");
      await code("确认身份操作");
      await wait("操作已提交");
      await tool.locator(".choices").waitFor();
    }
    await wait("fictional-grant");
    await btn("立即隐藏").click();
    assert.doesNotMatch(await tool.textContent(), /fictional-grant/);
    await goto("enrollment");
    await wait("PKI 未启用");
    assert.equal(await btn("创建注册凭据").count(), 0);
    pki = true;
    await btn("重新读取").click();
    await wait("PKI 已启用");
    if (width === 375)
      assert.match(
        await tool
          .locator("td")
          .nth(3)
          .evaluate((el) => getComputedStyle(el, "::before").content),
        /状态/,
      );
    await shot("enrollment");
    await tool.locator("[name=node_name]").fill("Atlas");
    await code("创建注册凭据");
    await wait("fictional-grant");
    assert.ok(
      await p.evaluate(
        () =>
          ![location.href, JSON.stringify(localStorage), JSON.stringify(sessionStorage)]
            .join("")
            .includes("fictional-grant"),
      ),
    );
    await open("撤销待使用凭据");
    await tool.getByPlaceholder("撤销原因").fill("demo");
    await code("撤销凭据");
    await wait("操作已提交");
    assert.doesNotMatch(await tool.textContent(), /fictional-grant/);
    deniedAfterIssue = true;
    await tool.locator("[name=node_name]").fill("Atlas");
    await code("创建注册凭据");
    await wait("没有访问权限");
    assert.doesNotMatch(await tool.textContent(), /fictional-grant/);
    await goto("access");
    await tool.getByLabel("账户", { exact: true }).selectOption("original");
    await wait("owner 账户不可修改");
    for (const stale of [true, false]) {
      conflict = stale;
      await tool.getByLabel("账户", { exact: true }).selectOption("member");
      await wait("策略版本 3");
      await tool.locator("[name=role]").selectOption("viewer");
      await open("Atlas");
      assert.ok(await tool.getByLabel("terminal.open", { exact: true }).first().isDisabled());
      await wait("− demo-0 · terminal.open");
      await shot("access");
      await code("保存完整策略");
      if (stale) {
        await wait("版本冲突");
        assert.equal(await btn("保存完整策略").count(), 0);
        await btn("重新读取").click();
      } else await wait("操作已提交");
    }
    await btn("新建受限账户").click();
    await tool.getByPlaceholder("用户名").fill("new-user");
    await tool.locator("[name=password]").fill("offline example only");
    await code("创建账户");
    await wait("操作已提交");
    assert.equal(writes.length, 13);
    await goto("audit");
    await tool.getByPlaceholder("关键词").fill("demo filter");
    await btn("查询").click();
    await wait("demo filter");
    assert.match(await tool.locator("a[download]").getAttribute("href"), /format=json.*q=demo\+filter/);
    await shot("audit");
    await btn("终端录制").click();
    await wait("已截断");
    await tool.locator(".record").click();
    await wait("output");
    await btn("按时间回放").click();
    await wait("output");
    assert.doesNotMatch(await tool.innerText(), /PRIVATE_INPUT/);
    assert.equal(await tool.locator("img").count(), 0);
    role = "viewer";
    await p.locator("#refresh").click();
    await wait("该模块或指定节点不可用");
    assert.doesNotMatch(await tool.innerText(), /output/);
    await p.close();
    console.log(width + " px: Fabric, identity, enrollment, access, audit OK");
  }
  assert.deepEqual(errors, []);
} finally {
  await browser.close();
}
