// Offline Chrome checks on the built page. Every connection is intercepted.
import { chromium } from "playwright-core";
import { fixture } from "../docs/fixtures/clarity.mjs";
import { readFile } from "node:fs/promises";
import assert from "node:assert/strict";

const html = await readFile(new URL("../frontend/dist/pierops-clarity.html", import.meta.url), "utf8");
const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN });
const origin = "https://clarity.invalid";
const errors = [];
try {
  for (const width of [1440, 375]) {
    const p = await browser.newPage({ viewport: { width, height: 900 }, serviceWorkers: "block" });
    p.setDefaultTimeout(3500);
    p.on("pageerror", (e) => errors.push(e.message));
    p.on("console", (m) => {
      if (m.type() === "error" && m.text().includes("Content Security Policy")) errors.push(m.text());
    });
    let logged = false,
      restricted = false,
      revoked = false,
      attempts = 0,
      history = 0,
      probes = 0,
      seenOTP = false;
    const shot = async (name) => {
      assert.ok(
        await p.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
        name + " overflow",
      );
      if (process.env.CLARITY_SHOTS)
        await p.screenshot({ path: process.env.CLARITY_SHOTS + "/" + name + "-" + width + ".png" });
    };
    let release;
    const delay = new Promise((resolve) => {
      release = resolve;
    });
    await p.routeWebSocket("**/*", (ws) => {
      assert.equal(ws.url(), "wss://clarity.invalid/api/clients");
      ws.onMessage((m) => {
        assert.equal(m, "get");
        ws.send(
          JSON.stringify({
            status: "success",
            data: {
              online: ["demo-a"],
              data: {
                "demo-a": {
                  updated_at: "2026-12-01T00:00:00Z",
                  cpu: {},
                  ram: { used: 0, total: 100 },
                  disk: { used: 32, total: 100 },
                  network: { up: 0, down: 0 },
                },
              },
            },
          }),
        );
      });
    });
    await p.route("**/*", async (route) => {
      const request = route.request(),
        url = new URL(request.url()),
        path = url.pathname;
      assert.equal(url.origin, origin);
      const send = (body, status = 200) => route.fulfill({ json: body, status });
      const ok = (data) => send({ status: "success", data });
      if (["/", "/admin/dashboard", "/admin/login"].includes(path))
        return route.fulfill({ body: html, contentType: "text/html" });
      if (path === "/favicon.ico") return route.fulfill({ status: 204 });
      if (path === "/api/me") return send(fixture(logged ? "me" : "guest").body);
      if (path === "/api/public") return ok({ private_site: restricted });
      if (path === "/api/nodes")
        return ok([
          { uuid: "demo-a", name: "Atlas", group: "边缘" },
          { uuid: "demo-b", name: "<img src=x>", group: "核心" },
        ]);
      if (path === "/api/login") {
        const payload = request.postDataJSON();
        seenOTP = payload["2fa_code"] === "012345" && !url.search;
        if (++attempts === 1) return send({ status: "error" }, 401);
        logged = true;
        return ok({});
      }
      if (path === "/api/logout") {
        assert.equal(request.method(), "POST");
        logged = false;
        return route.fulfill({ status: 302, headers: { location: "/" } });
      }
      if (path === "/api/admin/dashboard/summary") {
        if (revoked) return send({ status: "error" }, 403);
        return send(fixture("summary").body);
      }
      if (path === "/api/admin/access/capabilities") {
        const entry = fixture("unavailable").body;
        if (url.searchParams.get("node") === "demo-b")
          entry.data.nodes = [
            { ...fixture("summary").body.data.nodes[1], readiness: { "file.read": "ready" } },
          ];
        return send(entry);
      }
      if (path === "/api/admin/monitoring/probes/demo-a") {
        probes++;
        return send(fixture("probes").body);
      }
      if (path === "/api/admin/monitoring/query") {
        const q = request.postDataJSON();
        assert.deepEqual(q.entity_ids, ["demo-a"]);
        history++;
        const data = fixture("history").body.data;
        if (!q.task_ids) {
          if (history === 1) await delay;
          data.series = [
            {
              entity_id: "demo-a",
              metric_key: "cpu.usage",
              points: [
                { bucket: "2026-12-01T00:02:00Z", value: 16 },
                { bucket: "2026-12-01T00:04:00Z", value: 0 },
                {
                  bucket: "2026-12-01T00:06:00Z",
                  value: q.end && Date.parse(q.end) - Date.parse(q.start) > 3600000 ? 32 : 91,
                },
              ],
            },
          ];
        }
        if (q.task_ids) data.series = data.series.filter((s) => s.task_id === q.task_ids[0]);
        return ok(data);
      }
      if (path === "/api/records/load")
        return ok({ records: [{ time: "2026-12-01T01:00:00Z", cpu: 0, ram: 0, disk: 0 }] });
      if (path === "/api/task/ping") return ok([{ id: 7, type: "icmp", clients: ["demo-a"] }]);
      if (path === "/api/records/ping")
        return ok({ records: [{ time: "2026-12-01T01:00:00Z", task_id: 7, client: "demo-a", value: 0 }] });
      errors.push("unexpected: " + path);
      return route.abort();
    });
    await p.goto(origin);
    await p.locator("article").first().waitFor();
    assert.equal(await p.locator("article img").count(), 0);
    assert.match(await p.locator("article").first().innerText(), /0%/);
    await shot("public");
    await p.locator('[data-group="边缘"]').click();
    assert.equal(await p.locator("article").count(), 1);
    await p.locator("#mode").click();
    await p.locator("#search").fill("missing");
    await p.getByText("没有匹配节点").waitFor();
    await p.locator("#search").fill("");
    await p.locator('[data-open="demo-a"]').click();
    await p.locator("summary").click();
    await p.locator(".samples").waitFor();
    assert.equal(history, 0);
    await p.keyboard.press("Escape");
    await p.goto(origin + "/admin/login");
    await p.locator("form").waitFor();
    await shot("login");
    await p.locator("#theme").click();
    await shot("dark");
    await p.locator('[name="username"]').fill("demo");
    for (let i = 0; i < 2; i++) {
      await p.locator('[name="password"]').fill("fixture-only");
      await p.locator('[name="otp"]').fill("012345");
      await p.locator("form button").click();
      if (!i) {
        await p.getByText("用户名、密码或动态验证码有误").waitFor();
        assert.equal(await p.locator('[name="otp"]').inputValue(), "");
        assert.equal(await p.locator('[name="password"]').inputValue(), "");
      }
    }
    await p.waitForURL("**/admin/dashboard");
    assert.ok(seenOTP);
    await p.locator('[data-open="demo-b"]').waitFor();
    assert.equal(await p.locator('#nav a[href*="/access/"]').count(), 0);
    await shot("fleet");
    await p.locator('[data-open="demo-b"]').click();
    await p.getByText("未授予监控读取权限").waitFor();
    assert.equal(history, 0);
    await p.locator("#close").click();
    await p.locator('[data-open="demo-a"]').click();
    await p.getByText("签名密钥不匹配").waitFor();
    assert.equal(await p.locator('#drawer a[href*="terminal"]').count(), 0);
    assert.equal(probes, 0);
    await p.getByLabel("时间范围").selectOption("6");
    await p.getByText(/最近 32/).waitFor();
    release();
    await p.waitForTimeout(50);
    assert.doesNotMatch(await p.locator("#charts").innerText(), /91/);
    await shot("history");
    await p.locator("summary").click();
    await p.getByText("全部失败").waitFor();
    assert.match(await p.locator(".samples").innerText(), /约 0%/);
    await shot("detail");
    await p.getByLabel("拨测任务").selectOption("8");
    await p.getByText(/历史边界/).waitFor();
    revoked = true;
    await p.locator("#close").click();
    await p.locator("#refresh").click();
    await p.getByText("没有访问权限").waitFor();
    assert.equal(await p.locator("[data-open],#nav a,#detail>*").count(), 0);
    await p.locator("#logout").click();
    await p.waitForURL(origin + "/");
    restricted = true;
    await p.reload();
    await p.getByText("此站点需要登录后访问。").waitFor();
    assert.equal(await p.locator("#list").count(), 0);
    await p.close();
    console.log(width, "px: public, login, private, history, scope, logout OK");
  }
  assert.deepEqual(errors, []);
} finally {
  await browser.close();
}
