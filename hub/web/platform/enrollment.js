(function () {
  const $ = (id) => document.getElementById(id);

  function esc(v) {
    return String(v == null ? "" : v)
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;");
  }

  async function apiJSON(url, opts) {
    opts = Object.assign({}, opts || {});
    if (opts.method && opts.method !== "GET") {
      opts.headers = Object.assign({}, opts.headers || {});
      const code = $("sensitiveCode").value.trim();
      if (code) opts.headers["X-2FA-Code"] = code;
    }
    const res = await fetch(url, Object.assign({ credentials: "same-origin" }, opts || {}));
    const body = await res.json().catch(() => ({}));
    if (!res.ok || body.status === "error") {
      throw new Error(body.message || ("HTTP " + res.status));
    }
    if (opts.method && opts.method !== "GET") $("sensitiveCode").value = "";
    return body.data;
  }

  async function refreshAll() {
    $("msg").textContent = "";
    try {
      const gData = await apiJSON("/api/admin/enrollment/grants");
      $("pkiStatus").textContent = gData.pki_enabled ? "PKI 已启用" : "PKI 未配置（已禁用）";
      $("pkiStatus").className = "badge " + (gData.pki_enabled ? "ok" : "warn");

      const grants = gData.grants || [];
      $("grantsBody").innerHTML = grants.map((g) => {
        const revBtn = g.status === "pending"
          ? `<button class="danger" data-revoke="${esc(g.grant_id)}">撤销</button>`
          : "-";
        return `<tr>
          <td><code>${esc(g.grant_id)}</code></td>
          <td><code>${esc(g.node_uuid)}</code></td>
          <td>${esc(g.node_name)}</td>
          <td>${esc(g.enrollment_purpose)}</td>
          <td><span class="badge">${esc(g.status)}</span></td>
          <td>${esc(g.expires_at)}</td>
          <td><code>${esc(g.issued_certificate_serial || "-")}</code></td>
          <td>${revBtn}</td>
        </tr>`;
      }).join("") || `<tr><td colspan="8" style="color:var(--muted)">暂无记录</td></tr>`;

      document.querySelectorAll("[data-revoke]").forEach((btn) => {
        btn.addEventListener("click", async () => {
          try {
            await apiJSON(`/api/admin/enrollment/grants/${encodeURIComponent(btn.dataset.revoke)}/revoke`, {
              method: "POST",
              headers: { "Content-Type": "application/json" },
              body: JSON.stringify({ reason: "revoked_via_ui" })
            });
            refreshAll();
          } catch (e) {
            $("msg").textContent = e.message;
          }
        });
      });

      const idData = await apiJSON("/api/admin/enrollment/identities");
      const idStatus = {};
      (idData.identities || []).forEach((i) => { idStatus[i.node_uuid] = i.status; });
      const certs = idData.certificates || [];
      $("identitiesBody").innerHTML = certs.map((c) => `<tr>
        <td><code>${esc(c.node_uuid)}</code></td>
        <td>${esc(c.trust_domain)}</td>
        <td><span class="badge">${esc(idStatus[c.node_uuid] || c.status)}</span></td>
        <td><code>${esc(c.serial_number)}</code></td>
        <td><code>${esc((c.cert_fingerprint || "").slice(0, 24))}...</code></td>
        <td><code>${esc((c.public_key_fingerprint || "").slice(0, 24))}...</code></td>
        <td>${esc(c.not_after)}</td>
      </tr>`).join("") || `<tr><td colspan="7" style="color:var(--muted)">暂无已登记节点证书</td></tr>`;

      const audits = await apiJSON("/api/admin/enrollment/audits");
      $("auditsBody").innerHTML = (audits || []).map((a) => `<tr>
        <td>${esc(a.created_at)}</td>
        <td>${esc(a.event_type)}</td>
        <td>${esc(a.outcome)}</td>
        <td><code>${esc(a.grant_id || "-")}</code></td>
        <td><code>${esc(a.node_uuid || "-")}</code></td>
        <td>${esc(a.detail || "")}</td>
      </tr>`).join("") || `<tr><td colspan="6" style="color:var(--muted)">暂无审计记录</td></tr>`;
    } catch (e) {
      $("msg").textContent = e.message;
    }
  }

  $("createBtn").addEventListener("click", async () => {
    $("msg").textContent = "";
    $("tokenBox").style.display = "none";
    const caps = $("caps").value.split(",").map((s) => s.trim()).filter(Boolean);
    try {
      const data = await apiJSON("/api/admin/enrollment/grants", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          node_name: $("nodeName").value.trim(),
          enrollment_purpose: $("purpose").value,
          ttl_minutes: Number($("ttlMinutes").value) || 15,
          allowed_initial_capabilities: caps
        })
      });
      $("onceToken").textContent = data.token;
      $("onceUUID").textContent = data.grant.node_uuid;
      $("onceDomain").textContent = data.grant.trust_domain;
      $("tokenBox").style.display = "block";
      refreshAll();
    } catch (e) {
      $("msg").textContent = e.message;
    }
  });

  $("refreshBtn").addEventListener("click", refreshAll);
  refreshAll();
})();
