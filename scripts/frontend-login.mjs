import fs from "node:fs";
import path from "node:path";

// Login never reveals whether the account has a second factor. Keep all
// password forms usable on the first submit, without a preliminary request.
const messages = {
  zh_CN: ["动态验证码（仅已启用双因素认证时填写）", "登录失败，请检查用户名、密码和动态验证码。"],
  zh_TW: ["動態驗證碼（僅啟用雙因素驗證時填寫）", "登入失敗，請檢查使用者名稱、密碼和動態驗證碼。"],
  en: ["Authenticator code (only if 2FA is enabled)", "Check your username, password and authenticator code."],
  ja_JP: ["認証コード（2要素認証が有効な場合のみ）", "ユーザー名、パスワード、認証コードを確認してください。"],
  id_ID: ["Kode autentikator (jika 2FA aktif)", "Periksa nama pengguna, kata sandi, dan kode autentikator."],
};

export function patchLogin(source, file) {
  const dialog = file === "components/Login.tsx";
  const code = dialog ? "twoFac" : "twoFactor";
  const clear = dialog ? 'setTwoFac("");' : 'setTwoFactor("");';
  const body = `...(${code}.trim() ? { "2fa_code": ${code}.trim() } : {})`;
  if (!source.includes(body)) {
    source = source
      .replace(/^ *const \[require(?:2FA|TwoFactor), .*useState\(false\);\n/m, "")
      .replace(/if \((data|payload)\.message === "2FA code is required"\) \{\s*setRequire(?:2FA|TwoFactor)\(true\);\s*(?:return;\s*)?\}/,
        dialog ? 'if (res.status === 401) { setErrorMsg(t("login.invalid_credentials")); return; }'
               : 'if (response.status === 401) throw new Error(t("login.invalid_credentials"));')
      .replace('<label hidden={!require2FA}>', '<label>')
      .replace(/\{requireTwoFactor && \(\s*(<label[^>]*>[\s\S]*?<\/label>)\s*\)\}/, "$1")
      .replace(/\.\.\.\(twoFac(?:tor)? .*?\? \{ "2fa_code": twoFac(?:tor)? \} : \{\}\)/, body)
      .replace('t("login.two_factor")', 't("login.authenticator_code")')
      .replace('await fetch("/api/login", {', 'await fetch("/api/login", {\n          redirect: "error",')
      .replace('} finally {', `} finally {\n      ${clear}`)
      .replace('onOpenChange={setOpen}', 'onOpenChange={(next) => { if (!next) setTwoFac(""); setOpen(next); }}');
  }
  const required = [body, clear, 'name="2fa_code"', 'autoComplete="one-time-code"',
    't("login.authenticator_code")', 't("login.invalid_credentials")', 'redirect: "error"'];
  if (required.some(token => !source.includes(token)) ||
      /require2FA|requireTwoFactor|2FA code is required/.test(source)) {
    throw new Error(`Review changed upstream login form: ${file}`);
  }
  return source;
}

export function prepareLogin(frontend) {
  const src = path.join(frontend, "src");
  for (const file of ["components/Login.tsx", "components/RestrictedLoginDialog.tsx", "pages/admin/login.tsx"]) {
    const target = path.join(src, file);
    fs.writeFileSync(target, patchLogin(fs.readFileSync(target, "utf8"), file));
  }
  for (const [locale, [label, error]] of Object.entries(messages)) {
    const target = path.join(src, "i18n/locales", locale + ".json");
    const data = JSON.parse(fs.readFileSync(target, "utf8"));
    data.login.desc = data.login.desc.replace("Komari", "PierOps");
    data.login.authenticator_code = label;
    data.login.invalid_credentials = error;
    fs.writeFileSync(target, JSON.stringify(data, null, 2) + "\n");
  }
}
