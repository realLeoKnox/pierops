import { api, esc, reason } from "./common.js";
import { replaceRequest, takeCode, factor } from "./controls.js";

export const path = (id) => {
  if (typeof id !== "string" || !id.trim() || id === "." || id === "..") throw Error();
  return encodeURIComponent(id);
};
export const options = (items) =>
  items.map(([value, label]) => `<option value="${esc(value)}">${esc(label)}</option>`).join("");
export const table = (titles, rows) =>
  rows.length
    ? `<div class="scroll"><table><thead><tr>${titles.map((t) => "<th>" + esc(t) + "</th>").join("")}</tr></thead><tbody>${rows.map((row) => "<tr>" + row.map((cell, i) => '<td data-title="' + esc(titles[i]) + '">' + esc(cell ?? "—") + "</td>").join("") + "</tr>").join("")}</tbody></table></div>`
    : "<p>暂无记录</p>";
export const submit = (label, sensitive = true) =>
  `<div class="links">${sensitive ? factor : ""}<button class="primary" type="submit">${label}</button></div>`;
export function formData(form) {
  return Object.fromEntries([...new FormData(form)].map(([k, v]) => [k, k === "password" ? v : v.trim()]));
}
export function manager(root, render, context) {
  const { view, signal } = context;
  const extra =
    context.owner &&
    {
      fabric: ["fabric", "创建网络与下发计划"],
      "fabric-health": ["fabric", "主动巡检与调度"],
      alerts: ["fabric", "通知策略"],
      identity: ["identity", "配置发布与回执"],
      audit: ["audit", "录制清理"],
    }[view];
  const specialist = extra
    ? `<a ${extra[0] === "fabric" ? "data-network" : ""} href="/api/admin/${extra[0]}/ui">${extra[1]} ↗</a>`
    : "";
  root.innerHTML = `<section class="panel desk admin"><div class="links"><button>重新读取</button><a href="/admin/dashboard">返回总览</a>${specialist}</div><p role="status"></p><div class="secret" hidden></div><fieldset class="content"></fieldset></section>`;
  root.addEventListener("submit", (e) => e.preventDefault(), { signal });
  const box = root.querySelector("fieldset"),
    notice = root.querySelector("p"),
    secret = root.querySelector(".secret"),
    refresh = root.querySelector("button");
  const next = replaceRequest(signal);
  let timer,
    busy = false;
  const clear = () => {
    clearTimeout(timer);
    secret.replaceChildren();
    secret.hidden = true;
  };
  signal.addEventListener("abort", clear, { once: true });
  function reveal(result) {
    const g = result.grant;
    secret.innerHTML = `<b>仅显示一次 · 60 秒后隐藏</b><p>节点 ${esc(g.node_uuid)} · ${esc(g.trust_domain)}</p><code></code><button>立即隐藏</button>`;
    secret.querySelector("code").textContent = result.token;
    secret.querySelector("button").onclick = clear;
    secret.hidden = false;
    timer = setTimeout(clear, 60000);
  }
  const state = {};
  async function load(message = "", credential = null) {
    const scope = next();
    const target = root.querySelector("[data-network]");
    if (target) {
      target.hidden = true;
      target.search = "";
    }
    clear();
    if (credential) reveal(credential);
    notice.textContent = message || "读取中…";
    box.replaceChildren();
    // Keep detached responses from writing into a newer selection.
    const pane = document.createElement("div");
    box.append(pane);
    const say = (msg) => {
      if (!scope.aborted) notice.textContent = msg;
    };
    const get = (url, options = {}) => api(url, { signal: scope, ...options });
    function bind(form, prepare) {
      form.onsubmit = async (event) => {
        event.preventDefault();
        if (scope.aborted || busy) return;
        const otp = form.querySelector("input[inputmode=numeric]") ? takeCode(form) : undefined;
        const fields = formData(form);
        if (form.elements.namedItem("password")) form.elements.namedItem("password").value = "";
        let op;
        try {
          op = prepare(fields, otp);
        } catch (e) {
          say(e.message);
          return;
        }
        if (!op || !window.confirm(op.confirm)) return;
        clear();
        busy = true;
        box.disabled = refresh.disabled = true;
        say("提交中，请勿重复操作…");
        try {
          const result = await get(op.url, {
            method: op.method || "POST",
            body: op.body,
            otp,
            timeoutMs: 30000,
          });
          if (scope.aborted) return;
          if (op.verify && !op.verify(result)) throw Error();
          await load(op.done || "操作已提交，请核对最新状态。", op.credential ? result : null);
        } catch (e) {
          if (scope.aborted) return;
          box.replaceChildren();
          say(
            e.status === 409
              ? "版本冲突或状态已变化。请重新读取并核对，不能重用旧草案。"
              : e.status === 401
                ? "请核对动态码和登录状态，重新读取。"
                : e.status === 403
                  ? "未获授权，请重新读取。"
                  : "结果未确认，请重新读取并检查审计，勿重复提交。",
          );
        } finally {
          busy = false;
          box.disabled = refresh.disabled = false;
        }
      };
    }
    try {
      await render(pane, { ...context, state, signal: scope, get, bind, clear, say, load: () => load() });
      if (!scope.aborted && target && (target.search || !new URLSearchParams(location.search).has("network")))
        target.hidden = false;
      if (!scope.aborted && notice.textContent === "读取中…") say("");
    } catch (e) {
      if (scope.aborted) return;
      pane.replaceChildren();
      if (e.status === 401 || e.status === 403) {
        clear();
        say(reason(e) + "。请重新核对操作记录。");
      } else say(message + " " + reason(e));
    }
  }
  refresh.onclick = () => load();
  load();
}
