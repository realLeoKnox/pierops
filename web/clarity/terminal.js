import { Terminal } from "../../frontend/node_modules/@xterm/xterm/lib/xterm.mjs";
import { FitAddon } from "../../frontend/node_modules/@xterm/addon-fit/lib/addon-fit.mjs";
import { api, reason } from "./common.js";
import { factor, takeCode } from "./controls.js";

export function terminal(root, { base, signal }) {
  root.innerHTML = `<h2>WebSSH · Agent 终端</h2><p>会话由 Hub 录制。切换节点或隐藏页面会关闭连接，请先保存工作。</p>
  <div class="links">${factor}<button class="primary">连接终端</button><button hidden>恢复会话</button><button disabled>结束会话</button></div>
  <p role="status">尚未连接</p><div class="screen"></div>`;
  const [start, resume, end] = root.querySelectorAll("button");
  const status = root.querySelector("[role=status]");
  const screen = root.querySelector(".screen");
  let socket, request, term, observer, heartbeat, deadline, ready;
  function fit() {
    if (term && socket?.readyState === 1)
      socket.send(JSON.stringify({ type: "resize", cols: term.cols, rows: term.rows }));
  }
  function close() {
    clearTimeout(deadline);
    clearInterval(heartbeat);
    if (socket?.readyState === 1) socket.send('{"type":"close"}');
    socket?.close();
    socket = null;
    ready = false;
    request = null;
    observer?.disconnect();
    term?.dispose();
    term = undefined;
    screen.replaceChildren();
    start.disabled = false;
    resume.hidden = end.disabled = true;
    status.textContent = "本地连接已关闭";
  }
  async function connect(reuse) {
    if (!reuse) close();
    const otp = takeCode(root);
    start.disabled = resume.hidden = true;
    status.textContent = "正在建立受控会话…";
    try {
      const url = new URL(base + "/terminal", location.origin);
      url.protocol = location.protocol === "https:" ? "wss:" : "ws:";
      if (reuse) url.searchParams.set("request_id", request);
      else {
        const prep = await api(base + "/terminal/prepare", { method: "POST", otp, signal });
        if (signal.aborted) return;
        if (!prep.prepare_id || !(Date.parse(prep.expires_at) > Date.now())) throw Error();
        url.searchParams.set("prepare_id", prep.prepare_id);
        term = new Terminal({
          cursorBlink: true,
          scrollback: 2000,
          fontSize: 14,
          theme: { background: "#101b30", foreground: "#dbeaff" },
        });
        const addon = new FitAddon();
        term.loadAddon(addon);
        term.open(screen);
        observer = new ResizeObserver(() => {
          addon.fit();
          fit();
        });
        observer.observe(screen);
        term.onData((data) => {
          if (ready && socket?.readyState === 1) socket.send(new TextEncoder().encode(data));
        });
      }
      const ws = (socket = new WebSocket(url));
      end.disabled = false;
      ws.binaryType = "arraybuffer";
      deadline = setTimeout(() => ws.close(), 30000);
      ws.onopen = () => {
        if (socket !== ws) return;
        heartbeat = setInterval(() => {
          if (ws.readyState === 1) ws.send('{"type":"heartbeat"}');
        }, 15000);
        fit();
      };
      ws.onmessage = ({ data }) => {
        if (socket !== ws) return;
        if (typeof data === "string") {
          let control;
          try {
            control = JSON.parse(data);
          } catch {}
          if (typeof control?.request_id === "string") request = control.request_id;
          status.textContent = data.includes("offline") ? "节点离线" : "等待 Agent 接入…";
          return;
        }
        if (!ready) {
          ready = true;
          clearTimeout(deadline);
          status.textContent = "已连接 · 录制中";
          fit();
          term.focus();
        }
        term.write(new Uint8Array(data));
      };
      ws.onclose = () => {
        if (socket !== ws) return;
        clearTimeout(deadline);
        clearInterval(heartbeat);
        socket = null;
        if (reuse && !ready) request = null;
        ready = false;
        start.disabled = false;
        resume.hidden = !request;
        status.textContent = request ? "连接中断，可尝试恢复原会话" : "连接失败，请重新准备";
      };
    } catch (e) {
      close();
      status.textContent = e.status === 401 ? "请核对动态码或重新登录" : reason(e);
    }
  }
  start.onclick = () => connect(false);
  resume.onclick = () => connect(true);
  end.onclick = close;
  signal.addEventListener("abort", close, { once: true });
}
