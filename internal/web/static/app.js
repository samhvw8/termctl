(() => {
  const state = {
    tab: "inbox",
    showAll: false,
    snap: { inbox: [], board: [], fleet: [] },
    postOpen: false,
    es: null,
  };

  const $ = (sel) => document.querySelector(sel);
  const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));

  function toast(msg, ms = 2600) {
    const el = $("#toast");
    el.textContent = msg;
    el.classList.remove("hidden");
    clearTimeout(el._t);
    el._t = setTimeout(() => el.classList.add("hidden"), ms);
  }

  async function api(path, opts = {}) {
    const res = await fetch(path, {
      credentials: "same-origin",
      headers: { "Content-Type": "application/json", ...(opts.headers || {}) },
      ...opts,
    });
    if (res.status === 401) {
      $("#auth-overlay").classList.remove("hidden");
      throw new Error("authentication required");
    }
    const text = await res.text();
    let data = {};
    try { data = text ? JSON.parse(text) : {}; } catch {}
    if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
    return data;
  }

  function setTab(tab) {
    state.tab = tab;
    document.querySelectorAll("[data-tab]").forEach((btn) => {
      btn.classList.toggle("active", btn.dataset.tab === tab);
    });
    ["inbox", "board", "fleet"].forEach((t) => {
      $(`#view-${t}`).classList.toggle("active", t === tab);
    });
  }

  async function loadSnapshot() {
    try {
      const q = state.showAll ? "?all=1" : "";
      state.snap = await api(`/api/snapshot${q}`);
      $("#auth-overlay").classList.add("hidden");
      render();
      connectSSE();
    } catch (e) {
      if (e.message !== "authentication required") toast(e.message);
    }
  }

  function connectSSE() {
    if (state.es) return;
    const pill = $("#sse-pill");
    const es = new EventSource("/api/events");
    state.es = es;
    es.onopen = () => {
      pill.textContent = "LIVE";
      pill.className = "pill pill-ok";
    };
    es.addEventListener("change", () => loadSnapshot());
    es.onerror = () => {
      pill.textContent = "RECONNECTING";
      pill.className = "pill pill-medium";
    };
  }

  function ttlLeft(claim) {
    if (!claim || !claim.expires_at) return "";
    const sec = Math.max(0, Math.round(claim.expires_at - Date.now() / 1000));
    return sec < 60 ? `${sec}s` : `${Math.round(sec / 60)}m`;
  }

  function renderCounts() {
    const inb = (state.snap.inbox || []).filter((x) => x.status === "pending").length;
    const brd = (state.snap.board || []).length;
    const flt = (state.snap.fleet || []).length;
    $("#cnt-inbox").textContent = inb;
    $("#mcnt-inbox").textContent = inb;
    $("#cnt-board").textContent = brd;
    $("#mcnt-board").textContent = brd;
    $("#cnt-fleet").textContent = flt;
    $("#mcnt-fleet").textContent = flt;
  }

  function renderInbox() {
    const items = state.snap.inbox || [];
    const root = $("#view-inbox");
    if (items.length === 0) {
      root.innerHTML = `<div class="empty">Inbox clear. No pending decisions or dialogs.</div>`;
      return;
    }
    root.innerHTML = `<div class="grid">${items.map((it) => {
      const isDlg = it.source === "dialog" && it.dialog;
      const ask = it.ask;
      const urgent = isDlg || (it.risk === "high" && it.status === "pending");
      const badgeCls = isDlg ? "pill-dialog" : `pill-${esc(it.risk || "medium")}`;
      const badgeTxt = isDlg ? "DIALOG" : (it.risk || "medium");
      const meta = [it.id, it.backend, it.harness, it.project].filter(Boolean).map(esc).join(" · ");
      let body = "";
      if (isDlg && it.status === "pending") {
        body = `
          <div class="actions">
            <button class="btn btn-primary" data-dlg-ans="${esc(it.dialog.target)}" data-fp="${esc(it.dialog.fingerprint)}" data-choice="1">1 · Allow</button>
            <button class="btn" data-dlg-ans="${esc(it.dialog.target)}" data-fp="${esc(it.dialog.fingerprint)}" data-choice="2">2 · Alt</button>
            <button class="btn btn-danger" data-dlg-deny="${esc(it.dialog.target)}" data-fp="${esc(it.dialog.fingerprint)}">Deny (Esc)</button>
            ${it.pane ? `<button class="btn btn-ghost" data-pane-img="${esc(it.backend)}" data-pane-id="${esc(it.pane)}">Screen</button>` : ""}
          </div>`;
      } else if (ask) {
        const opts = (ask.options || []).map((o) => `
          <button class="opt-btn ${o.recommended ? "rec" : ""}" data-pick="${esc(o.key)}" data-id="${esc(it.id)}" ${it.status !== "pending" ? "disabled" : ""}>
            <span class="opt-title">${o.recommended ? "★ " : ""}${esc(o.key)}. ${esc(o.label)}</span>
            ${o.description ? `<span class="opt-desc">${esc(o.description)}</span>` : ""}
          </button>`).join("");
        const pendingBtns = it.status === "pending" ? `
          ${opts ? `<div class="options">${opts}</div>` : `
            <div class="actions">
              <button class="btn btn-primary" data-act="approved" data-id="${esc(it.id)}">Approve</button>
              <button class="btn btn-danger" data-act="rejected" data-id="${esc(it.id)}">Reject</button>
            </div>`}
          <form class="inline-form" data-reply-form="${esc(it.id)}">
            <input type="text" placeholder="Custom reply or note..." required>
            <button class="btn" type="submit">Send</button>
          </form>
          <div class="actions">
            ${(ask.body || ask.artifact) ? `<button class="btn btn-ghost" data-inspect="${esc(it.id)}">Details / Artifact</button>` : ""}
            ${it.pane ? `<button class="btn btn-ghost" data-pane-img="${esc(it.backend)}" data-pane-id="${esc(it.pane)}">Screen</button>` : ""}
            <button class="btn btn-ghost" data-dismiss="${esc(it.id)}">Dismiss</button>
          </div>` : `
          <div class="codebox">Status: ${esc(it.status)}${ask.answer ? ` — ${esc(ask.answer.action || ask.answer.pick || "")} ${esc(ask.answer.text || "")}` : ""}</div>`;
        body = pendingBtns;
      }
      return `
        <article class="card ${urgent ? "urgent" : ""}">
          <div class="card-head">
            <div class="card-title">${esc(it.title)}</div>
            <span class="pill ${badgeCls}">${esc(badgeTxt)}</span>
          </div>
          <div class="meta">${meta}</div>
          ${it.summary ? `<p class="summary">${esc(it.summary)}</p>` : ""}
          ${body}
        </article>`;
    }).join("")}</div>`;
  }

  function renderBoard() {
    const items = state.snap.board || [];
    const root = $("#view-board");
    const postForm = state.postOpen ? `
      <form id="board-post-form" class="card" style="margin-bottom:14px">
        <div class="card-head"><strong>Post Factory Spec</strong></div>
        <input name="title" type="text" placeholder="Spec title" required>
        <input name="oracle" type="text" placeholder="Failing oracle command (e.g. go test ./...)" required>
        <input name="paths" type="text" placeholder="Declared paths (comma-separated)">
        <select name="risk">
          <option value="low">low risk</option>
          <option value="medium" selected>medium risk</option>
          <option value="high">high risk</option>
        </select>
        <textarea name="spec" placeholder="Optional spec details..."></textarea>
        <div class="actions">
          <button type="submit" class="btn btn-primary">Post Spec</button>
          <button type="button" id="cancel-post" class="btn btn-ghost">Cancel</button>
        </div>
      </form>` : "";

    const cards = items.length === 0
      ? `<div class="empty">No specs on the factory board.</div>`
      : `<div class="grid">${items.map((it) => `
          <article class="card">
            <div class="card-head">
              <div class="card-title">${esc(it.title)}</div>
              <span class="pill pill-${esc(it.status)}">${esc(it.status)}</span>
            </div>
            <div class="meta">${esc(it.id)} · risk:${esc(it.risk)} · attempts:${it.attempts || 0}</div>
            <div class="codebox">oracle: ${esc(it.oracle)}</div>
            ${(it.paths && it.paths.length) ? `<div class="meta">paths: ${esc(it.paths.join(", "))}</div>` : ""}
            ${it.claim ? `<div class="meta">claimed by ${esc(it.claim.owner)} (${ttlLeft(it.claim)} left)</div>` : ""}
            ${it.summary ? `<p class="summary">${esc(it.summary)}</p>` : ""}
            <div class="actions">
              <button class="btn" data-board-rel="${esc(it.id)}" data-status="open">Release Open</button>
              <button class="btn btn-primary" data-board-rel="${esc(it.id)}" data-status="done">Mark Done</button>
            </div>
          </article>`).join("")}</div>`;

    root.innerHTML = `
      <div class="panel-bar">
        <strong>Usenet Claim Board</strong>
        <button id="btn-new-spec" class="btn btn-primary">+ Post Spec</button>
      </div>
      ${postForm}${cards}`;
  }

  function renderFleet() {
    const panes = state.snap.fleet || [];
    const root = $("#view-fleet");
    if (panes.length === 0) {
      root.innerHTML = `<div class="empty">No live terminal panes detected across backends.</div>`;
      return;
    }
    root.innerHTML = `<div class="grid">${panes.map((p) => `
      <article class="card">
        <div class="card-head">
          <div class="card-title">${esc(p.label || p.title || p.harness)}</div>
          <span class="pill pill-muted">${esc(p.status || "idle")}</span>
        </div>
        <div class="meta">${esc(p.address)} · ${esc(p.harness)} · ${esc(p.folder)}</div>
        <div class="actions">
          <button class="btn" data-pane-img="${esc(p.backend)}" data-pane-id="${esc(p.id)}">Screenshot</button>
          <button class="btn" data-pane-txt="${esc(p.backend)}" data-pane-id="${esc(p.id)}">Text</button>
          <button class="btn btn-danger" data-pane-int="${esc(p.backend)}" data-pane-id="${esc(p.id)}">Interrupt</button>
        </div>
        <form class="inline-form" data-pane-send="${esc(p.backend)}" data-pane-id="${esc(p.id)}">
          <input type="text" placeholder="Message pane..." required>
          <button class="btn btn-primary" type="submit">Send</button>
        </form>
      </article>`).join("")}</div>`;
  }

  function render() {
    renderCounts();
    renderInbox();
    renderBoard();
    renderFleet();
  }

  function openModal(title, html) {
    $("#modal-title").textContent = title;
    $("#modal-body").innerHTML = html;
    $("#modal").classList.remove("hidden");
  }

  document.addEventListener("click", async (e) => {
    const tabBtn = e.target.closest("[data-tab]");
    if (tabBtn) return setTab(tabBtn.dataset.tab);

    if (e.target.id === "btn-refresh") return loadSnapshot();
    if (e.target.id === "modal-close" || e.target.id === "modal") return $("#modal").classList.add("hidden");
    if (e.target.id === "btn-new-spec") { state.postOpen = !state.postOpen; return renderBoard(); }
    if (e.target.id === "cancel-post") { state.postOpen = false; return renderBoard(); }

    const pick = e.target.closest("[data-pick]");
    if (pick) {
      try {
        await api(`/api/inbox/${encodeURIComponent(pick.dataset.id)}/reply`, {
          method: "POST", body: JSON.stringify({ pick: pick.dataset.pick }),
        });
        toast("Choice sent");
        loadSnapshot();
      } catch (err) { toast(err.message); }
      return;
    }

    const act = e.target.closest("[data-act]");
    if (act) {
      try {
        await api(`/api/inbox/${encodeURIComponent(act.dataset.id)}/reply`, {
          method: "POST", body: JSON.stringify({ action: act.dataset.act }),
        });
        toast(`Marked ${act.dataset.act}`);
        loadSnapshot();
      } catch (err) { toast(err.message); }
      return;
    }

    const dis = e.target.closest("[data-dismiss]");
    if (dis) {
      try {
        await api(`/api/inbox/${encodeURIComponent(dis.dataset.dismiss)}/dismiss`, { method: "POST", body: "{}" });
        toast("Dismissed");
        loadSnapshot();
      } catch (err) { toast(err.message); }
      return;
    }

    const ins = e.target.closest("[data-inspect]");
    if (ins) {
      try {
        const d = await api(`/api/inbox/${encodeURIComponent(ins.dataset.inspect)}`);
        const it = d.item;
        openModal(it.title, `
          ${it.artifact ? `<div class="meta">Artifact: ${esc(it.artifact)}</div>` : ""}
          ${it.body ? `<div class="codebox">${esc(it.body)}</div>` : ""}
          ${d.artifact_preview ? `<div class="codebox">${esc(d.artifact_preview)}</div>` : ""}
        `);
      } catch (err) { toast(err.message); }
      return;
    }

    const dlgAns = e.target.closest("[data-dlg-ans]");
    if (dlgAns) {
      try {
        await api(`/api/dialogs/${encodeURIComponent(dlgAns.dataset.dlgAns)}/answer`, {
          method: "POST",
          body: JSON.stringify({ choice: Number(dlgAns.dataset.choice), expect: dlgAns.dataset.fp }),
        });
        toast("Dialog answered");
        loadSnapshot();
      } catch (err) { toast(err.message); }
      return;
    }

    const dlgDeny = e.target.closest("[data-dlg-deny]");
    if (dlgDeny) {
      try {
        await api(`/api/dialogs/${encodeURIComponent(dlgDeny.dataset.dlgDeny)}/deny`, {
          method: "POST", body: JSON.stringify({ expect: dlgDeny.dataset.fp }),
        });
        toast("Dialog denied");
        loadSnapshot();
      } catch (err) { toast(err.message); }
      return;
    }

    const rel = e.target.closest("[data-board-rel]");
    if (rel) {
      try {
        await api(`/api/board/${encodeURIComponent(rel.dataset.boardRel)}/release`, {
          method: "POST", body: JSON.stringify({ status: rel.dataset.status }),
        });
        toast(`Board updated (${rel.dataset.status})`);
        loadSnapshot();
      } catch (err) { toast(err.message); }
      return;
    }

    const pImg = e.target.closest("[data-pane-img]");
    if (pImg) {
      const url = `/api/panes/${encodeURIComponent(pImg.dataset.paneImg)}/${encodeURIComponent(pImg.dataset.paneId)}/image?px=12&t=${Date.now()}`;
      openModal(`Screen · ${pImg.dataset.paneId}`, `<img class="screen-img" src="${url}" alt="Terminal screen">`);
      return;
    }

    const pTxt = e.target.closest("[data-pane-txt]");
    if (pTxt) {
      try {
        const d = await api(`/api/panes/${encodeURIComponent(pTxt.dataset.paneTxt)}/${encodeURIComponent(pTxt.dataset.paneId)}/read?lines=60`);
        openModal(`Text · ${pTxt.dataset.paneId}`, `<div class="codebox">${esc((d.lines || []).join("\n"))}</div>`);
      } catch (err) { toast(err.message); }
      return;
    }

    const pInt = e.target.closest("[data-pane-int]");
    if (pInt) {
      try {
        await api(`/api/panes/${encodeURIComponent(pInt.dataset.paneInt)}/${encodeURIComponent(pInt.dataset.paneId)}/interrupt`, {
          method: "POST", body: "{}",
        });
        toast("Interrupt sent");
      } catch (err) { toast(err.message); }
    }
  });

  document.addEventListener("submit", async (e) => {
    e.preventDefault();
    if (e.target.id === "auth-form") {
      const token = $("#auth-token").value;
      try {
        await api("/api/login", { method: "POST", body: JSON.stringify({ token }) });
        $("#auth-err").classList.add("hidden");
        $("#auth-overlay").classList.add("hidden");
        loadSnapshot();
      } catch (err) {
        $("#auth-err").textContent = err.message;
        $("#auth-err").classList.remove("hidden");
      }
      return;
    }

    const rep = e.target.closest("[data-reply-form]");
    if (rep) {
      const input = rep.querySelector("input");
      try {
        await api(`/api/inbox/${encodeURIComponent(rep.dataset.replyForm)}/reply`, {
          method: "POST", body: JSON.stringify({ text: input.value }),
        });
        input.value = "";
        toast("Reply delivered");
        loadSnapshot();
      } catch (err) { toast(err.message); }
      return;
    }

    if (e.target.id === "board-post-form") {
      const fd = new FormData(e.target);
      try {
        await api("/api/board", {
          method: "POST",
          body: JSON.stringify({
            title: fd.get("title"),
            oracle: fd.get("oracle"),
            paths: String(fd.get("paths") || "").split(",").map((x) => x.trim()).filter(Boolean),
            risk: fd.get("risk"),
            spec: fd.get("spec"),
          }),
        });
        state.postOpen = false;
        toast("Spec posted");
        loadSnapshot();
      } catch (err) { toast(err.message); }
      return;
    }

    const ps = e.target.closest("[data-pane-send]");
    if (ps) {
      const input = ps.querySelector("input");
      try {
        await api(`/api/panes/${encodeURIComponent(ps.dataset.paneSend)}/${encodeURIComponent(ps.dataset.paneId)}/send`, {
          method: "POST", body: JSON.stringify({ text: input.value }),
        });
        input.value = "";
        toast("Message sent");
      } catch (err) { toast(err.message); }
    }
  });

  $("#toggle-all").addEventListener("change", (e) => {
    state.showAll = e.target.checked;
    loadSnapshot();
  });

  loadSnapshot();
})();
