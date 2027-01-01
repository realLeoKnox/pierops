import { $, api, esc, dashboard, reason } from "./common.js";
import { readiness, probeChart, tasksFor, commands, link, paths } from "./detail.js";
import { replaceRequest } from "./controls.js";
import { terminal } from "./terminal.js";
import { files } from "./files.js";
import { docker } from "./docker.js";

import { fabric } from "./fabric.js";
import { identity, enrollment } from "./identity.js";
import { access } from "./access.js";
import { audit } from "./audit.js";
import { manager } from "./manage.js";
import { health } from "./health.js";
import { account, settings } from "./settings.js";
export function hasScreen(data, key) {
  if (key === "ops") return data.modules.includes(key) && data.nodes.some(commands);
  const required = ["alerts", "fabric-health"].includes(key) ? "fabric" : key;
  return data.modules.includes(required) && (["account", "fabric"].includes(key) || data.role === "owner");
}
const screens = new Map(
  Object.entries({
    "fabric-health": health,
    alerts: health,
    account,
    settings,
    fabric,
    identity,
    enrollment,
    access,
    audit,
  }),
);
const modules = new Map([
  ["terminal", ["terminal.open", "terminal", terminal]],
  ["files", ["file.read", "ops", files]],
  ["docker", ["docker.read", "docker", docker]],
  ["probes", ["node.read", "monitoring", probes]],
]);
const query = new URLSearchParams(location.search);
const requested = query.get("view");
export const view =
  location.pathname === dashboard &&
  (requested === "workspace" || modules.has(requested) || screens.has(requested))
    ? requested
    : null;
function allowed(node, key) {
  const [action, mod] = modules.get(key);
  return node.modules.includes(mod) && node.actions.includes(action);
}
export const toolsFor = (nodes) => [...modules.keys()].filter((k) => nodes.some((n) => allowed(n, k)));
let lifetime,
  fingerprint,
  selected = query.get("node");
export function clearTool() {
  lifetime?.abort();
  fingerprint = null;
  $("#tool")?.replaceChildren();
}
export async function mount(data, signal) {
  if (screens.has(view)) {
    const permitted = hasScreen(data, view);
    const scope = data.nodes.filter((n) => view !== "fabric" || n.actions.includes("network.read"));
    if (!permitted || (view === "fabric" && selected != null && !scope.some((n) => n.uuid === selected))) {
      clearTool();
      $("#tool").textContent = "该模块或指定节点不可用。";
      return;
    }
    const key = JSON.stringify([
      view,
      data.role,
      ["access", "fabric"].includes(view) ? scope.map((n) => [n.uuid, n.name, n.actions]) : null,
    ]);
    if (fingerprint !== key) {
      clearTool();
      lifetime = new AbortController();
      fingerprint = key;
      manager($("#tool"), screens.get(view), {
        view,
        signal: lifetime.signal,
        nodes: scope,
        owner: data.role === "owner",
        selected,
      });
    }
    return;
  }
  const list = data.nodes.filter((n) => (view === "workspace" ? toolsFor([n]).length : allowed(n, view)));
  const id = (selected ??= list[0]?.uuid);
  const root = $("#tool");
  if (!list.some((n) => n.uuid === id)) {
    clearTool();
    root.textContent = "指定节点不可用或未获授权，请从节点总览重新选择。";
    return;
  }
  const caps = await api("/api/admin/access/capabilities?node=" + encodeURIComponent(id), { signal });
  if (signal.aborted) return;
  const node = caps.nodes.find((n) => n.uuid === id);
  if (!node || caps.role !== data.role || (view !== "workspace" && !allowed(node, view)))
    throw Object.assign(Error(), { status: 403 });
  const [action, , start] = modules.get(view) ?? [];
  const can = (a) =>
    node.actions.includes(a) && node.readiness?.[a] === (a === "node.read" ? "hub_read" : "ready");
  const key = JSON.stringify([node.uuid, node.modules, node.actions, node.readiness, data.role]);
  if (key !== fingerprint) {
    clearTool();
    lifetime = new AbortController();
    fingerprint = key;
    root.innerHTML =
      '<div class="links scope"><label>来源节点　<select aria-label="来源节点"></select></label><span></span><a href="/admin/dashboard">返回总览</a></div><section class="panel desk"></section>';
    const desk = root.querySelector(".desk");
    root.querySelector("span").textContent = readiness[node.readiness?.[action]] || "状态未知";
    root.querySelector("select").onchange = (e) => location.assign(link(view, e.target.value));
    if (view === "workspace") {
      root.querySelector("span").textContent = "独立会话 · 不共享输入";
      split(desk, node, can, lifetime.signal);
    } else if (can(action))
      start(desk, {
        node,
        can,
        signal: lifetime.signal,
        base: "/api/admin/client/" + encodeURIComponent(id),
      });
    else desk.textContent = "当前能力未就绪，请检查节点策略和连接。";
  }
  const selector = root.querySelector("select");
  selector.replaceChildren(...list.map((n) => new Option(n.name || n.uuid, n.uuid, false, n.uuid === id)));
}
async function probes(root, { node, signal }) {
  root.innerHTML =
    "<h2>定时拨测 · " +
    esc(node.name || node.uuid) +
    '</h2><p>按任务对比延迟和丢包。协议为任务当前配置，仅查询已有采样。</p><div class="links"><select aria-label="拨测时段"><option value="1">近 1 小时</option><option value="24">近 24 小时</option><option value="168">近 7 天</option></select><button>上一页</button><button>下一页</button><button>更新曲线</button></div><p role="status">读取任务…</p><div class="grid"></div>';
  const hours = root.querySelector("select"),
    output = root.querySelector(".grid"),
    notice = root.querySelector("[role=status]");
  const [prev, next, reload] = root.querySelectorAll("button");
  prev.disabled = next.disabled = reload.disabled = true;
  try {
    const tasks = await tasksFor(node, signal);
    if (signal.aborted) return;
    if (!tasks.length) {
      notice.textContent = "此节点暂无拨测任务";
      return;
    }
    const begin = replaceRequest(signal);
    let offset = 0;
    async function load() {
      const scope = begin(),
        page = tasks.slice(offset, offset + 8);
      output.replaceChildren();
      prev.disabled = offset === 0;
      next.disabled = offset + 8 >= tasks.length;
      reload.disabled = false;
      notice.textContent = "读取历史…";
      try {
        const now = new Date();
        const body = {
          entity_ids: [node.uuid],
          task_ids: page.map((t) => t.task_id),
          start: new Date(+now - hours.value * 3600000).toISOString(),
          end: now.toISOString(),
          max_points: 120,
        };
        const result = await api("/api/admin/monitoring/query", { body, signal: scope });
        if (scope.aborted) return;
        output.innerHTML = page
          .map((t) => {
            const s = result.series.find(
              (item) =>
                item.task_id === t.task_id &&
                item.entity_id === node.uuid &&
                item.metric_key === "ping.latency_ms",
            );
            if (!s || s.current_protocol !== t.current_protocol)
              throw Object.assign(Error(), { status: 409 });
            return (
              '<article class="panel"><h3>#' +
              esc(t.task_id) +
              " · " +
              esc(s.current_protocol) +
              "</h3>" +
              probeChart(s.points, result.interval_ms, s.history_after) +
              "</article>"
            );
          })
          .join("");
        notice.textContent = offset + 1 + "–" + (offset + page.length) + " / " + tasks.length + " 项任务";
      } catch (e) {
        if (!scope.aborted) notice.textContent = reason(e);
      }
    }
    prev.onclick = () => {
      offset -= 8;
      load();
    };
    next.onclick = () => {
      offset += 8;
      load();
    };
    reload.onclick = hours.onchange = load;
    load();
  } catch (e) {
    if (!signal.aborted) notice.textContent = reason(e);
  }
}

// Panels share one authorized node but each owns its request and session lifetime.
function split(root, node, can, signal) {
  const available = toolsFor([node]);
  root.classList.add("multi");
  root.innerHTML =
    '<div class="links"><button aria-pressed="false">上下排列</button><button>添加面板</button><button>全屏</button></div><div class="panes"></div>';
  const [layout, add, full] = root.querySelectorAll("button"),
    container = root.querySelector(".panes");
  layout.onclick = () => layout.setAttribute("aria-pressed", String(container.classList.toggle("vertical")));
  if (!document.fullscreenEnabled) full.hidden = true;
  full.onclick = async () => {
    try {
      if (document.fullscreenElement) await document.exitFullscreen();
      else await root.requestFullscreen();
    } catch {
      full.textContent = "全屏不可用";
    }
  };
  document.addEventListener(
    "fullscreenchange",
    () => (full.textContent = document.fullscreenElement ? "退出全屏" : "全屏"),
    { signal },
  );
  function create(key) {
    if (!key || container.children.length >= 2) return;
    const pane = document.createElement("section");
    pane.className = "panel";
    pane.innerHTML =
      '<div class="links"><select aria-label="面板工具"></select><a target="_blank" rel="noopener">独立打开 ↗</a><button>关闭面板</button></div>';
    container.append(pane);
    const chooser = pane.querySelector("select");
    for (const k of available) chooser.add(new Option(paths[k], k, false, k === key));
    let current, content;
    function dispose() {
      current?.abort();
      content?.remove();
    }
    chooser.onchange = () => {
      dispose();
      current = new AbortController();
      const active = chooser.value;
      const [action, , start] = modules.get(active);
      pane.querySelector("a").href = link(active, node.uuid);
      content = document.createElement("div");
      pane.append(content);
      if (can(action))
        start(content, {
          node,
          can,
          signal: AbortSignal.any([current.signal, signal]),
          base: "/api/admin/client/" + encodeURIComponent(node.uuid),
        });
      else content.textContent = readiness[node.readiness?.[action]] || "能力未就绪";
    };
    pane.querySelector("button").onclick = () => {
      dispose();
      pane.remove();
      add.disabled = false;
    };
    add.disabled = container.children.length >= 2;
    chooser.onchange();
  }
  add.onclick = () =>
    create(available.find((k) => k !== container.querySelector("select")?.value) || available[0]);
  create(available[0]);
  create(available[1]);
}
