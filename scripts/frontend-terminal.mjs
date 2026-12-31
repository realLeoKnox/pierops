// Apply only to the pinned upstream component. Never fall back to an OTP URL.
export function patchTerminal(source) {
  const marker = "const terminalLifetime = new AbortController();";
  if (!source.includes(marker)) {
    const start = source.indexOf("    const connect = (otp: string | null) => {");
    const end = source.indexOf("      ws = socket;", start);
    if (start < 0 || end < 0 || !source.slice(start,end).includes('params.set("2fa_code", otp)')) {
      throw new Error("Unexpected upstream terminal handshake");
    }
    source = source.slice(0,start) + `    const terminalLifetime = new AbortController();
    const connect = async (otp: string | null) => {
      if (disposed) return;
      const params = new URLSearchParams();
      const path = "/api/admin/client/" + encodeURIComponent(uuid) + "/terminal";
      if (requestID) {
        params.set("request_id", requestID);
      } else {
        try {
          const response = await fetch(path + "/prepare", {
            method: "POST", credentials: "same-origin", redirect: "error", cache: "no-store",
            signal: terminalLifetime.signal,
            headers: otp ? { "X-2FA-Code": otp } : {},
          });
          if (disposed) return;
          if (response.status === 401) {
            startOtpPrompt(true);
            return;
          }
          if (!response.ok) throw new Error("Preparation refused");
          const id = (await response.json())?.data?.prepare_id;
          if (typeof id !== "string" || !id) throw new Error("Missing preparation");
          params.set("prepare_id", id);
        } catch {
          if (!disposed) {
            hideReconnectingToast();
            term.write("\\r\\n" + disconnectMessageRef.current);
          }
          return;
        }
      }
      if (disposed) return;
      const socket = new WebSocket(baseUrl + path + "?" + params.toString());
` + source.slice(end);
    source = source
      .replace("    let currentOtp: string | null = null;\n", "")
      .replace(/        \/\/ Reuse the verified code[^]*?connect\(twoFaEnabled \? currentOtp : null\);/, "        void connect(null);")
      .replace("currentOtp = otpBuffer;", "const submitted = otpBuffer;")
      .replace("connect(currentOtp);", "void connect(submitted);")
      .replace("disposed = true;", "disposed = true;\n      terminalLifetime.abort();");
  }
  if (/currentOtp|2fa_code["']\s*,\s*otp|params\.set\(["'](?:otp|two_factor_code)/.test(source) ||
      ![marker, "terminalLifetime.abort();", 'params.set("prepare_id", id)', 'params.set("request_id", requestID)', '"X-2FA-Code": otp', 'void connect(submitted);'].every(s => source.includes(s))) {
    throw new Error("Review upstream terminal changes before building");
  }
  return source;
}

export function patchTerminalSelector(source) {
  const endpoint = 'fetch("/api/admin/access/capabilities")';
  const projection = `const entries = (data as {data?: {nodes?: unknown}})?.data?.nodes;
        const list: TerminalClient[] = Array.isArray(entries) ? entries
          .filter(n => Array.isArray(n.modules) && n.modules.includes("terminal"))
          .map(n => ({uuid: n.uuid, name: n.name, os: ""})) : [];`;
  const result = source.replace('fetch("/api/admin/client/list")',endpoint)
    .replace('const list = Array.isArray(data) ? (data as TerminalClient[]) : [];',projection);
  if (!result.includes(endpoint) || !result.includes(projection) || result.includes("/api/admin/client/list")) {
    throw new Error("Unexpected upstream terminal selector");
  }
  return result;
}
