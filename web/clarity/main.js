import {
  app,
  $,
  api,
  esc,
  fmt,
  pct,
  rate,
  gib,
  time,
  reason,
  themeButton,
  setupTheme,
  brand,
  dashboard,
} from "./common.js";
import { hasScreen, view, mount, clearTool, toolsFor } from "./workspace.js";
import { login } from "./login.js";
import { metrics, detail, paths, link } from "./detail.js";

const privateView = location.pathname === dashboard;
const live = new AbortController();
let controller,
  timer,
  drawer,
  generation = 0;
let nodes = [],
  group = "",
  table = privateView;
const size = (value) => String(value).padStart(2, "0");
const status = (n) => (n.online == null ? "待确认" : n.online ? "在线" : "离线");
const badge = (n) =>
  `<span class="badge ${n.online == null ? "unknown" : n.online ? "ok" : "off"}">●　${status(n)}</span>`;
const tools = `${themeButton}<button id="refresh">刷新</button>`;
const logout = '<button id="logout">退出登录</button>';

function summary() {
  const online = nodes.filter((n) => n.online);
  const measured = online.filter((n) => Date.parse(n.updated_at) > 0);
  const values = measured.filter((n) => Number.isFinite(n.cpu_usage));
  const sum = (fn) => measured.reduce((v, n) => v + fn(n), 0);
  const cards = privateView
    ? [
        ["受管节点", size(nodes.length), "当前权限范围"],
        ["在线节点", size(online.length), "按有效连接与心跳"],
        ["离线节点", size(nodes.length - online.length), "等待重新连接"],
        ["监控采样", size(measured.length), "在线且有可见采样"],
      ]
    : [
        [
          "在线节点",
          nodes.some((n) => n.online == null) ? "—" : size(online.length) + " / " + size(nodes.length),
          "公开节点",
        ],
        [
          "平均 CPU",
          pct(values.length ? values.reduce((v, n) => v + n.cpu_usage, 0) / values.length : null),
          values.length + " 个在线样本",
        ],
        [
          "总内存分配",
          gib(measured.length ? sum((n) => n.mem_total) : null),
          measured.length ? "已用 " + gib(sum((n) => n.mem_used)) : "暂无在线采样",
        ],
        [
          "实时网络流量",
          rate(measured.length ? sum((n) => n.net_up + n.net_down) : null),
          "在线节点收发合计",
        ],
      ];
  $("#stats").innerHTML = cards
    .map(([key, val, hint]) => `<div>${key}<strong>${val}</strong>${hint}</div>`)
    .join("");
}
function render() {
  const search = $("#search").value.toLowerCase().trim();
  const groups = new Map();
  for (const n of nodes) if (n.group) groups.set(n.group, (groups.get(n.group) || 0) + 1);
  if (!groups.has(group)) group = "";
  $("#groups").innerHTML = [["", nodes.length], ...groups]
    .map(
      ([g, count]) =>
        `<button data-group="${esc(g)}" aria-pressed="${g === group}">${esc(g || "全部")} ${count}</button>`,
    )
    .join("");
  const shown = nodes.filter(
    (n) =>
      (!group || n.group === group) &&
      [n.name, n.region, n.group, n.os, n.arch].join(" ").toLowerCase().includes(search),
  );
  const rows = shown
    .map((n) => {
      const [cpu, ram, disk] = metrics(n);
      const name = esc(n.name || n.uuid);
      const open = `<button data-open="${esc(n.uuid)}" aria-label="查看 ${name} 详情">查看详情 →</button>`;
      if (table)
        return `<tr><td><b>${name}</b></td><td>${esc(n.region || "—")}</td><td>${esc(n.arch || "—")}</td><td>${pct(cpu)}</td><td>${pct(ram)}</td><td>${pct(disk)}</td><td>${time(n.updated_at)}</td><td>${badge(n)}</td><td>${open}</td></tr>`;
      const bars = [cpu, ram, disk]
        .map(
          (v, i) =>
            `<div class="meter">${["CPU", "内存", "磁盘"][i]}<span><i style="width:${Number.isFinite(v) ? Math.max(0, Math.min(v, 100)) : 0}%"></i></span><b>${pct(v)}</b></div>`,
        )
        .join("");
      return `<article class="panel"><footer><h2>${name}</h2><small>${esc(n.region || "")}</small></footer>
      <p>${esc([n.os, n.arch].filter(Boolean).join(" · ") || "—")}</p>
      <div class="meta">${badge(n)} <span>${n.cpu_cores ? fmt(n.cpu_cores) + " vCPU  ·  " : ""}${gib(n.mem_total)} 内存</span></div>
      ${privateView && !n.actions.includes("node.read") ? "<p>未授予监控读取</p>" : bars}
      <footer class="bottom"><span>收发速率<b>${rate(n.net_up + n.net_down)}</b></span>${open}</footer></article>`;
    })
    .join("");
  $("#list").innerHTML = !shown.length
    ? `<p class="empty">${nodes.length ? "没有匹配节点" : "暂无可见节点"}</p>`
    : table
      ? `<div class="panel scroll"><table><thead><tr>${["节点", "区域", "架构", "CPU", "内存", "磁盘", "采样时间", "状态", "详情"].map((t) => "<th>" + t + "</th>").join("")}</tr></thead><tbody>${rows}</tbody></table></div>`
      : `<div class="grid">${rows}</div>`;
  $("#mode").textContent = table ? "卡片" : "表格";
}
function openDetail(id) {
  const node = nodes.find((n) => n.uuid === id);
  drawer?.abort();
  drawer = new AbortController();
  if (!node) $("#detail").textContent = "指定节点不可见";
  else detail($("#detail"), node, privateView, drawer.signal);
  $("#drawer").showModal();
}
function closeDetail() {
  drawer?.abort();
  $("#detail")?.replaceChildren();
  $("#drawer")?.close();
}
function publicReports(signal) {
  return new Promise((resolve, reject) => {
    const socket = new WebSocket(
      (location.protocol === "https:" ? "wss" : "ws") + "://" + location.host + "/api/clients",
    );
    const timeout = setTimeout(fail, 8000);
    function end() {
      clearTimeout(timeout);
      signal.removeEventListener("abort", fail);
      socket.onclose = socket.onerror = null;
      socket.close();
    }
    function fail() {
      end();
      reject(Error());
    }
    signal.addEventListener("abort", fail, { once: true });
    socket.onopen = () => socket.send("get");
    socket.onclose = socket.onerror = fail;
    socket.onmessage = (e) => {
      try {
        const result = JSON.parse(e.data);
        if (result.status !== "success" || !Array.isArray(result.data.online)) throw Error();
        end();
        resolve(result.data);
      } catch {
        fail();
      }
    };
  });
}
function project(n, snapshot) {
  const report = snapshot?.data?.[n.uuid];
  const base = {
    uuid: n.uuid,
    name: n.name,
    group: n.group,
    region: n.region,
    arch: n.arch,
    os: n.os,
    cpu_cores: n.cpu_cores,
    mem_total: n.mem_total,
    disk_total: n.disk_total,
    online: snapshot?.online.includes(n.uuid),
  };
  if (!(Date.parse(report?.updated_at) > 0)) return base;
  // CPU usage has omitempty on the wire. Only a dated report establishes a sample.
  return {
    ...base,
    updated_at: report.updated_at,
    cpu_usage: report.cpu?.usage ?? 0,
    mem_used: report.ram.used,
    mem_total: report.ram.total || n.mem_total,
    disk_total: report.disk.total || n.disk_total,
    disk_used: report.disk.used,
    net_up: report.network.up,
    net_down: report.network.down,
  };
}
function navigation(data) {
  const nav = document.createElement("nav");
  nav.innerHTML = '<a class="active" href="/admin/dashboard">▦　节点总览</a>';
  if (view) nav.firstChild.classList.remove("active");
  const tools = toolsFor(data.nodes);
  if (tools.length) tools.unshift("workspace");
  for (const key of tools)
    nav.innerHTML +=
      '<a class="' + (key === view ? "active" : "") + '" href="' + link(key) + '">' + paths[key] + "</a>";
  for (const key of [
    "fabric",
    "fabric-health",
    "alerts",
    "ops",
    "identity",
    "enrollment",
    "access",
    "audit",
    "account",
    "settings",
  ]) {
    const icons = {
      fabric: "◇",
      "fabric-health": "◉",
      alerts: "△",
      account: "◎",
      settings: "⚙",
      ops: "▱",
      identity: "◎",
      enrollment: "⊕",
      access: "◈",
      audit: "≡",
    };
    if (hasScreen(data, key))
      nav.innerHTML += `<a class="${view === key ? "active" : ""}" href="${link(key)}"><span><i>${icons[key]}</i>${paths[key]}</span>${key === "ops" ? "↗" : ""}</a>`;
  }

  nav.querySelector(".active")?.setAttribute("aria-current", "page");
  const current = $("#nav");
  nav.id = "nav";
  if (!current.isEqualNode(nav)) current.replaceChildren(...nav.childNodes);
  $("#role").textContent = data.role;
}
let initial = true;
async function refresh() {
  clearTimeout(timer);
  controller?.abort();
  const version = ++generation;
  controller = new AbortController();
  const signal = controller.signal;
  $("#notice").textContent = "正在更新…";
  try {
    if (privateView) {
      const [me, data] = await Promise.all([
        api("/api/me", { raw: true, signal }),
        api("/api/admin/dashboard/summary", { signal }),
      ]);
      if (version !== generation) return;
      if (!me.logged_in || me.uuid !== account) {
        stop();
        app.replaceChildren();
        return location.reload();
      }
      if (me.access_role !== data.role) throw Error();
      if (
        nodes.length &&
        JSON.stringify(nodes.map((n) => [n.uuid, n.actions])) !==
          JSON.stringify(data.nodes.map((n) => [n.uuid, n.actions]))
      )
        closeDetail();
      nodes = data.nodes;
      navigation(data);
      if (view) {
        await mount(data, signal);
        if (version === generation)
          $("#notice").textContent = "权限更新于 " + new Date().toLocaleTimeString("zh-CN");
        initial = false;
        return;
      }
    } else {
      const [list, snapshot] = await Promise.all([
        api("/api/nodes", { signal }),
        publicReports(signal).catch(() => null),
      ]);
      if (version !== generation) return;
      const visible = new Set(list.map((n) => n.uuid));
      if (nodes.some((old) => !visible.has(old.uuid))) closeDetail();
      nodes = list.map((n) => project(n, snapshot));
      if (!snapshot) $("#notice").textContent = "实时状态不可用";
    }
    summary();
    render();
    if ($("#notice").textContent === "正在更新…")
      $("#notice").textContent =
        nodes.filter((n) => n.online).length +
        " / " +
        nodes.length +
        " 在线 · 更新于 " +
        new Date().toLocaleTimeString("zh-CN");
    const requested = new URLSearchParams(location.search).get("node");
    if (initial && requested) openDetail(requested);
    initial = false;
  } catch (e) {
    if (version !== generation) return;
    controller.abort();
    nodes = [];
    clearTool();
    closeDetail();
    $("#stats").replaceChildren();
    if (privateView) $("#nav").replaceChildren();
    render();
    $("#notice").textContent = reason(e);
    if (e.status === 401) location.replace("/admin/login");
  } finally {
    if (version === generation && !document.hidden) timer = setTimeout(refresh, 15000);
  }
}
let account;
function fleet(me, settings) {
  account = me.uuid;
  const heading = privateView ? paths[view] || "节点总览" : "基础设施状态";
  document.title = heading + " · PierOps";
  app.innerHTML = `${privateView ? `<aside>${brand}<small>工作台</small><nav id="nav"></nav><div class="account">${esc(me.username)}<strong id="role"></strong></div></aside>` : ""}
  <div class="${privateView ? "workspace" : "public"}">
    <header>${privateView ? '<button id="menu" aria-controls="nav" aria-expanded="false" aria-label="切换导航">☰</button><b>工作台 / ' + heading + "</b>" : brand}
    <div class="links">${tools}${privateView ? '<a class="btn" href="/">公开状态</a>' + logout : me.logged_in ? '<a class="primary btn" href="/admin/dashboard">管理工作台</a>' : '<a class="primary btn" href="/admin/login">登录工作台</a>'}</div></header>
    <div class="frame"><small>${privateView ? "WORKSPACE / " + (view || "fleet").toUpperCase() : "INFRASTRUCTURE / LIVE OVERVIEW"}</small>
    <div class="heading"><h1>${heading}</h1><span role="status" id="notice"></span></div>
    <div id="tool"></div><div ${view ? "hidden" : ""}><p>${privateView ? "查看授权节点、资源指标与最近采样。" : "查看公开节点的在线状态与资源使用情况。"}</p>
    <div class="stats" id="stats"></div>
    <div class="filters"><div id="groups"></div><div class="links"><input type="search" id="search" aria-label="搜索节点" placeholder="搜索名称、区域或系统"><button id="mode"></button></div></div>
    <div id="list"></div></div></div>
  </div><dialog id="drawer"><button id="close">关闭 ×</button><div id="detail"></div></dialog>`;
  if (!privateView) {
    if (settings.sitename) {
      $(".heading h1").textContent = settings.sitename;
      document.title = settings.sitename + " · PierOps";
    }
    if (settings.description) $("#tool + div > p").textContent = settings.description;
  }
  setupTheme();
  $("#mode").onclick = () => {
    table = !table;
    render();
  };
  $("#search").oninput = render;
  $("#groups").onclick = (e) => {
    if (e.target.hasAttribute("data-group")) {
      group = e.target.dataset.group;
      render();
    }
  };
  $("#list").onclick = (e) => {
    if (e.target.dataset.open) openDetail(e.target.dataset.open);
  };
  $("#refresh").onclick = refresh;
  $("#close").onclick = closeDetail;
  $("#drawer").onclose = () => {
    if (!$("#drawer").open) closeDetail();
  };
  if (privateView) {
    $("aside .brand small").textContent = "Clarity 工作台";
    const menu = $("#menu"),
      aside = $("aside");
    function toggle(open) {
      aside.classList.toggle("shown", open);
      menu.setAttribute("aria-expanded", String(open));
      if (open) (aside.querySelector("a[aria-current]") || aside.querySelector("a"))?.focus();
    }
    menu.onclick = () => toggle(!aside.classList.contains("shown"));
    document.addEventListener(
      "keydown",
      (e) => {
        if (e.key === "Escape" && aside.classList.contains("shown")) {
          toggle(false);
          menu.focus();
        }
      },
      { signal: live.signal },
    );
    document.addEventListener(
      "click",
      (e) => {
        if (!aside.contains(e.target) && !menu.contains(e.target)) toggle(false);
      },
      { signal: live.signal },
    );
    matchMedia("(max-width: 1000px)").addEventListener("change", () => toggle(false), {
      signal: live.signal,
    });
    $("#logout").onclick = async () => {
      $("#logout").disabled = true;
      try {
        const r = await fetch("/api/logout", {
          method: "POST",
          credentials: "same-origin",
          redirect: "manual",
          signal: AbortSignal.timeout(15000),
          headers: { "Content-Type": "application/json" },
          body: "{}",
        });
        if (
          (r.type !== "opaqueredirect" && !r.ok) ||
          (await api("/api/me", { raw: true })).logged_in !== false
        )
          throw Error();
        location.replace("/");
      } catch {
        $("#notice").textContent = "退出未确认，请重试";
        $("#logout").disabled = false;
      }
    };
  }
  document.addEventListener("visibilitychange", () => {
    if (live.signal.aborted || !$("#stats")) return;
    if (document.hidden) {
      stop();
      nodes = [];
      $("#stats").replaceChildren();
      $("#list").replaceChildren();
      $("#groups").replaceChildren();
      if (privateView) $("#nav").replaceChildren();
      return;
    }
    refresh();
  });
  if (!document.hidden) refresh();
}
function stop() {
  clearTool();
  ++generation;
  clearTimeout(timer);
  controller?.abort();
  closeDetail();
}
async function boot() {
  try {
    if (new URLSearchParams(location.search).has("temp_key")) {
      const url = new URL(location.href);
      url.searchParams.delete("temp_key");
      history.replaceState(null, "", url);
    }
    const [me, settings] = await Promise.all([
      api("/api/me", { raw: true, signal: live.signal }),
      api("/api/public", { signal: live.signal }),
    ]);
    if (location.pathname === "/admin/login" || (!me.logged_in && (privateView || settings.private_site))) {
      if (me.logged_in) location.replace(dashboard);
      else login(settings, location.pathname === "/");
    } else fleet(me, settings);
  } catch {
    app.innerHTML = '<div class="frame"><h1>暂时无法连接 Hub</h1><a href="">重新加载</a></div>';
  } finally {
    app.removeAttribute("aria-busy");
  }
}
window.addEventListener("pagehide", () => {
  live.abort();
  stop();
  app.replaceChildren();
});
window.addEventListener("pageshow", (e) => {
  if (e.persisted) location.reload();
});
boot();
