import { esc, time, reason, fmt } from "./common.js";
import { path, table, formData } from "./manage.js";
import { replaceRequest } from "./controls.js";

export function audit(root, { signal, get }) {
  const base = "/api/admin/audit/";
  root.innerHTML =
    '<div class="links"><button>操作事件</button><button>终端录制</button></div><div class="records"></div>';
  const [events, recordings] = root.querySelectorAll("button"),
    panel = root.querySelector(".records");
  const begin = replaceRequest(signal);
  events.onclick = () => show(false);
  recordings.onclick = () => show(true);
  function show(replay) {
    const scope = begin(),
      next = replaceRequest(scope);
    events.setAttribute("aria-pressed", String(!replay));
    recordings.setAttribute("aria-pressed", String(replay));
    panel.innerHTML = `<form class="links"><input name="actor" placeholder="操作主体"><input name="client_uuid" placeholder="节点 UUID">
   ${replay ? "" : '<input name="action" placeholder="动作"><input name="outcome" placeholder="结果"><input name="q" placeholder="关键词"><label>开始<input type="datetime-local" name="from"></label><label>结束<input type="datetime-local" name="to"></label>'}
   <button type="submit">查询</button></form>
   <p>${replay ? "仅查看录制的输出帧。截断和失败的录制可能不完整。" : "授权通过仅表示允许访问，请分别核对执行结果。"}</p><div class="items"></div><div class="paging links"></div><div class="play"></div>`;
    const form = panel.querySelector("form"),
      items = panel.querySelector(".items"),
      paging = panel.querySelector(".paging"),
      player = panel.querySelector(".play");
    let filters;
    form.onsubmit = (e) => {
      e.preventDefault();
      const fields = formData(form);
      if (fields.from && fields.to && fields.from > fields.to) {
        form.elements.to.setCustomValidity("结束时间不能早于开始时间");
        form.reportValidity();
        return;
      }
      filters = new URLSearchParams();
      for (const [k, v] of Object.entries(fields))
        if (v) filters.set(k, ["from", "to"].includes(k) ? new Date(v).toISOString() : v);
      load(0);
    };
    form.oninput = () => {
      if (!replay) form.elements.to.setCustomValidity("");
    };
    async function load(offset) {
      const request = next(),
        select = replaceRequest(request);
      items.textContent = "读取中…";
      paging.replaceChildren();
      player.replaceChildren();
      const url = base + (replay ? "recordings" : "events");
      try {
        const result = await get(url + "?limit=30&offset=" + offset + "&" + filters, { signal: request });
        if (request.aborted) return;
        const { items: rows, total } = result;
        if (!Array.isArray(rows) || !Number.isSafeInteger(total)) throw Error();
        if (!replay)
          items.innerHTML = table(
            ["时间", "主体", "动作", "节点", "结果", "原因与详情"],
            rows.map((e) => [
              time(e.time),
              e.actor,
              e.action,
              e.client_uuid,
              e.outcome,
              [e.reason, e.details].filter(Boolean).join(" · "),
            ]),
          );
        else {
          items.innerHTML = rows.length ? "" : "暂无录制";
          for (const r of rows) {
            const button = document.createElement("button");
            button.className = "record";
            button.textContent = [
              time(r.started_at),
              r.actor,
              r.client_uuid,
              r.status,
              r.truncated ? "已截断" : "",
              fmt(r.duration_ms) + " ms",
              r.id,
            ]
              .filter(Boolean)
              .join(" · ");
            button.onclick = () => open(r, select());
            items.append(button);
          }
        }
        paging.innerHTML = `<button ${!offset ? "disabled" : ""}>上一页</button>第 ${offset / 30 + 1} 页 · 共 ${total} 条<button ${offset + 30 >= total ? "disabled" : ""}>下一页</button>${replay ? "" : '<a download href="' + esc(url + "/export?format=json&" + filters) + '">导出 JSON · 最多 5000 条</a>'}`;
        const [prev, more] = paging.querySelectorAll("button");
        prev.onclick = () => load(offset - 30);
        more.onclick = () => load(offset + 30);
      } catch (e) {
        if (!request.aborted) items.textContent = reason(e);
      }
    }
    async function open(row, active) {
      player.textContent = "读取录制…";
      try {
        const data = await get(base + "recordings/" + path(row.id), { signal: active });
        if (active.aborted) return;
        const r = data.recording;
        if (r.id !== row.id || r.client_uuid !== row.client_uuid || !Array.isArray(data.events))
          throw Error();
        const frames = data.events.filter((e) => e.e === "o" && typeof e.d === "string");
        player.innerHTML = `<h3>${esc(r.status)} · ${frames.length} 帧输出 ${r.truncated ? "· 已截断" : ""}</h3><div class="links"><button>按时间回放</button><button>显示全部</button><button>关闭录制</button></div><pre></pre>`;
        const screen = player.querySelector("pre"),
          [play, all, close] = player.querySelectorAll("button");
        const clean = (e) => e.d.replace(/\x1b\[[0-9;?]*[A-Za-z]/g, "").replace(/\x1b\][^\x07]*\x07/g, "");
        let timer;
        const stop = () => clearTimeout(timer);
        active.addEventListener("abort", stop, { once: true });
        all.onclick = () => {
          stop();
          screen.textContent = frames.map(clean).join("") || "无输出帧";
        };
        close.onclick = () => {
          stop();
          player.replaceChildren();
        };
        play.onclick = () => {
          stop();
          screen.replaceChildren();
          let index = 0;
          const start = performance.now();
          function tick() {
            const elapsed = performance.now() - start;
            while (index < frames.length && frames[index].t <= elapsed) screen.append(clean(frames[index++]));
            if (index < frames.length) timer = setTimeout(tick, Math.max(16, frames[index].t - elapsed));
          }
          tick();
        };
        play.disabled = !frames.length || frames.some((f) => !Number.isSafeInteger(f.t) || f.t < 0);
        all.onclick();
      } catch (e) {
        if (!active.aborted) player.textContent = reason(e);
      }
    }
    form.requestSubmit();
  }
  show(false);
}
