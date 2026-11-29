// Applied to the pinned upstream UI at build time. No OTP is persisted.
const nativeFetch = window.fetch.bind(window);
async function smallJSON(response: Response): Promise<unknown> {
  if (!response.headers.get("content-type")?.includes("application/json")) return null;
  const reader = response.clone().body?.getReader();
  if (!reader) return null;
  const chunks: Uint8Array[] = []; let size = 0;
  try {
    while (true) {
      const part = await reader.read(); if (part.done) break;
      size += part.value.byteLength;
      if (size > 65536) { void reader.cancel().catch(() => {}); return null; }
      chunks.push(part.value);
    }
    const raw = new Uint8Array(size); let offset = 0;
    for (const chunk of chunks) { raw.set(chunk, offset); offset += chunk.byteLength; }
    return JSON.parse(new TextDecoder().decode(raw));
  } catch { return null; } finally { reader.releaseLock(); }
}
window.fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
  const original = input instanceof Request ? input : null;
  const url = new URL(original ? original.url : String(input), window.location.href);
  if (url.origin !== window.location.origin || (!url.pathname.startsWith("/api/admin/") && url.pathname !== "/api/rpc2")) return nativeFetch(input, init);
  const options: RequestInit = { ...init, redirect: "error" };
  const headers = new Headers(options.headers || original?.headers);
  let method = String(options.method || original?.method || "GET").toUpperCase();
  if (method === "GET" && url.pathname === "/api/admin/theme/set") {
    method = "POST"; options.method = method; options.body = "{}";
    headers.set("Content-Type", "application/json");
  }
  headers.set("X-Requested-With", "PierOps"); options.headers = headers;
  // Request bodies backed by arbitrary streams cannot be safely retried.
  const retryable = !original && !(typeof options.body === "string" && options.body.trimStart().startsWith("["));
  const response = await nativeFetch(input, options);
  if (!retryable || headers.has("X-2FA-Code") || headers.has("Authorization")) return response;
  const payload = await smallJSON(response) as { message?: string; error?: { message?: string } } | null;
  const message = payload?.error?.message || payload?.message || "";
  if (!/2fa code is required|sensitive operation verification required/i.test(message)) return response;
  const code = window.prompt("此操作需要二次验证，请输入当前验证码：");
  if (!code?.trim()) return response;
  headers.set("X-2FA-Code", code.trim());
  return nativeFetch(input, { ...options, headers });
};
export {};
