// Standalone offline regression. No request may reach the network.
import { chromium } from "playwright-core";
import { fixture } from "../docs/fixtures/clarity.mjs";
import { readFile } from "node:fs/promises";
import assert from "node:assert/strict";
const html = await readFile(new URL("../frontend/dist/pierops-clarity.html", import.meta.url), "utf8");
const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN });
const host = "https://clarity.invalid";
const issues = [];
async function assertEventually(condition) {
  for (let n = 0; n < 100 && !condition(); n++) await new Promise((resolve) => setTimeout(resolve, 20));
  assert.ok(condition());
}
try {
  for (const width of [1440, 375]) {
    const p = await browser.newPage({ viewport: { width, height: 900 }, serviceWorkers: "block" });
    p.setDefaultTimeout(4000);
    p.on("pageerror", (e) => issues.push(e.stack));
    p.on("console", (m) => {
      if (m.type() === "error" && m.text().includes("Content Security Policy")) issues.push(m.text());
    });
    p.on("dialog", (d) => d.accept());
    const id = "abcdef123456";
    const modules = ["ops", "terminal", "docker", "monitoring"];
    let blocked = true,
      write = true,
      revoked = false,
      prepares = 0,
      ws,
      queries = [],
      sent = [],
      changes = [],
      uploads = [],
      badChunk = false,
      failHistory = false;
    let stall = false,
      releaseChunk,
      releaseLogs,
      holdLogs = false;
    const node = () => {
      const actions = [
        "terminal.open",
        "node.read",
        "file.read",
        "docker.read",
        ...(write ? ["file.write", "docker.write"] : []),
      ];
      const readiness = Object.fromEntries(actions.map((a) => [a, a === "node.read" ? "hub_read" : "ready"]));
      if (blocked) readiness["terminal.open"] = "key_mismatch";
      return { uuid: "demo-a", name: "Atlas", modules, actions, readiness };
    };
    await p.routeWebSocket("**/*", (socket) => {
      ws = socket;
      const url = new URL(socket.url());
      assert.equal(url.origin + url.pathname, "wss://clarity.invalid/api/admin/client/demo-a/terminal");
      queries.push(url.search);
      socket.onMessage((data) =>
        sent.push(typeof data === "string" ? JSON.parse(data).type : data.toString()),
      );
      socket.send(JSON.stringify({ request_id: "resume-demo" }));
      socket.send("waiting for agent");
      socket.send(Buffer.from("Atlas $ "));
    });
    await p.route("**/*", async (route) => {
      const req = route.request(),
        url = new URL(req.url()),
        path = url.pathname;
      assert.equal(url.origin, host);
      assert.ok(!req.url().includes("654321"));
      const send = (json, status = 200) => route.fulfill({ json, status });
      const ok = (data) => send({ status: "success", data });
      const otp = () => assert.equal(req.headers()["x-2fa-code"], "654321");
      if (path === "/admin/dashboard") return route.fulfill({ body: html, contentType: "text/html" });
      if (path === "/favicon.ico") return route.fulfill({ status: 204 });
      if (path === "/api/me") return send(fixture("me").body);
      if (path === "/api/public") return ok({});
      if (path === "/api/admin/dashboard/summary")
        return ok({ role: "operator", modules, nodes: revoked ? [] : [node()] });
      if (path === "/api/admin/access/capabilities") {
        assert.equal(url.search, "?node=demo-a");
        return ok({ role: "operator", nodes: [node()] });
      }
      const sub = path.replace("/api/admin/client/demo-a/", "");
      if (sub === "terminal/prepare") {
        prepares++;
        assert.equal(req.method(), "POST");
        assert.equal(req.postData(), null);
        otp();
        return ok({ prepare_id: "prepare-demo", expires_at: new Date(Date.now() + 30000).toISOString() });
      }
      if (path === "/api/rpc2") {
        const { id, params, method } = req.postDataJSON();
        assert.equal(params.uuid, "demo-a");
        const rpc = (result) => send({ id, jsonrpc: "2.0", result });
        if (method === "admin:fileListRoots") return rpc([{ path: "/demo", is_dir: true }]);
        if (method === "admin:fileList") {
          assert.equal(params.path, "/demo");
          return rpc([
            { name: "info.txt", path: "/demo/info.txt", size: 9 },
            { name: "escape", path: "/other/escape" },
            { name: "link", path: "/demo/link", is_symlink: true },
          ]);
        }
        assert.equal(method, "admin:fileMkdir");
        otp();
        assert.equal(params.path, "/demo/new");
        changes.push(method);
        return rpc({ created: true });
      }
      if (sub === "file/download") {
        assert.equal(url.searchParams.get("path"), "/demo/info.txt");
        return route.fulfill({ body: "<img src=x>" + "z".repeat(70000) });
      }
      if (sub === "file/upload") {
        otp();
        const op = url.searchParams.get("operation");
        uploads.push(op);
        if (op === "init") {
          assert.equal(req.postDataJSON().path, "/demo/sample.txt");
          return ok({ upload_id: "up", next_offset: 0, chunk_size: 1048576, chunk_count: 2 });
        }
        if (op === "chunk") {
          const i = Number(url.searchParams.get("chunk_index"));
          assert.equal(url.searchParams.get("upload_id"), "up");
          assert.equal(req.postDataBuffer().length, i === 0 ? 1048576 : 1);
          if (stall) {
            await new Promise((resolve) => {
              releaseChunk = resolve;
            });
            return route.abort().catch(() => {});
          }
          return ok({ received: true, chunk_index: i, next_offset: badChunk ? 0 : 1048576 + i });
        }
        assert.equal(req.postDataJSON().upload_id, "up");
        if (op === "merge") return ok({ complete: true });
        if (op === "cancel") return ok({ cancelled: true });
      }
      if (sub === "docker/info")
        return ok({ engine_version: "27", containers_running: 1, containers_total: 1, images: 1 });
      if (sub === "docker/containers")
        return ok([{ short_id: id, names: ["atlas-web"], image: "web:1", state: "running" }]);
      const container = "docker/containers/" + id;
      if (sub === container) return ok({ id, state: "running", env: ["NOT_FOR_UI"] });
      if (sub === container + "/stats") return ok({ id, cpu_percent: 0, pids: 4, memory_usage: 123 });
      if (sub === container + "/logs" && holdLogs) {
        await new Promise((resolve) => {
          releaseLogs = resolve;
        });
        return ok({ id, output: "STALE" }).catch(() => {});
      }
      if (sub === container + "/logs") return ok({ id, output: "<img src=x> ready", truncated: true });
      if (sub === container + "/restart") {
        otp();
        assert.deepEqual(req.postDataJSON(), { reason: "demo", confirm: id, timeout: 10 });
        changes.push("restart");
        return ok({ id, action: "restart", status: "ok" });
      }
      if (path === "/api/admin/monitoring/probes/demo-a") return send(fixture("probes").body);
      if (path === "/api/admin/monitoring/query") {
        assert.deepEqual(req.postDataJSON().task_ids, [7, 8]);
        assert.deepEqual(req.postDataJSON().entity_ids, ["demo-a"]);
        if (failHistory) return send({ status: "error" }, 403);
        return send(fixture("history").body);
      }
      issues.push(path);
      return route.abort();
    });
    const goto = (view, n = "demo-a") => p.goto(host + "/admin/dashboard?view=" + view + "&node=" + n);
    const btn = (name) => p.getByRole("button", { name, exact: true });
    const code = () => p.getByLabel("动态验证码").fill("654321");
    const wait = (text) => p.locator("#tool").getByText(text).first().waitFor();
    async function shot(key) {
      assert.ok(!(await p.locator("header").textContent()).includes("$" + "{heading}"));
      assert.ok(
        await p.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
        key + " overflow",
      );
      if (process.env.CLARITY_SHOTS)
        await p.screenshot({ path: process.env.CLARITY_SHOTS + "/" + key + "-" + width + ".png" });
    }
    await goto("terminal", "other");
    await wait("指定节点不可用");
    await goto("terminal");
    await wait("签名密钥不匹配");
    assert.equal(prepares, 0);
    blocked = false;
    await p.locator("#refresh").click();
    await code();
    await btn("连接终端").click();
    await wait("已连接 · 录制中");
    await p.keyboard.type("x");
    await shot("terminal");
    await ws.close();
    await btn("恢复会话").click();
    await wait("已连接 · 录制中");
    await btn("结束会话").click();
    await wait("本地连接已关闭");
    assert.equal(prepares, 1);
    assert.deepEqual(queries, ["?prepare_id=prepare-demo", "?request_id=resume-demo"]);
    assert.ok(sent.includes("resize") && sent.includes("x") && sent.includes("close"), sent.join(","));
    await goto("files");
    await btn("▸ /demo").click();
    await btn("info.txt").click();
    assert.doesNotMatch(await p.locator(".inventory").innerText(), /escape|link/);
    await btn("文本预览").click();
    await wait("已截断至");
    assert.equal(await p.locator(".desk img").count(), 0);
    await shot("files");
    const name = p.getByPlaceholder("新名称（当前目录）");
    await name.fill("../outside");
    await btn("新建目录").click();
    await wait("请核对名称");
    assert.deepEqual(changes, []);
    await name.fill("new");
    await code();
    await btn("新建目录").click();
    await wait("操作完成");
    for (const bad of [false, true, "cancel"]) {
      stall = bad === "cancel";
      badChunk = bad;
      await p
        .getByLabel("选择文件")
        .setInputFiles({ name: "sample.txt", mimeType: "text/plain", buffer: Buffer.alloc(1048577, 97) });
      await code();
      await btn("上传文件").click();
      if (stall) {
        await assertEventually(() => Boolean(releaseChunk));
        await btn("取消上传").click();
      }
      await wait(bad ? "Hub 已取消上传会话" : "操作完成");
      if (stall) releaseChunk();
    }
    assert.deepEqual(uploads, [
      "init",
      "chunk",
      "chunk",
      "merge",
      "init",
      "chunk",
      "cancel",
      "init",
      "chunk",
      "cancel",
    ]);
    await goto("docker");
    await wait("atlas-web");
    holdLogs = true;
    await p.locator(".inventory button").click();
    await assertEventually(() => Boolean(releaseLogs));
    holdLogs = false;
    await btn("刷新清单").click();
    await wait("atlas-web");
    releaseLogs();
    assert.equal(await p.locator(".inspect").innerText(), "");
    await p.locator(".inventory button").click();
    await wait("已截断");
    assert.doesNotMatch(await p.locator(".desk").innerText(), /NOT_FOR_UI/);
    assert.equal(await p.locator(".desk img").count(), 0);
    await shot("docker");
    assert.doesNotMatch(await p.locator(".inspect").innerText(), /STALE/);
    await btn("重启").click();
    await wait("请准确输入");
    assert.deepEqual(changes, ["admin:fileMkdir"]);
    await p.getByPlaceholder("输入容器 ID 确认").fill(id);
    await p.getByPlaceholder("操作原因").fill("demo");
    await code();
    await btn("重启").click();
    await wait("重启完成");
    assert.deepEqual(changes, ["admin:fileMkdir", "restart"]);
    write = false;
    await goto("docker");
    await p.locator(".inventory button").click();
    await wait("已截断");
    assert.equal(await btn("重启").count(), 0);
    await goto("files");
    await btn("▸ /demo").click();
    await wait("info.txt");
    assert.equal(await btn("上传文件").count(), 0);
    await goto("probes");
    await wait("历史边界");
    await wait("全部失败");
    await wait("约 0%");
    await shot("probes");
    failHistory = true;
    await p.getByLabel("拨测时段").selectOption("24");
    await wait("没有访问权限");
    assert.equal(await p.locator("#tool article").count(), 0);
    revoked = true;
    await p.locator("#refresh").click();
    await wait("指定节点不可用");
    await p.close();
    console.log(width + " px: WebSSH, files, Docker, probes and permissions OK");
  }
  assert.deepEqual(issues, []);
} finally {
  await browser.close();
}
