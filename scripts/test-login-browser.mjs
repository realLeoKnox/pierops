// Run after make frontend with playwright-core and a local Chromium executable.
// No server or real credentials. Route every request inside the test context.
import assert from "node:assert/strict";
import { chromium } from "playwright-core";
import { build } from "../frontend/node_modules/esbuild/lib/main.js";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL("../frontend/", import.meta.url));
const bundle = await build({
  absWorkingDir: root, bundle: true, write: false, outfile: "test.js", jsx: "automatic",
  tsconfig: "tsconfig.app.json", define: { "process.env.NODE_ENV": '"production"' },
  stdin: { resolveDir: root, loader: "tsx", contents: `
    import "@radix-ui/themes/styles.css";
    import { Theme } from "@radix-ui/themes";
    import "./src/i18n/config";
    import "./src/pierops-security";
    import { createRoot } from "react-dom/client";
    import { MemoryRouter } from "react-router-dom";
    import { PublicInfoProvider } from "./src/contexts/PublicInfoContext";
    import Page from "./src/pages/admin/login";
    import Dialog from "./src/components/Login";
    import Restricted from "./src/components/RestrictedLoginDialog";
    const done = () => { document.body.dataset.done = "yes"; };
    const form = location.pathname === "/page" ? <Page/> :
      location.pathname === "/dialog" ? <Dialog autoOpen onLoginSuccess={done}/> :
      <Restricted auth={{password_login_enabled:true, logged_in:false}} onAuthenticated={done}/>;
    createRoot(document.getElementById("root")).render(
      <Theme><MemoryRouter><PublicInfoProvider>{form}</PublicInfoProvider></MemoryRouter></Theme>);
  ` },
});
const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN });
try {
  for (const form of ["page", "dialog", "restricted"]) {
    for (const enabled of [false, true]) {
      const page = await browser.newPage({ locale: "zh-CN", serviceWorkers: "block" });
      page.setDefaultTimeout(5000);
      page.on("pageerror", err => console.error(form, err.message));
      const bodies = [];
      let ok = false;
      await page.route("**/*", async route => {
        const request = route.request();
        const url = new URL(request.url());
        if (url.origin !== "https://login.test") return route.abort();
        if (url.pathname === "/" + form) return route.fulfill({
          contentType: "text/html", body: '<link rel="stylesheet" href="/test.css"><div id="root"></div><script src="/test.js"></script>',
        });
        if (url.pathname === "/test.css") return route.fulfill({
          contentType: "text/css", body: bundle.outputFiles.find(f => f.path.endsWith(".css")).text,
        });
        if (url.pathname === "/test.js") return route.fulfill({
          contentType: "text/javascript", body: bundle.outputFiles.find(f => f.path.endsWith(".js")).text,
        });
        if (url.pathname === "/api/public") return route.fulfill({ json: { data: {} } });
        if (url.pathname === "/api/me") return route.fulfill({ json: { logged_in: ok } });
        if (url.pathname !== "/api/login" || request.method() !== "POST") return route.abort();
        bodies.push(request.postDataJSON());
        ok = !enabled || bodies.at(-1)["2fa_code"] === "012345";
        return route.fulfill(ok ? { json: { status: "success" } } :
          { status: 401, json: { message: "Invalid credentials" } });
      });
      await page.goto("https://login.test/" + form);
      const otp = page.locator('input[name="2fa_code"]');
      await otp.waitFor({ state: "visible" });
      await page.getByText(/PierOps 控制面板/).waitFor();
      await page.getByText(/动态验证码（仅已启用双因素认证时填写）/).waitFor();
      assert.equal(bodies.length, 0);
      await page.locator('input[name="username"]').fill("example");
      await page.locator('input[name="password"]').fill("fixture");
      for (const value of enabled ? ["", "123456", " 012345 "] : [""]) {
        await otp.fill(value);
        await page.locator('form button[type="submit"]').click();
        if (enabled && !value.includes("012345")) {
          await page.getByText(/登录失败，请检查/).waitFor();
          await page.waitForFunction(() => {
            const field = document.querySelector('input[name="2fa_code"]');
            return field && !field.disabled && !field.value;
          });
        }
      }
      await page.waitForFunction(() => document.body.dataset.done === "yes" ||
        !document.querySelector('input[name="2fa_code"]'));
      assert.deepEqual(bodies.map(b => b["2fa_code"]), enabled ? [undefined, "123456", "012345"] : [undefined]);
      assert.ok(bodies.every(b => b.username === "example" && b.password === "fixture"));
      assert.equal(ok, true);
      console.log(form, enabled ? "TOTP" : "password", "PASS");
      await page.close();
    }
  }
} finally {
  await browser.close();
}
