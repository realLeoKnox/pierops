import { networkID, networkViews } from "./network.js";
import { api, esc, fmt, pct, rate, gib, time, reason } from "./common.js";

export const paths = {
  workspace: "组合工作台",
  "fabric-health": "网络健康",
  alerts: "告警中心",
  account: "账户安全",
  settings: "系统设置",
  files: "文件管理",
  probes: "网络探测",
  ops: "命令工作台",
  docker: "Docker",
  fabric: "Fabric 网络",
  terminal: "终端",
  access: "权限管理",
  audit: "审计台",
  identity: "机器身份",
  enrollment: "节点注册",
};
export function commands(node) {
  return (
    node.modules.includes("ops") && node.actions.some((a) => a === "command.exec" || a === "command.read")
  );
}
export function link(key, id) {
  if (!Object.hasOwn(paths, key)) throw Error("未知工作台");
  const url = new URL(key === "ops" ? "/api/admin/ops/ui" : "/admin/dashboard", location.origin);
  if (key !== "ops") url.searchParams.set("view", key);
  if (!id && networkViews.includes(key) && networkID() !== null) url.searchParams.set("network", networkID());
  if (id) url.searchParams.set("node", id);
  return url.pathname + url.search;
}
export function metrics(n) {
  if (!(Date.parse(n.updated_at) > 0)) return [null, null, null];
  return [
    n.cpu_usage,
    n.mem_total > 0 ? (100 * n.mem_used) / n.mem_total : null,
    n.disk_total > 0 ? (100 * n.disk_used) / n.disk_total : null,
  ];
}

function chart(label, points, unit, step) {
  const rows = points
    .filter((p) => Number.isFinite(p.value) && Number.isFinite(p.ts))
    .sort((a, b) => a.ts - b.ts);
  if (!rows.length)
    return `<section class="chart"><b>${label}</b><p>${points.length ? "暂无有效数值" : "暂无采样"}</p></section>`;
  const max = rows.reduce((m, p) => Math.max(p.value, m), unit === "%" ? 100 : 1);
  const first = rows[0],
    last = rows.at(-1);
  const coords = rows.map(({ ts, value }) => [
    2 + (596 * (ts - first.ts)) / (last.ts - first.ts || 1),
    96 - (90 * value) / max,
  ]);
  const gaps = new Set(points.filter((p) => !Number.isFinite(p.value)).map((p) => p.ts));
  const ordered = points.slice().sort((a, b) => a.ts - b.ts);
  const afterGap = new Set(ordered.filter((p, i) => i && gaps.has(ordered[i - 1].ts)).map((p) => p.ts));
  const line = coords
    .map(
      ([x, y], i) =>
        (i === 0 || afterGap.has(rows[i].ts) || rows[i].ts - rows[i - 1].ts > step * 1.6 ? "M" : "L") +
        x +
        " " +
        y,
    )
    .join("");
  const dots = coords
    .map(
      ([x, y], i) =>
        `<circle cx="${x}" cy="${y}" r="2"><title>${time(rows[i].tsString)} · ${fmt(rows[i].value)} ${unit}</title></circle>`,
    )
    .join("");
  return `<section class="chart"><footer><b>${label}</b><span>最近 ${fmt(last.value)} ${unit} · 峰值 ${fmt(rows.reduce((m, p) => Math.max(m, p.value), -Infinity))} ${unit}</span></footer>
    <svg viewBox="0 0 600 100" preserveAspectRatio="none" role="img" aria-label="${label}历史曲线"><path d="${line}"/>${dots}</svg>
    <footer>${time(first.tsString)}<span>${time(last.tsString)}</span></footer></section>`;
}

async function history(node, isPrivate, hours, signal) {
  const id = node.uuid;
  const end = new Date();
  const body = {
    entity_ids: [id],
    metric_keys: ["cpu.usage", "memory.used", "disk.used"],
    max_points: 120,
    start: new Date(+end - hours * 3600000).toISOString(),
    end: end.toISOString(),
  };
  const data = isPrivate
    ? await api("/api/admin/monitoring/query", { body, signal })
    : await api("/api/records/load?uuid=" + encodeURIComponent(id) + "&hours=" + hours, { signal });
  return [
    ["CPU", "cpu"],
    ["内存", "ram"],
    ["磁盘", "disk"],
  ]
    .map(([label, key], i) => {
      const list = isPrivate
        ? data.series.find((s) => s.entity_id === id && s.metric_key === body.metric_keys[i])?.points
        : data.records?.filter((p) => !p.client || p.client === id);
      const points = (list || []).map((p) => {
        const tsString = isPrivate ? p.bucket : p.time;
        const value = isPrivate ? p.value : p[key];
        return {
          tsString,
          ts: Date.parse(tsString),
          value: Number.isFinite(value) ? value / (i ? 2 ** 30 : 1) : null,
        };
      });
      return chart(label, points, i ? "GiB" : "%", data.interval_ms || Infinity);
    })
    .join("");
}

export const readiness = {
  offline: "离线",
  policy_unknown: "未上报策略",
  policy_incompatible: "策略不兼容",
  key_mismatch: "签名密钥不匹配",
  not_advertised: "节点未声明能力",
  identity_unavailable: "机器身份不可用",
  signing_unavailable: "签名不可用",
  ready: "控制通道就绪",
  hub_read: "Hub 读取",
  owner_required: "需要 owner",
  network_workflow: "需网络编排",
};
export function detail(root, node, isPrivate, parentSignal) {
  const lifetime = new AbortController();
  const signal = AbortSignal.any([parentSignal, lifetime.signal]);
  const read = !isPrivate || node.actions.includes("node.read");
  const [cpu, ram, disk] = metrics(node);
  root.innerHTML = `<section class="panel"><footer><small>NODE / OBSERVABILITY</small><span>${esc(node.region)}</span></footer>
    <h2>${esc(node.name || node.uuid)}</h2>
    ${
      read
        ? `<p>${esc([node.os, node.arch, node.cpu_name].filter(Boolean).join(" · "))}</p>
    <p>最后采样　${time(node.updated_at)}</p>
    <div class="facts">${[
      ["CPU", pct(cpu)],
      ["内存", pct(ram)],
      ["磁盘", pct(disk)],
      ["内存容量", gib(node.mem_total)],
      ["上行", rate(node.net_up)],
      ["下行", rate(node.net_down)],
    ]
      .map(([k, v]) => `<div>${k}<b>${v}</b></div>`)
      .join("")}</div>`
        : "<p>未授予监控读取权限</p>"
    }
    <div id="access"></div></section>
    ${read ? `<details class="panel"><summary>拨测历史</summary><div class="probe"></div></details><section class="panel"><footer><h2>资源历史</h2><select aria-label="时间范围"><option value="1">近 1 小时</option><option value="6">近 6 小时</option><option value="24">近 24 小时</option><option value="168">近 7 天</option></select></footer><div id="charts" aria-live="polite"></div></section>` : ""}`;
  if (isPrivate) {
    const area = root.querySelector("#access");
    area.textContent = "正在核对权限…";
    api("/api/admin/access/capabilities?node=" + encodeURIComponent(node.uuid), { signal })
      .then((data) => {
        if (signal.aborted) return;
        const selected = data.nodes.find((n) => n.uuid === node.uuid);
        if (!selected) throw Error();
        const links = selected.modules
          .filter((k) => (k === "ops" ? commands(selected) : ["docker", "fabric", "terminal"].includes(k)))
          .map((k) =>
            k === "terminal" && selected.readiness?.["terminal.open"] !== "ready"
              ? ""
              : `<a class="btn" href="${esc(link(k, node.uuid))}">${paths[k]}${k === "ops" ? " ↗" : ""}</a>`,
          );
        if (selected.actions.includes("file.read"))
          links.push('<a class="btn" href="' + esc(link("files", node.uuid)) + '">文件管理</a>');
        if (read) links.push('<a class="btn" href="' + esc(link("probes", node.uuid)) + '">网络探测</a>');
        if (read && !selected.actions.includes("node.read")) throw Error();
        area.innerHTML =
          `<div class="links">${links.join("")}</div>` +
          selected.actions
            .map(
              (a) =>
                `<footer class="access-row">${esc(a)}<span>${esc(readiness[selected.readiness?.[a]] || "未知")}</span></footer>`,
            )
            .join("");
      })
      .catch((e) => {
        if (!signal.aborted) {
          lifetime.abort();
          root.textContent = reason(e);
        }
      });
  }
  if (!read) return;
  probePanel(root, node, isPrivate, signal);
  const select = root.querySelector("select"),
    charts = root.querySelector("#charts");
  let request;
  select.onchange = async () => {
    request?.abort();
    const current = (request = new AbortController());
    charts.textContent = "正在读取历史…";
    try {
      const chartHTML = await history(
        node,
        isPrivate,
        Number(select.value),
        AbortSignal.any([signal, current.signal]),
      );
      if (!current.signal.aborted && !signal.aborted) charts.innerHTML = chartHTML;
    } catch (e) {
      if (!current.signal.aborted && !signal.aborted) charts.textContent = reason(e);
    }
  };
  select.onchange();
}

// Fetch only on explicit open. Public and private series have distinct wire
// formats; an empty private result must never fall back to the public endpoint.
function probePanel(root, node, isPrivate, signal) {
  const section = root.querySelector("details");
  const target = section.querySelector(".probe");
  const id = encodeURIComponent(node.uuid);
  let request;
  section.ontoggle = async () => {
    request?.abort();
    if (!section.open) {
      target.replaceChildren();
      return;
    }
    const current = (request = new AbortController());
    const scope = AbortSignal.any([current.signal, signal]);
    target.textContent = "正在读取任务…";
    try {
      const tasks = [];
      if (isPrivate) {
        tasks.push(...(await tasksFor(node, scope)));
      } else {
        const list = await api("/api/task/ping", { signal: scope });
        for (const t of list)
          if (t.clients?.includes(node.uuid)) tasks.push({ task_id: t.id, current_protocol: t.type });
      }
      if (scope.aborted) return;
      if (!tasks.length) {
        target.textContent = "此节点暂无拨测任务";
        return;
      }
      target.innerHTML =
        '<div class="links"><select aria-label="拨测任务"></select><select aria-label="拨测时段"><option value="1">近 1 小时</option><option value="24">近 24 小时</option></select></div><div class="result"></div>';
      const [task, hours] = target.querySelectorAll("select");
      for (const t of tasks) task.add(new Option("#" + t.task_id + " · " + t.current_protocol, t.task_id));
      const output = target.querySelector(".result");
      let active;
      task.onchange = hours.onchange = async () => {
        active?.abort();
        const call = (active = new AbortController());
        const signal = AbortSignal.any([scope, call.signal]);
        const key = Number(task.value);
        output.textContent = "正在读取拨测历史…";
        try {
          let points, interval, cutoff;
          if (isPrivate) {
            const now = new Date();
            const body = {
              entity_ids: [node.uuid],
              task_ids: [key],
              max_points: 120,
              start: new Date(+now - Number(hours.value) * 3600000).toISOString(),
              end: now.toISOString(),
            };
            const data = await api("/api/admin/monitoring/query", { body, signal });
            const s = data.series.find((item) => item.task_id === key && item.entity_id === node.uuid);
            if (!s) throw Error();
            points = s.points;
            interval = data.interval_ms;
            cutoff = s.history_after;
          } else {
            const data = await api(
              "/api/records/ping?uuid=" + id + "&task_id=" + key + "&hours=" + hours.value,
              { signal },
            );
            points = data.records
              .filter((p) => p.client === node.uuid && p.task_id === key)
              .map((p) => ({
                bucket: p.time,
                count: 1,
                value: p.value < 0 ? null : p.value,
                loss: p.value < 0 ? 100 : 0,
                reason: p.value < 0 ? "all_failed" : null,
              }));
          }
          if (signal.aborted) return;
          output.innerHTML = probeChart(points, interval, cutoff);
        } catch (e) {
          if (!signal.aborted) output.textContent = reason(e);
        }
      };
      task.onchange();
    } catch (e) {
      if (!scope.aborted) target.textContent = reason(e);
    }
  };
}

export function probeChart(points, interval, cutoff) {
  const series = points
    .filter((p) => !cutoff || Date.parse(p.bucket) >= Date.parse(cutoff))
    .map((p) => ({ ...p, ts: Date.parse(p.bucket), tsString: p.bucket }));
  const reasons = {
    all_failed: "全部失败",
    no_samples: "暂无采样",
    history_boundary: "历史边界",
    mixed_unknown_loss: "混合样本，丢包未知",
    mixed_failures: "部分失败",
  };
  const note = cutoff ? "<p>历史边界　" + time(cutoff) + "，仅显示变更后的完整桶</p>" : "";
  const latest = series
    .slice()
    .sort((a, b) => b.ts - a.ts)
    .slice(0, 30);
  return (
    note +
    chart("延迟", series, "ms", interval || Infinity) +
    (latest.length
      ? `<p>最近 ${latest.length} 个观测点</p><div class="samples">${latest
          .map(
            (p) =>
              `<footer><span>${time(p.bucket)} · ${fmt(p.count)} 次</span><b>${p.value == null ? esc(reasons[p.reason] || "未知") : fmt(p.value) + " ms"}</b><span>丢包 ${p.loss_approximate ? "约 " : ""}${pct(p.loss)}</span></footer>`,
          )
          .join("")}</div>`
      : "")
  );
}
export async function tasksFor(node, scope) {
  const tasks = [],
    id = encodeURIComponent(node.uuid);
  let after = 0;
  do {
    const page = await api("/api/admin/monitoring/probes/" + id + "?after=" + after, { signal: scope });
    if (
      page.entity_id !== node.uuid ||
      !Number.isSafeInteger(page.next_after) ||
      (page.next_after !== 0 && page.next_after <= after)
    )
      throw Error();
    tasks.push(...page.tasks);
    after = page.next_after;
  } while (after && !scope.aborted);
  return tasks;
}
