import { api, esc, fmt, time, reason } from "./common.js";
import { factor, takeCode, replaceRequest } from "./controls.js";

function valid(name) {
  return (
    typeof name === "string" &&
    !!name &&
    name.trim() === name &&
    ![".", ".."].includes(name) &&
    !/[\\/\x00-\x1f\x7f]/.test(name)
  );
}
async function preview(url, signal) {
  const r = await fetch(url, {
    signal: AbortSignal.any([signal, AbortSignal.timeout(30000)]),
    cache: "no-store",
    redirect: "error",
  });
  if (!r.ok) throw Object.assign(Error(), { status: r.status });
  const reader = r.body.getReader();
  const data = new Uint8Array(65537);
  let size = 0;
  try {
    while (size < data.length) {
      const { value, done } = await reader.read();
      if (done) break;
      const part = value.subarray(0, data.length - size);
      data.set(part, size);
      size += part.length;
    }
  } finally {
    await reader.cancel();
  }
  if (data.subarray(0, size).includes(0)) return "二进制内容，请下载查看";
  return (
    new TextDecoder().decode(data.subarray(0, Math.min(size, 65536))) +
    (size > 65536 ? "\n… 已截断至 64 KiB" : "")
  );
}

async function upload(url, path, file, otp, signal, progress, allowCancel) {
  const chunk_size = 1024 * 1024;
  if (file.size > 8 * 1024 ** 3) throw Error();
  const send = (operation, body, scope = signal) =>
    api(url + "?operation=" + operation, { body, signal: scope, otp, timeoutMs: 120000 });
  const init = await send("init", { path, size: file.size, chunk_size });
  if (file.size === 0 && init.complete === true) return;
  const upload_id = init.upload_id;
  if (!upload_id) throw Error();
  try {
    if (
      init.chunk_size !== chunk_size ||
      init.next_offset !== 0 ||
      init.chunk_count !== Math.ceil(file.size / chunk_size)
    )
      throw Error();
    allowCancel(true);
    for (let i = 0; i < init.chunk_count; i++) {
      const offset = i * chunk_size,
        end = Math.min(offset + chunk_size, file.size);
      const part = await send(
        "chunk&upload_id=" + encodeURIComponent(upload_id) + "&chunk_index=" + i,
        file.slice(offset, end),
      );
      if (!part.received || part.chunk_index !== i || part.next_offset !== end) throw Error();
      progress("上传 " + (i + 1) + " / " + init.chunk_count);
    }
    allowCancel(false);
    const result = await send("merge", { upload_id });
    if (result.complete !== true) throw Error();
  } catch (e) {
    // Even an aborted chunk may have created remote temporary state.
    const result = await send("cancel", { upload_id }, AbortSignal.timeout(10000)).catch(() => null);
    if (result?.cancelled === true) e.cancelled = true;
    throw e;
  }
}

export function files(root, { node, base, signal, can }) {
  const writable = can("file.write");
  root.innerHTML = `<h2>授权目录 · ${writable ? "受控读写" : "只读"}</h2>
    <p role="status"></p><fieldset class="browser"><div class="links"><button>上一级</button><button>刷新目录</button><code></code><input type="search" aria-label="过滤当前目录" placeholder="过滤当前目录"></div>
    <div class="inventory"></div><div class="selection"></div><div class="writes"></div></fieldset><button hidden>取消上传</button>`;
  const box = root.querySelector("fieldset"),
    [up, reload, cancel] = root.querySelectorAll("button");
  const list = root.querySelector(".inventory"),
    view = root.querySelector(".selection"),
    writes = root.querySelector(".writes");
  const status = root.querySelector("p"),
    filter = root.querySelector("input");
  const next = replaceRequest(signal);
  let seq = 0,
    stack = [];
  function report(msg) {
    if (!signal.aborted) status.textContent = msg;
  }
  async function rpc(action, params, scope, otp) {
    const id = String(++seq);
    const body = {
      id,
      jsonrpc: "2.0",
      method: "admin:file" + action,
      params: { uuid: node.uuid, ...params },
    };
    const r = await api("/api/rpc2", { body, signal: scope, otp, raw: true, timeoutMs: 60000 });
    if (r.error || r.id !== id || !Object.hasOwn(r, "result")) throw Error();
    return r.result;
  }
  async function open(trail, message = "") {
    const scope = next(),
      select = replaceRequest(scope);
    const dir = trail.at(-1);
    stack = trail;
    report("读取目录…");
    list.replaceChildren();
    view.replaceChildren();
    writes.replaceChildren();
    up.disabled = !dir;
    filter.value = "";
    root.querySelector("code").textContent = dir || "授权根目录";
    try {
      const entries = dir ? await rpc("List", { path: dir }, scope) : await rpc("ListRoots", {}, scope);
      if (scope.aborted) return;
      if (!Array.isArray(entries)) throw Error();
      const names = new Set(entries.map((e) => e.name));

      function controls(entry) {
        writes.replaceChildren();
        if (!dir || !writable) return;
        writes.innerHTML = `<h3>受控写入</h3><div class="links"><input placeholder="新名称（当前目录）">${factor}<button data-op="Mkdir">新建目录</button>
        ${entry ? '<button data-op="Copy">复制</button><button data-op="Move">重命名</button><button data-op="Delete">删除</button>' : ""}</div>
        <div class="links"><input type="file" aria-label="选择文件"><button data-op="Upload">上传文件</button></div><p>仅允许当前目录内的新名称。删除需在名称栏输入原名。</p>`;
        const [name, , picker] = writes.querySelectorAll("input");
        for (const button of writes.querySelectorAll("button"))
          button.onclick = async () => {
            const action = button.dataset.op,
              otp = takeCode(writes),
              file = picker.files[0];
            const child = action === "Upload" ? file?.name : name.value;
            if (!valid(child) || (action === "Delete" ? child !== entry.name : names.has(child))) {
              report("请核对名称、文件选择或同名冲突");
              return;
            }
            const target = dir + "/" + child;
            if (
              !window.confirm(
                node.name +
                  " · " +
                  button.textContent +
                  "\n" +
                  (["Move", "Copy"].includes(action) ? entry.path + " → " : "") +
                  target +
                  "\n请核对目标。删除目录将递归删除其内容，写入可能不可撤销。",
              )
            )
              return;
            box.disabled = true;
            report("正在提交…");
            const userStop = new AbortController();
            let result = "操作完成 · ";
            try {
              if (action === "Upload") {
                cancel.onclick = () => userStop.abort();
                await upload(
                  base + "/file/upload",
                  target,
                  file,
                  otp,
                  AbortSignal.any([scope, userStop.signal]),
                  report,
                  (enabled) => (cancel.hidden = !enabled),
                );
              } else {
                const ack = await rpc(
                  action,
                  ["Move", "Copy"].includes(action)
                    ? { source: entry.path, destination: target }
                    : { path: target },
                  scope,
                  otp,
                );
                if (
                  ack?.[{ Mkdir: "created", Delete: "deleted", Copy: "copied", Move: "moved" }[action]] !==
                  true
                )
                  throw Error();
              }
            } catch (e) {
              result = e.cancelled ? "Hub 已取消上传会话，请核对目标 · " : "操作未确认，请核对目标状态 · ";
            } finally {
              cancel.hidden = true;
              cancel.onclick = null;
              box.disabled = false;
            }
            if (!scope.aborted) open(trail, result);
          };
      }
      controls();
      for (const e of entries) {
        if (
          !e.path?.startsWith("/") ||
          !e.path.slice(1).split("/").every(valid) ||
          e.is_symlink ||
          (dir ? !valid(e.name) || e.path !== dir + "/" + e.name : !e.is_dir)
        )
          continue;
        const row = document.createElement("div");
        row.innerHTML = `<button>${e.is_dir ? "▸ " : ""}${esc(dir ? e.name : e.path)}</button><span>${e.is_dir ? "目录" : fmt(e.size) + " B"}</span><span>${time(e.modified_at)}</span>`;
        const choose = () => {
          const current = select();
          controls(e);
          view.innerHTML = "<h3>" + esc(e.path) + "</h3>";
          if (e.is_dir) return;
          const url = base + "/file/download?path=" + encodeURIComponent(e.path);
          view.insertAdjacentHTML(
            "beforeend",
            '<div class="links"><a class="btn" download href="' +
              esc(url) +
              '">下载</a><button>文本预览</button></div><pre hidden></pre>',
          );
          const btn = view.querySelector("button"),
            pre = view.querySelector("pre");
          btn.onclick = async () => {
            btn.disabled = true;
            pre.hidden = false;
            pre.textContent = "读取中…";
            try {
              const content = await preview(url, current);
              if (!current.aborted) pre.textContent = content || "空文件";
            } catch (err) {
              if (!current.aborted) pre.textContent = reason(err);
            }
            btn.disabled = false;
          };
        };
        row.querySelector("button").onclick = e.is_dir ? () => open([...trail, e.path]) : choose;
        if (e.is_dir && writable && dir) {
          const more = document.createElement("button");
          more.textContent = "管理";
          more.onclick = choose;
          row.append(more);
        }
        list.append(row);
      }
      report(
        message +
          list.childElementCount +
          " 项" +
          (entries.length > list.childElementCount ? " · 已隐藏链接或路径异常项" : ""),
      );
      filter.oninput = () => {
        for (const row of list.children)
          row.hidden = !row.firstChild.textContent.toLowerCase().includes(filter.value.toLowerCase());
      };
    } catch (e) {
      if (!scope.aborted) report(message + reason(e));
    }
  }
  up.onclick = () => open(stack.slice(0, -1));
  reload.onclick = () => open(stack);
  open([]);
}
