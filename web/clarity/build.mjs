// Uses the exact esbuild installed by the locked upstream npm ci.
import { build } from "../../frontend/node_modules/esbuild/lib/main.js";
import { readFile, writeFile } from "node:fs/promises";
import { createHash } from "node:crypto";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL(".", import.meta.url));
const bundle = await build({
  absWorkingDir: root,
  entryPoints: ["main.js"],
  write: false,
  bundle: true,
  loader: { ".svg": "text" },
  target: "es2022",
  minify: true,
  format: "iife",
});
const licenses = await Promise.all(
  ["xterm", "addon-fit"].map((name) =>
    readFile(new URL("../../frontend/node_modules/@xterm/" + name + "/LICENSE", import.meta.url), "utf8"),
  ),
);
const js = "/*!\n" + licenses.join("\n").replaceAll("*/", "* /") + "\n*/\n" + bundle.outputFiles[0].text;
const css =
  (await readFile(
    new URL("../../frontend/node_modules/@xterm/xterm/css/xterm.css", import.meta.url),
    "utf8",
  )) + (await readFile(new URL("style.css", import.meta.url), "utf8"));
if (/<\/script/i.test(js) || /<\/style/i.test(css)) throw Error("Unsafe inline asset");
const digest = createHash("sha256").update(js).digest("base64");
const html = `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'sha256-${digest}'; style-src 'unsafe-inline'; connect-src 'self'; img-src 'self'; form-action 'self'; base-uri 'none'">
<meta name="referrer" content="no-referrer"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>PierOps · 栈桥</title><style>${css}</style></head>
<body><main id="app" aria-busy="true">正在连接 PierOps…</main><script>${js}</script></body></html>`;
await writeFile(process.argv[2], html);
