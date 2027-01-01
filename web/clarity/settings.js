import { esc, time, reason } from "./common.js";
import { submit, table } from "./manage.js";
import { factor, takeCode } from "./controls.js";
const base = "/api/admin/2fa/";

export async function account(root, { signal, owner, get, load, bind }) {
  const status = await get(base + "status");
  if (signal.aborted) return;
  if (typeof status.enabled !== "boolean" || !status.username) throw Error();
  root.innerHTML = `<h2>${esc(status.username)} · 双因素认证${status.enabled ? "已启用" : "未启用"}</h2>
 <p>登录密码和验证器只用于当前账号。切换页面或隐藏窗口会取消未完成的绑定。</p><div class="factor"></div><h3>本机显示</h3><label class="density"><input type="checkbox"> 紧凑列表</label><div class="sessions"></div>`;
  const density = root.querySelector(".density input");
  density.checked = document.documentElement.classList.contains("compact");
  density.onchange = () => {
    document.documentElement.classList.toggle("compact", density.checked);
    try {
      localStorage.setItem("clarity.density", density.checked ? "compact" : "regular");
    } catch {}
  };
  const area = root.querySelector(".factor");
  if (status.enabled && owner) {
    area.innerHTML =
      "<details><summary>停用双因素认证</summary><form>" + submit("确认停用") + "</form></details>";
    bind(area.querySelector("form"), (_, otp) => {
      if (!/^\d{6}$/.test(otp)) throw Error("请填写六位动态验证码");
      return {
        url: base + "disable",
        body: {},
        confirm: "确认停用 " + status.username + " 的双因素认证？后续密码登录将失去动态码保护。",
      };
    });
  } else if (!status.enabled) binding(area, signal, load);
  if (owner) sessions(root.querySelector(".sessions"), { signal, get, bind });
}
function binding(area, signal, load) {
  area.innerHTML = `<form class="links"><input type="password" required placeholder="当前账户密码" autocomplete="current-password"><button class="primary">生成绑定二维码</button></form>
 <div hidden><canvas aria-label="验证器绑定二维码"></canvas><p>请用验证器扫描，五分钟内输入六位动态码。不要保存或分享二维码。</p>
 <form class="links">${factor}<button class="primary">启用双因素认证</button><button type="button">取消绑定</button></form></div><p role="status"></p>`;
  const [start, verify] = area.querySelectorAll("form"),
    step = area.querySelector("div"),
    status = area.querySelector("[role=status]"),
    canvas = area.querySelector("canvas");
  let id,
    timer,
    attempts = 0,
    generation = 0;
  function post(action, headers, body = {}) {
    return fetch(base + action, {
      method: "POST",
      credentials: "same-origin",
      redirect: "error",
      cache: "no-store",
      headers: { "Content-Type": "application/json", ...headers },
      body: JSON.stringify(body),
      signal: AbortSignal.timeout(15000),
    });
  }
  const cancel = (key) => post("cancel", { "X-Binding-ID": key }).catch(() => {});
  function clear() {
    generation++;
    clearTimeout(timer);
    if (id) cancel(id);
    id = null;
    canvas.width = canvas.height = 0;
    start.reset();
    verify.reset();
    start.hidden = false;
    step.hidden = true;
    start.querySelector("button").disabled = verify.querySelector("button").disabled = false;
    status.textContent = "";
  }
  signal.addEventListener("abort", clear, { once: true });
  verify.querySelector("[type=button]").onclick = clear;
  start.onsubmit = async (e) => {
    e.preventDefault();
    const password = start.querySelector("input").value;
    start.reset();
    if (!password || start.querySelector("button").disabled || id) return;
    const current = ++generation;
    start.querySelector("button").disabled = true;
    status.textContent = "正在验证…";
    try {
      const response = await post("generate", {}, { password });
      const key = response.headers.get("X-Binding-ID");
      if (!response.ok || !key) throw Object.assign(Error(), { status: response.status });
      if (signal.aborted || current !== generation) return cancel(key);
      id = key;
      if (response.headers.get("Content-Type") !== "image/png") throw Error();
      const image = await createImageBitmap(await response.blob());
      try {
        if (current !== generation) return;
        canvas.width = image.width;
        canvas.height = image.height;
        canvas.getContext("2d").drawImage(image, 0, 0);
      } finally {
        image.close();
      }
      attempts = 0;
      timer = setTimeout(() => {
        clear();
        status.textContent = "二维码已过期，请重新绑定。";
      }, 300000);
      start.hidden = true;
      step.hidden = false;
      status.textContent = "";
      verify.querySelector("input").focus();
    } catch (err) {
      if (current !== generation) return;
      clear();
      status.textContent = err.status === 429 ? reason(err) : "无法生成二维码，请核对密码与绑定状态。";
    }
  };
  verify.onsubmit = async (e) => {
    e.preventDefault();
    const code = takeCode(verify);
    const button = verify.querySelector("button");
    if (!id || button.disabled) return;
    if (!/^\d{6}$/.test(code)) {
      status.textContent = "请填写六位动态验证码";
      return;
    }
    const current = generation;
    button.disabled = true;
    try {
      const response = await post("enable", { "X-Binding-ID": id, "X-2FA-Code": code });
      const result = await response.json();
      if (current !== generation) return;
      if (response.status === 401 && ++attempts < 5) {
        status.textContent = "验证码无效或已过期，请重试。";
        button.disabled = false;
        return;
      }
      if (!response.ok || result.status !== "success") throw Error();
      id = null;
      clear();
      load();
    } catch {
      if (current !== generation) return;
      clear();
      status.textContent = "绑定结果未确认，请重新读取账户状态。";
    }
  };
}

async function sessions(area, { get, signal, bind }) {
  area.innerHTML =
    '<h3>全站会话 · 仅 owner</h3><div class="links">' +
    factor +
    '<button>读取会话</button></div><div class="results"></div>';
  const btn = area.querySelector("button"),
    list = area.querySelector(".results");
  btn.onclick = async () => {
    btn.disabled = true;
    list.textContent = "正在读取…";
    try {
      const s = await get("/api/admin/session/get", { raw: true, otp: takeCode(area) });
      if (signal.aborted) return;
      if (
        s.status !== "success" ||
        !Array.isArray(s.data) ||
        !s.data.some((r) => r.session === s.current) ||
        s.data.some((r) => !/^sid_[0-9a-f]{64}$/.test(r.session)) ||
        new Set(s.data.map((r) => r.session)).size !== s.data.length
      )
        throw Error();
      list.replaceChildren();
      for (const row of s.data) {
        const current = row.session === s.current;
        const block = document.createElement("details");
        block.innerHTML = `<summary>${current ? "当前会话" : "其他会话"} · ${esc(row.uuid)} · ${esc(row.login_method)} · ${time(row.latest_online)}</summary>
    <p>${esc(row.latest_user_agent || row.user_agent)} · 到期 ${time(row.expires)}</p>${current ? "请使用顶部退出按钮" : "<form>" + submit("撤销此会话") + "</form>"}`;
        if (!current)
          bind(block.querySelector("form"), () => ({
            url: "/api/admin/session/remove",
            body: { session: row.session },
            confirm: "撤销 " + row.uuid + " 的会话？最近活动 " + time(row.latest_online),
            done: "已提交撤销，请重新读取会话核对。",
          }));
        list.append(block);
      }
    } catch (e) {
      if (!signal.aborted) list.textContent = reason(e);
    } finally {
      btn.disabled = false;
    }
  };
}

export async function settings(root, { get, bind }) {
  // Only public metadata is needed here. The unrestricted settings map includes secrets.
  const [config, build] = await Promise.all([get("/api/public"), get("/api/version")]);
  if (typeof config.sitename !== "string" || typeof config.description !== "string") throw Error();
  const flag = (v) => (typeof v === "boolean" ? (v ? "是" : "否") : "未知");
  root.innerHTML = `<h2>站点信息</h2><p>下列名称和描述会公开。仅保存改动字段，其他实例设置保持不变。</p>
 <form><label>站点名称<input name="sitename" required maxlength="100"></label><label>站点描述<textarea name="description" maxlength="500" rows="3"></textarea></label>${submit("保存站点信息")}</form>
 <h3>运行信息 · 只读</h3>${table(
   ["项目", "当前值"],
   [
     ["Hub 版本", build.version],
     ["提交", build.hash],
     ["主题", config.theme],
     ["私有站点", flag(config.private_site)],
     ["启用 OAuth", flag(config.oauth_enable)],
     ["禁用密码登录", flag(config.disable_password_login)],
     ["历史保留上限（小时）", config.record_preserve_time],
   ],
 )}`;
  const form = root.querySelector("form");
  form.elements.sitename.value = config.sitename;
  form.elements.description.value = config.description;
  bind(form, (fields) => {
    const body = {};
    if (!fields.sitename || /[<>]/.test(fields.sitename + fields.description))
      throw Error("请使用纯文本并填写站点名称");
    for (const key of ["sitename", "description"])
      if (fields[key] !== config[key].trim()) body[key] = fields[key];
    if (!Object.keys(body).length) throw Error("没有修改");
    return {
      url: "/api/admin/settings/",
      body,
      confirm:
        "更新公开站点信息？\n" +
        Object.entries(body)
          .map(([k, v]) => config[k] + " → " + v)
          .join("\n"),
    };
  });
}
