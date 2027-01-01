// Input comes exclusively from TestClarityBrowserContract's isolated router.
import { chromium } from "playwright-core";
import { readFile } from "node:fs/promises";
import assert from "node:assert/strict";
let input = "";
for await (const chunk of process.stdin) input += chunk;
const routes = JSON.parse(input);
const html = await readFile(new URL("../frontend/dist/pierops-clarity.html", import.meta.url), "utf8");
const host = "https://clarity.invalid";
const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN });
try {
  const page = await browser.newPage({ serviceWorkers: "block" });
  page.setDefaultTimeout(2800);
  const failures = [],
    seen = new Set();
  page.on("pageerror", (e) => failures.push(e.name));
  await page.route("**/*", (route) => {
    const req = route.request(),
      u = new URL(req.url()),
      key = u.pathname + u.search;
    if (req.method() === "GET" && u.origin === host) {
      if (req.isNavigationRequest() && u.pathname === "/admin/dashboard")
        return route.fulfill({ contentType: "text/html", body: html });
      if (Object.hasOwn(routes, key)) {
        seen.add(key);
        return route.fulfill({ json: routes[key] });
      }
    }
    failures.push(u.pathname);
    return route.abort();
  });
  const tool = page.locator("#tool");
  async function open(view, label) {
    await page.goto(host + "/admin/dashboard?view=" + view);
    await tool.getByText(label, { exact: false }).first().waitFor();
    assert.deepEqual(failures, []);
  }
  await open("settings", "站点信息");
  await open("account", "双因素认证");
  await tool.getByText("读取会话").click();
  await tool
    .getByText(/当前会话/)
    .first()
    .waitFor();
  await open("access", "节点级授权");
  await tool.getByLabel("账户", { exact: true }).selectOption("operator");
  await tool.locator(".editor form").waitFor();
  await open("identity", "选择节点查看证书");
  await open("enrollment", "首次注册");
  await open("audit", "导出 JSON");
  await tool.getByText("终端录制", { exact: true }).click();
  await tool.locator(".paging button").first().waitFor();
  await open("fabric", "预览网络计划");
  await tool.getByText("预览网络计划").click();
  await tool.getByText(/计划尚未就绪/).waitFor();
  await open("fabric-health", "查看快照");
  await tool.getByText("查看快照").click();
  await tool.getByText("未采样").first().waitFor();
  await open("alerts", "确认只记录");
  assert.deepEqual(
    Object.keys(routes).filter((path) => !seen.has(path)),
    [],
  );
  assert.deepEqual(failures, []);
} finally {
  await browser.close();
}
