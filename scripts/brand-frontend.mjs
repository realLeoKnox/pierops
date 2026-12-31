import { patchTerminal, patchTerminalSelector } from "./frontend-terminal.mjs";
import { prepareLogin } from "./frontend-login.mjs";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const projectDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const frontendDir = path.join(projectDir, "frontend");
const replacements = [
  ["Komari Monitor", "PierOps"],
  ["A simple server monitor tool.", "A lightweight operations platform."],
  ["A simple server monitor tool", "A lightweight operations platform"],
];

for (const relativePath of ["index.html", "vite.config.ts"]) {
  const filePath = path.join(frontendDir, relativePath);
  let source = fs.readFileSync(filePath, "utf8");
  for (const [before, after] of replacements) {
    source = source.replaceAll(before, after);
  }
  fs.writeFileSync(filePath, source);
}


// Security compatibility layer is maintained locally, not in fetched upstream.
const securityPath = path.join(frontendDir, "src/pierops-security.ts");
fs.copyFileSync(path.join(projectDir, "scripts/frontend-security.ts"), securityPath);
const entryPath = path.join(frontendDir, "src/main.tsx");
let entrySource = fs.readFileSync(entryPath, "utf8");
if (!entrySource.includes('import "./pierops-security";')) {
  fs.writeFileSync(entryPath, 'import "./pierops-security";\n' + entrySource);
}
const panelPath = path.join(frontendDir, "src/components/admin/AdminPanelBar.tsx");
let panelSource = fs.readFileSync(panelPath, "utf8");
panelSource = panelSource.replace('window.open("/api/logout", "_self");',
  'void fetch("/api/logout", { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" }, body: "{}" }).then((response) => { if (response.ok) window.location.assign("/"); else window.alert("Logout failed"); });');
fs.writeFileSync(panelPath, panelSource);

prepareLogin(frontendDir);

const terminalPath = path.join(frontendDir, "src/pages/terminal/TerminalSession.tsx");
fs.writeFileSync(terminalPath, patchTerminal(fs.readFileSync(terminalPath, "utf8")));
const selectorPath = path.join(frontendDir, "src/pages/terminal/useTerminalPage.ts");
fs.writeFileSync(selectorPath, patchTerminalSelector(fs.readFileSync(selectorPath, "utf8")));
