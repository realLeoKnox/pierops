import { app, $, api, brand, themeButton, setupTheme, dashboard } from "./common.js";
import symbol from "./symbol.svg";
import diagram from "./diagram.svg";

export function login(settings, restricted = false) {
  document.title = "登录工作台 · PierOps";
  app.innerHTML = `<div class="login">
    <section class="blue">${brand}
      <div><small>CONTROL STARTS WITH TRUST</small>
        <div class="hero"><h1>为智能体而生，<br>由人类掌控。</h1>${symbol}</div>
        <p>将身份、权限、执行与审计置于独立的信任边界。<br>让每一次基础设施变更都有据可循。</p>
        <div class="diagram">${diagram}</div><footer>架构愿景 <small>IDENTITY / POLICY / AUDIT</small></footer>
      </div><footer>轻量、自托管、开源。<small>PIEROPS · CLARITY</small></footer>
    </section>
    <section class="sign"><footer><a href="/">返回状态页</a>${themeButton}</footer>
      <div class="signin"><small>WORKSPACE ACCESS</small><h1>登录工作台</h1>
      <p>${restricted ? "此站点需要登录后访问。" : "进入你的基础设施控制面。"}</p>
      ${
        settings.disable_password_login
          ? "<p>此站点已关闭密码登录。</p>"
          : `
        <form method="post" action="/api/login">
          <label>用户名<input name="username" autocomplete="username" required maxlength="128"></label>
          <label>密码<input name="password" type="password" autocomplete="current-password" required></label>
          <label>动态验证码 <span>已启用双重验证时填写</span><input name="otp" inputmode="numeric" autocomplete="one-time-code" pattern="[0-9]{6}" maxlength="6" placeholder="六位验证码"></label>
          <div id="error" role="alert"></div><button class="primary">登录</button>
        </form>`
      }
      ${settings.oauth_enable || settings.disable_password_login ? '<footer><a href="/admin/login?legacy=1">其他登录方式 ↗</a></footer>' : ""}
      <p class="hint">仅在受信任的站点输入凭据。请勿向他人提供密码或动态验证码。</p></div>
      <footer><small>PIEROPS · WORKSPACE</small><small>CLARITY</small></footer>
    </section></div>`;
  setupTheme();
  const form = $("form");
  if (!form) return;
  const { username, password, otp } = form.elements;
  const submit = form.querySelector("button");
  form.onsubmit = async (event) => {
    event.preventDefault();
    if (submit.disabled) return;
    submit.disabled = true;
    $("#error").textContent = "";
    let wait = 0;
    try {
      const pending = api("/api/login", {
        body: { username: username.value, password: password.value, "2fa_code": otp.value },
      });
      password.value = otp.value = "";
      await pending;
      const me = await api("/api/me", { raw: true });
      if (!me.logged_in) throw Error();
      location.replace(restricted ? "/" : dashboard);
      return;
    } catch (e) {
      if (e.status === 429) wait = e.wait;
      $("#error").textContent =
        { 401: "用户名、密码或动态验证码有误", 403: "密码登录已关闭", 429: "尝试过于频繁，请稍后重试" }[
          e.status
        ] || "登录未完成，请检查网络和 Cookie 设置";
    }
    const countdown = () => {
      submit.textContent = wait > 0 ? `请等待 ${wait} 秒` : "登录";
      if (wait-- > 0) setTimeout(countdown, 1000);
      else submit.disabled = false;
    };
    countdown();
  };
}
