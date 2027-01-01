import mark from "./brand.svg";
export const app = document.querySelector("#app");
export const $ = (selector) => document.querySelector(selector);
export const esc = (value) =>
  String(value ?? "").replace(
    /[&<>"']/g,
    (c) =>
      ({
        "&": "&amp;",
        "<": "&lt;",
        ">": "&gt;",
        '"': "&quot;",
        "'": "&#39;",
      })[c],
  );
export const brand = `<a href="/" class="brand">${mark}<span>PierOps<small>INFRASTRUCTURE TRUST LAYER</small></span></a>`;
export const themeButton = '<button id="theme">深色模式</button>';
export function setupTheme() {
  const toggler = $("#theme");
  function update(dark) {
    document.documentElement.classList.toggle("dark", dark);
    toggler.textContent = dark ? "浅色模式" : "深色模式";
  }
  let dark = false;
  try {
    document.documentElement.classList.toggle(
      "compact",
      localStorage.getItem("clarity.density") === "compact",
    );
    dark = localStorage.getItem("clarity.theme") === "dark";
  } catch {}
  update(dark);
  toggler.onclick = () => {
    dark = !dark;
    update(dark);
    try {
      localStorage.setItem("clarity.theme", dark ? "dark" : "light");
    } catch {}
  };
}
export async function api(path, { body, signal, raw = false, otp, method, timeoutMs = 15000 } = {}) {
  const timeout = AbortSignal.timeout(timeoutMs);
  const r = await fetch(path, {
    credentials: "same-origin",
    cache: "no-store",
    redirect: "error",
    signal: signal ? AbortSignal.any([signal, timeout]) : timeout,
    method: method ?? (body === undefined ? "GET" : "POST"),
    headers: {
      ...(otp ? { "X-2FA-Code": otp } : {}),
      ...(body === undefined
        ? {}
        : { "Content-Type": body instanceof Blob ? "application/octet-stream" : "application/json" }),
    },
    body: body instanceof Blob ? body : JSON.stringify(body),
  });
  const result = await r.json().catch(() => null);
  if (!r.ok || !result || (!raw && result.status !== "success")) {
    const error = new Error("请求失败");
    error.status = r.status;
    error.wait = Number(r.headers.get("Retry-After")) || 10;
    throw error;
  }
  return raw ? result : result.data;
}
export function reason(error) {
  return (
    {
      401: "会话已失效，请重新登录",
      403: "没有访问权限",
      404: "资源不可用",
      409: "状态已变化，请刷新",
      429: "请求过于频繁，请稍后再试",
      503: "服务暂不可用",
    }[error.status] || "读取失败，请检查连接后重试"
  );
}
export const fmt = (value) =>
  Number.isFinite(value) ? new Intl.NumberFormat("zh-CN", { maximumFractionDigits: 1 }).format(value) : "—";
export const pct = (value) => (Number.isFinite(value) ? fmt(value) + "%" : "—");
export const time = (stamp) =>
  stamp && Date.parse(stamp) > 0 ? new Date(stamp).toLocaleString("zh-CN", { hour12: false }) : "—";
export const rate = (v) => (Number.isFinite(v) ? fmt((v * 8) / 1e6) + " Mb/s" : "—");
export const gib = (v) => (Number.isFinite(v) ? fmt(v / 2 ** 30) + " GiB" : "—");
export const dashboard = "/admin/dashboard";
