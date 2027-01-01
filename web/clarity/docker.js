import { api, esc, fmt, gib, pct, reason, time } from "./common.js";
import { factor, takeCode, replaceRequest } from "./controls.js";

export async function docker(root, { base, can, signal }) {
  root.innerHTML =
    '<h2>Docker Engine</h2><div class="links"><label><input type="checkbox" checked> 包含已停止</label><button>刷新清单</button></div><p role="status"></p><div class="inventory"></div><div class="inspect"></div>';
  const list = root.querySelector(".inventory"),
    panel = root.querySelector(".inspect"),
    notice = root.querySelector("p");
  const url = base + "/docker/containers";
  const next = replaceRequest(signal);
  const all = root.querySelector("input");
  async function load(message = "") {
    const scope = next();
    panel.replaceChildren();
    list.replaceChildren();
    notice.textContent = "读取容器…";
    try {
      const [info, items] = await Promise.all([
        api(base + "/docker/info", { signal: scope }),
        api(url + "?all=" + all.checked, { signal: scope }),
      ]);
      if (scope.aborted) return;
      if (!Array.isArray(items)) throw Error();
      notice.textContent =
        message +
        "Engine " +
        info.engine_version +
        " · 运行中 " +
        fmt(info.containers_running) +
        " / " +
        fmt(info.containers_total) +
        " · 镜像 " +
        fmt(info.images);
      const select = replaceRequest(scope);
      if (!items.length) list.textContent = "没有符合条件的容器";
      for (const c of items) {
        const id = c.short_id || c.id;
        if (!/^[a-f0-9]{12,64}$/.test(id)) continue;
        const row = document.createElement("button");
        row.innerHTML = `<b>${esc(c.names?.join(", ") || id)}</b><span>${esc(c.image)}</span><code>${id}</code><span>${esc(c.status || c.state)}</span>`;
        row.onclick = () => inspect(id, select());
        list.append(row);
      }
    } catch (e) {
      if (!scope.aborted) notice.textContent = message + reason(e);
    }
  }
  async function inspect(id, scope) {
    const endpoint = url + "/" + id;
    panel.textContent = "正在读取详情…";
    try {
      const get = (suffix) => api(endpoint + suffix, { signal: scope });
      const [info, stats, logs] = await Promise.allSettled([
        get(""),
        get("/stats"),
        get("/logs?tail=100&timestamps=true"),
      ]);
      if (scope.aborted) return;
      for (const result of [info, stats, logs]) {
        if ([401, 403].includes(result.reason?.status)) throw result.reason;
        if (result.value && !result.value.id?.startsWith(id)) throw Error();
      }
      if (!info.value) throw info.reason;
      const d = info.value,
        s = stats.value,
        l = logs.value;
      panel.innerHTML = `<h2>容器 · ${id}</h2><p>${esc(d.state)} · 重启 ${fmt(d.restart_count)} 次 · 启动于 ${time(d.started_at)}</p>
      <p>${s ? "CPU " + pct(s.cpu_percent) + " · 内存 " + gib(s.memory_usage) + " · 进程 " + fmt(s.pids) : "即时统计不可用"}</p>
      <h3>最近日志${l?.truncated ? "（已截断）" : ""}</h3><pre>${l ? esc(l.output || "暂无输出") : "日志不可用"}</pre>`;
      if (!can("docker.write")) return;
      panel.insertAdjacentHTML(
        "beforeend",
        `<fieldset><legend>受控启停</legend><div class="links"><input placeholder="输入容器 ID 确认" autocomplete="off"><input placeholder="操作原因" maxlength="200">${factor}
      <button data-action="start">启动</button><button data-action="restart">重启</button><button data-action="stop">停止</button></div><p role="status"></p></fieldset>`,
      );
      const box = panel.querySelector("fieldset"),
        [confirm, why] = box.querySelectorAll("input"),
        result = box.querySelector("p");
      for (const button of box.querySelectorAll("button"))
        button.onclick = async () => {
          const otp = takeCode(box);
          if (confirm.value !== id) {
            result.textContent = "请准确输入容器 ID";
            return;
          }
          const action = button.dataset.action;
          confirm.value = "";
          box.disabled = true;
          result.textContent = "正在提交…";
          try {
            const r = await api(endpoint + "/" + action, {
              body: { confirm: id, timeout: 10, reason: why.value.trim() },
              otp,
              signal: scope,
              timeoutMs: 30000,
            });
            if (scope.aborted) return;
            if (r.id !== id || r.action !== action || !["ok", "not_modified"].includes(r.status))
              throw Error();
            load(id + " · " + button.textContent + (r.status === "ok" ? "完成" : "未改变") + " · ");
          } catch {
            if (!scope.aborted) panel.textContent = "操作未确认，请刷新清单并核对容器状态。";
          }
        };
    } catch (e) {
      if (!scope.aborted) panel.textContent = reason(e);
    }
  }
  root.querySelector("button").onclick = all.onchange = () => load();
  load();
}
