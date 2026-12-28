const WEBAUTHN_KEY = "felis-mock-webauthn";
const TOOLS_OPEN_KEY = "felis-mock-open";
const TOOLS_POS_KEY = "felis-mock-pos";

const params = new URLSearchParams(location.search);
if (params.get("mocktools") === "1") {
  try {
    sessionStorage.setItem("felis-mocktools", "1");
  } catch {
    // ignore storage errors
  }
}

const forceMount = (() => {
  try {
    return params.get("mocktools") === "1" || sessionStorage.getItem("felis-mocktools") === "1";
  } catch {
    return params.get("mocktools") === "1";
  }
})();

function getWebAuthnMode() {
  try {
    const saved = localStorage.getItem(WEBAUTHN_KEY);
    return saved === "cancel" || saved === "empty" || saved === "native" ? saved : "ok";
  } catch {
    return "ok";
  }
}

function setWebAuthnMode(mode) {
  try {
    localStorage.setItem(WEBAUTHN_KEY, mode);
  } catch {
    // ignore storage errors
  }
}

function installWebAuthnShim() {
  const creds = navigator.credentials;
  const nativeGet = creds?.get ? creds.get.bind(creds) : null;
  const nativeCreate = creds?.create ? creds.create.bind(creds) : null;
  const toBuf = (str) => new TextEncoder().encode(str).buffer;

  const syntheticGet = async (options) => {
    const mode = getWebAuthnMode();
    if (mode === "native") {
      if (!nativeGet) throw new DOMException("Native WebAuthn unavailable", "NotSupportedError");
      return nativeGet(options);
    }
    if (mode === "cancel") {
      throw new DOMException("The operation either timed out or was not allowed.", "NotAllowedError");
    }
    if (mode === "empty") return null;

    const challenge = typeof options?.publicKey?.challenge === "string" ? options.publicKey.challenge : "mock-challenge";
    const clientData = JSON.stringify({ type: "webauthn.get", challenge, origin: location.origin });
    return {
      id: "mock-passkey-1",
      rawId: toBuf("mock-passkey-1"),
      type: "public-key",
      authenticatorAttachment: "platform",
      getClientExtensionResults: () => ({}),
      response: {
        clientDataJSON: toBuf(clientData),
        authenticatorData: toBuf("mock-auth-data-37bytes-placeholder-padding"),
        signature: toBuf("mock-signature"),
        userHandle: toBuf("mock_user_id"),
      },
    };
  };

  const syntheticCreate = async (options) => {
    const mode = getWebAuthnMode();
    if (mode === "native") {
      if (!nativeCreate) throw new DOMException("Native WebAuthn unavailable", "NotSupportedError");
      return nativeCreate(options);
    }
    if (mode === "cancel") {
      throw new DOMException("The operation either timed out or was not allowed.", "NotAllowedError");
    }
    if (mode === "empty") return null;

    const challenge = typeof options?.publicKey?.challenge === "string" ? options.publicKey.challenge : "mock-challenge";
    const clientData = JSON.stringify({ type: "webauthn.create", challenge, origin: location.origin });
    return {
      id: "mock-passkey-new",
      rawId: toBuf("mock-passkey-new"),
      type: "public-key",
      authenticatorAttachment: "platform",
      getClientExtensionResults: () => ({}),
      response: {
        clientDataJSON: toBuf(clientData),
        attestationObject: toBuf("mock-attestation-object"),
        getTransports: () => ["internal"],
      },
    };
  };

  Object.defineProperty(navigator, "credentials", {
    configurable: true,
    value: {
      get: syntheticGet,
      create: syntheticCreate,
      preventSilentAccess: () => Promise.resolve(),
      store: (c) => Promise.resolve(c),
    },
  });
}

function safeNextPath() {
  const next = new URLSearchParams(location.search).get("next") || "/";
  return next.startsWith("/") && !next.startsWith("//") && !next.startsWith("/\\") ? next : "/";
}

function routeServerName() {
  const m = /^\/servers\/([a-z0-9-]+)(?:\/|$)/.exec(location.pathname);
  return m ? m[1] : null;
}

const SETUP_AUTOFILL_DEFAULTS = {
  "setup-email": "owner@mock.felis.local",
  "setup-verify-email": "owner@mock.felis.local",
  "setup-verify-code": "123456",
  "setup-totp-code": "123456",
  "access-tunnel-token": "eyJhIjoibW9jay1hY2NvdW50IiwidCI6Im1vY2stdHVubmVsLWlkIiwicyI6Im1vY2stc2VjcmV0In0=",
};

function installSetupAutofill() {
  const filled = new WeakSet();
  const valueSetter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")?.set;
  if (!valueSetter) return;

  const sweep = () => {
    for (const [id, fallback] of Object.entries(SETUP_AUTOFILL_DEFAULTS)) {
      const input = document.getElementById(id);
      if (!(input instanceof HTMLInputElement) || filled.has(input)) continue;
      filled.add(input);
      if (input.value) continue;
      valueSetter.call(input, fallback);
      input.dispatchEvent(new Event("input", { bubbles: true }));
    }
  };

  // Pre-fill required setup inputs once on mount so dev mock forms pass in one click without fighting manual edits.
  const observer = new MutationObserver(sweep);
  const start = () => {
    if (!document.body) return;
    observer.observe(document.body, { childList: true, subtree: true });
    sweep();
  };
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", start);
  else start();
}

const STYLES = `
:host {
  all: initial;
  color-scheme: light;
  font-family: ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
  --mock-bg: #ffffff;
  --mock-fg: #09090b;
  --mock-muted: #f4f4f5;
  --mock-muted-fg: #71717a;
  --mock-border: #e4e4e7;
  --mock-primary: #16a34a;
  --mock-primary-fg: #ffffff;
  --mock-warn: #d97706;
  --mock-danger: #dc2626;
  --mock-shadow: 0 18px 45px rgba(0, 0, 0, 0.16);
}
:host([data-theme="dark"]) {
  color-scheme: dark;
  --mock-bg: #111114;
  --mock-fg: #fafafa;
  --mock-muted: #1e1e23;
  --mock-muted-fg: #a1a1aa;
  --mock-border: #27272a;
  --mock-primary: #22c55e;
  --mock-primary-fg: #052e16;
  --mock-warn: #f59e0b;
  --mock-danger: #ef4444;
  --mock-shadow: 0 20px 55px rgba(0, 0, 0, 0.55);
}
* { box-sizing: border-box; }
.wrap {
  position: fixed;
  right: 14px;
  bottom: 14px;
  z-index: 2147483000;
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 8px;
  color: var(--mock-fg);
  font-size: 12px;
  line-height: 1.45;
}
.bar, .pill, .panel {
  background: var(--mock-bg);
  border: 1px solid var(--mock-border);
  border-radius: 12px;
  box-shadow: var(--mock-shadow);
}
.bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  padding: 8px 10px;
  max-width: calc(100vw - 28px);
}
.bar-title {
  font-weight: 600;
  color: var(--mock-fg);
  margin-right: 4px;
}
.pill {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  padding: 6px 12px;
  border-radius: 999px;
  font-size: 12px;
  font-weight: 500;
  cursor: pointer;
  color: var(--mock-fg);
}
.pill:hover { background: var(--mock-muted); }
.dot { width: 7px; height: 7px; border-radius: 999px; background: var(--mock-primary); }
.dot.warn { background: var(--mock-warn); }
.panel {
  width: min(390px, calc(100vw - 28px));
  max-height: min(76vh, 620px);
  display: flex;
  flex-direction: column;
  overflow: hidden;
}
.head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 10px 12px;
  border-bottom: 1px solid var(--mock-border);
  font-weight: 600;
  cursor: grab;
  user-select: none;
  touch-action: none;
}
.head.dragging, .pill.dragging { cursor: grabbing; }
.pill { user-select: none; touch-action: none; }
.head-meta { font-weight: 400; color: var(--mock-muted-fg); font-size: 11px; margin-left: 6px; }
.tabs {
  display: grid;
  grid-template-columns: repeat(4, 1fr);
  border-bottom: 1px solid var(--mock-border);
  background: var(--mock-muted);
}
.tab {
  border: none;
  border-radius: 0;
  background: transparent;
  color: var(--mock-muted-fg);
  padding: 7px 4px;
  font-size: 12px;
  font-weight: 500;
  cursor: pointer;
}
.tab.active {
  color: var(--mock-fg);
  background: var(--mock-bg);
  box-shadow: inset 0 -2px 0 var(--mock-primary);
}
.body {
  padding: 12px;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.sec-title {
  font-size: 11px;
  font-weight: 600;
  color: var(--mock-muted-fg);
  margin-bottom: 6px;
}
.row { display: flex; flex-wrap: wrap; gap: 6px; align-items: center; }
.grid2 { display: grid; grid-template-columns: 1fr 1fr; gap: 6px; }
button, select {
  font: inherit;
  border-radius: 7px;
  border: 1px solid var(--mock-border);
  background: var(--mock-bg);
  color: var(--mock-fg);
  padding: 5px 9px;
  cursor: pointer;
}
button:hover { background: var(--mock-muted); }
button.primary {
  background: var(--mock-primary);
  color: var(--mock-primary-fg);
  border-color: transparent;
  font-weight: 600;
}
button.primary:hover { filter: brightness(0.95); }
button.active {
  border-color: var(--mock-primary);
  background: color-mix(in srgb, var(--mock-primary) 14%, var(--mock-bg));
  font-weight: 600;
}
button.danger { color: var(--mock-danger); border-color: color-mix(in srgb, var(--mock-danger) 40%, var(--mock-border)); }
select { width: 100%; padding: 5px 8px; }
input[type="checkbox"] { accent-color: var(--mock-primary); }
.kv {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 4px 0;
}
.muted { color: var(--mock-muted-fg); font-size: 11px; }
.toggle { display: inline-flex; align-items: center; gap: 6px; cursor: pointer; }
.icon-btn { border: none; background: transparent; color: var(--mock-muted-fg); padding: 2px 6px; font-size: 14px; }
`;

function initMockDevtools() {
  installWebAuthnShim();
  installSetupAutofill();

  const host = document.createElement("div");
  host.id = "felis-mock-devtools-host";
  const shadow = host.attachShadow({ mode: "open" });
  const styleEl = document.createElement("style");
  styleEl.textContent = STYLES;
  const root = document.createElement("div");
  root.className = "wrap";
  shadow.append(styleEl, root);

  const syncTheme = () => {
    host.setAttribute("data-theme", document.documentElement.classList.contains("dark") ? "dark" : "light");
  };
  syncTheme();
  new MutationObserver(syncTheme).observe(document.documentElement, { attributes: true, attributeFilter: ["class"] });

  const mount = () => {
    if (document.body && !document.body.contains(host)) document.body.appendChild(host);
  };
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", mount);
  else mount();

  let state = null;
  let open = (() => {
    try { return localStorage.getItem(TOOLS_OPEN_KEY) === "1"; } catch { return false; }
  })();
  let pos = (() => {
    try {
      const raw = localStorage.getItem(TOOLS_POS_KEY);
      if (!raw) return null;
      const parsed = JSON.parse(raw);
      if (typeof parsed?.left === "number" && typeof parsed?.top === "number") return parsed;
    } catch {}
    return null;
  })();

  const clampAndApplyPos = () => {
    if (!pos) {
      root.style.left = "";
      root.style.top = "";
      root.style.right = "14px";
      root.style.bottom = "14px";
      return;
    }
    const rect = root.getBoundingClientRect();
    if (rect.width === 0 || rect.height === 0) return;
    const pad = 12;
    const maxLeft = Math.max(pad, window.innerWidth - rect.width - pad);
    const maxTop = Math.max(pad, window.innerHeight - rect.height - pad);
    pos = {
      left: Math.min(Math.max(pad, pos.left), maxLeft),
      top: Math.min(Math.max(pad, pos.top), maxTop),
    };
    root.style.left = `${pos.left}px`;
    root.style.top = `${pos.top}px`;
    root.style.right = "auto";
    root.style.bottom = "auto";
  };

  let suppressNextClick = false;
  const attachDrag = (handle) => {
    handle.addEventListener("pointerdown", (e) => {
      if (e.button !== 0) return;
      if (handle.classList.contains("head") && e.target instanceof Element && e.target.closest("button")) return;
      const rect = root.getBoundingClientRect();
      const startX = e.clientX;
      const startY = e.clientY;
      const originLeft = rect.left;
      const originTop = rect.top;
      let moved = false;
      handle.setPointerCapture(e.pointerId);

      const onMove = (ev) => {
        const dx = ev.clientX - startX;
        const dy = ev.clientY - startY;
        if (!moved && Math.hypot(dx, dy) > 4) {
          moved = true;
          handle.classList.add("dragging");
        }
        if (!moved) return;
        pos = { left: originLeft + dx, top: originTop + dy };
        clampAndApplyPos();
      };

      const onUp = (ev) => {
        handle.classList.remove("dragging");
        if (handle.hasPointerCapture(ev.pointerId)) handle.releasePointerCapture(ev.pointerId);
        handle.removeEventListener("pointermove", onMove);
        handle.removeEventListener("pointerup", onUp);
        handle.removeEventListener("pointercancel", onUp);
        if (moved) {
          suppressNextClick = true;
          setTimeout(() => { suppressNextClick = false; }, 0);
          try { localStorage.setItem(TOOLS_POS_KEY, JSON.stringify(pos)); } catch {}
        }
      };

      handle.addEventListener("pointermove", onMove);
      handle.addEventListener("pointerup", onUp);
      handle.addEventListener("pointercancel", onUp);
    });
  };
  let activeTab = "auth";
  let selectedServer = routeServerName() || "survival";
  let selectedFault = "clear";

  const postMock = async (path, body = {}) => {
    await fetch(`/api/v1/__mock/${path}`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
    await refresh();
  };

  const refresh = async () => {
    try {
      const res = await fetch("/api/v1/__mock/state");
      if (res.ok) state = await res.json();
    } catch {
      // ignore transient Vite restarts
    }
    const routeSrv = routeServerName();
    if (routeSrv && state?.servers?.some((s) => s.name === routeSrv)) {
      selectedServer = routeSrv;
    } else if (state?.servers?.length && !state.servers.some((s) => s.name === selectedServer)) {
      selectedServer = state.servers[0].name;
    }
    render();
  };

  const quickSignIn = async (account) => {
    await postMock("session", { account });
    if (location.pathname === "/login") {
      location.assign(safeNextPath());
    } else {
      location.reload();
    }
  };

  const startSetup = async (mailAvailable) => {
    const res = await fetch("/api/v1/__mock/setup/prepare", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ mailAvailable }),
    });
    const data = await res.json();
    location.assign(data.url);
  };

  const completeSetup = async () => {
    await postMock("setup/complete");
    if (location.pathname === "/setup") location.reload();
    else location.assign("/admin/platform");
  };

  const setOpen = (next) => {
    open = next;
    try { localStorage.setItem(TOOLS_OPEN_KEY, next ? "1" : "0"); } catch {}
    render();
  };

  const el = (tag, attrs = {}, ...children) => {
    const node = document.createElement(tag);
    for (const [k, v] of Object.entries(attrs)) {
      if (v === undefined || v === null || v === false) continue;
      if (k === "class") node.className = v;
      else if (k.startsWith("on")) node.addEventListener(k.slice(2).toLowerCase(), v);
      else if (k === "checked") node.checked = Boolean(v);
      else if (k === "value") node.value = String(v);
      else node.setAttribute(k, String(v));
    }
    for (const child of children.flat()) {
      if (child == null || child === false) continue;
      node.append(typeof child === "string" || typeof child === "number" ? document.createTextNode(String(child)) : child);
    }
    return node;
  };

  const renderAuthTab = () => {
    const cur = state.currentAccount;
    const cfg = state.mockConfig;
    const wbMode = getWebAuthnMode();
    return el("div", {},
      el("div", {},
        el("div", { class: "sec-title" }, "一键切换会话（含已验证凭证）"),
        el("div", { class: "grid2" },
          ["owner", "admin", "linked", "user"].map((id) =>
            el("button", {
              type: "button",
              class: cur?.id === id ? "active" : "",
              onClick: () => void quickSignIn(id),
            }, id === "owner" ? "Owner" : id === "admin" ? "Admin" : id === "linked" ? "Linked（已绑玩家）" : "User（未绑用户）"),
          ),
        ),
        el("div", { class: "row", style: "margin-top:6px" },
          el("button", {
            type: "button",
            class: "danger",
            onClick: async () => { await postMock("session", { account: null }); location.assign("/login"); },
          }, "退出登录"),
          !cur && el("span", { class: "muted" }, "当前未登录"),
        ),
      ),
      el("div", { style: "margin-top:10px" },
        el("div", { class: "sec-title" }, "WebAuthn Passkey 浏览器模拟"),
        el("div", { class: "row" },
          [
            ["ok", "自动通过"],
            ["cancel", "模拟取消"],
            ["empty", "空凭证"],
            ["native", "浏览器原生"],
          ].map(([mode, label]) =>
            el("button", {
              type: "button",
              class: wbMode === mode ? "active" : "",
              onClick: () => { setWebAuthnMode(mode); render(); },
            }, label),
          ),
        ),
      ),
      el("div", { style: "margin-top:10px" },
        el("div", { class: "sec-title" }, "登录门户与首装向导"),
        el("div", { class: "kv" },
          el("label", { class: "toggle" },
            el("input", { type: "checkbox", checked: !cfg.ownerBound, onChange: async (e) => { await postMock("config", { mockConfig: { ownerBound: !e.target.checked } }); location.reload(); } }),
            "未绑定 Owner 提示态",
          ),
          el("label", { class: "toggle" },
            el("input", { type: "checkbox", checked: cfg.adminHostname, onChange: async (e) => { await postMock("config", { mockConfig: { adminHostname: e.target.checked } }); location.reload(); } }),
            "专属管理域名",
          ),
          el("label", { class: "toggle" },
            el("input", { type: "checkbox", checked: cfg.playerAddress, onChange: async (e) => { await postMock("config", { mockConfig: { playerAddress: e.target.checked } }); location.reload(); } }),
            "从普通面板地址访问",
          ),
        ),
        el("div", { class: "kv" },
          el("label", { class: "toggle" },
            el("input", { type: "checkbox", checked: cfg.opAutoApproveMs <= 500, onChange: (e) => void postMock("config", { mockConfig: { opAutoApproveMs: e.target.checked ? 500 : 9000 } }) }),
            "OP 登录 0.5 秒自动批准",
          ),
          el("button", { type: "button", onClick: () => void postMock("op-approve") }, `立即批准待审 OP（${state.pendingOpLogins}）`),
        ),
        el("div", { class: "row", style: "margin-top:6px" },
          el("button", { type: "button", onClick: () => void startSetup(true) }, "首装（含 SMTP）"),
          el("button", { type: "button", onClick: () => void startSetup(false) }, "首装（无 SMTP）"),
          el("button", { type: "button", class: "primary", onClick: () => void completeSetup() }, "一键完成初始化"),
        ),
      ),
      el("div", { style: "margin-top:10px" },
        el("div", { class: "sec-title" }, "Owner 认证凭据状态（点击切换）"),
        el("div", { class: "row" },
          [
            ["hasPasskey", "Passkey", Boolean(cfg.setup?.hasPasskey)],
            ["hasTOTP", "TOTP", Boolean(cfg.setup?.hasTOTP)],
            ["emailVerified", "邮箱已验", Boolean(cfg.setup?.emailVerified)],
            ["hasPassword", "应急密码", Boolean(cfg.setup?.hasPassword)],
          ].map(([key, label, active]) => {
            let cls = "";
            if (active) cls = key === "hasPassword" ? "danger active" : "active";
            return el("button", {
              type: "button",
              class: cls,
              onClick: async () => {
                const patch = { [key]: !active };
                if (key === "emailVerified" && !active && !cfg.setup?.email) {
                  patch.email = "owner@mock.felis.local";
                }
                await postMock("config", { mockConfig: { setup: patch } });
                location.reload();
              },
            }, label);
          }),
          el("button", {
            type: "button",
            class: "danger",
            onClick: async () => {
              await postMock("config", {
                mockConfig: {
                  setup: { hasPasskey: false, hasTOTP: false, emailVerified: false, hasPassword: false },
                },
              });
              location.reload();
            },
          }, "清空"),
        ),
      ),
    );
  };

  const renderScenarioTab = () => {
    const f = state.features;
    const cfg = state.mockConfig;
    const ss = state.selfService;
    const selfMode = !ss.enabled ? "disabled" : ss.max_servers === 0 ? "full" : "enabled";
    const scenarios = [
      ["default", "默认集群"],
      ["empty", "零服引导"],
      ["team", "团队模式"],
      ["community", "社区完整"],
      ["distributed", "分布式节点"],
      ["nano", "Nano 模式"],
    ];
    return el("div", {},
      el("div", {},
        el("div", { class: "sec-title" }, "一键场景预设"),
        el("div", { class: "grid2" },
          scenarios.map(([id, label]) =>
            el("button", {
              type: "button",
              class: cfg.activeScenario === id ? "active" : "",
              onClick: async () => { await postMock("scenario", { scenario: id }); location.reload(); },
            }, label),
          ),
        ),
      ),
      el("div", { style: "margin-top:10px" },
        el("div", { class: "sec-title" }, "运行时特性开关"),
        el("div", { class: "kv" },
          el("span", {}, "运行主模式"),
          el("div", { class: "row" },
            ["team", "community"].map((m) =>
              el("button", {
                type: "button",
                class: f.mode === m ? "active" : "",
                onClick: async () => { await postMock("config", { features: { mode: m } }); location.reload(); },
              }, m === "team" ? "团队模式" : "社区模式"),
            ),
          ),
        ),
        el("div", { class: "kv" },
          el("label", { class: "toggle" },
            el("input", { type: "checkbox", checked: f.useLobby, onChange: async (e) => { await postMock("config", { features: { useLobby: e.target.checked } }); location.reload(); } }),
            "大厅服",
          ),
          el("label", { class: "toggle" },
            el("input", { type: "checkbox", checked: f.customImages, onChange: async (e) => { await postMock("config", { features: { customImages: e.target.checked } }); location.reload(); } }),
            "自定义镜像构建",
          ),
          el("label", { class: "toggle" },
            el("input", { type: "checkbox", checked: f.allowSubmissions, disabled: !f.customImages, onChange: async (e) => { await postMock("config", { features: { allowSubmissions: e.target.checked } }); location.reload(); } }),
            "允许投稿",
          ),
        ),
        el("div", { class: "kv" },
          el("label", { class: "toggle" },
            el("input", { type: "checkbox", checked: cfg.distributed, onChange: async (e) => { await postMock("config", { mockConfig: { distributed: e.target.checked } }); location.reload(); } }),
            "分布式多节点",
          ),
          el("div", { class: "row" },
            el("span", { class: "muted" }, "成员自助建服"),
            [["enabled", "开启"], ["full", "配额已满"], ["disabled", "关闭"]].map(([val, label]) =>
              el("button", {
                type: "button",
                class: selfMode === val ? "active" : "",
                onClick: async () => { await postMock("config", { selfService: val }); location.reload(); },
              }, label),
            ),
          ),
        ),
      ),
    );
  };

  const renderServerTab = () => {
    const servers = state.servers || [];
    const curSrv = servers.find((s) => s.name === selectedServer);
    if (!curSrv) return el("p", { class: "muted" }, "当前集群没有服务器实例，可在「场景」页切换非空集群。");

    const faults = [
      ["clear", "恢复正常运行"],
      ["image_pull", "ImagePullBackOff 镜像拉取失败"],
      ["unschedulable_mem", "Unschedulable 内存不足"],
      ["unschedulable_cpu", "Unschedulable CPU 不足"],
      ["unschedulable_pvc", "Unschedulable 存储卷异常"],
      ["oom", "OOMKilled 退出码 137"],
      ["crash_loop", "CrashLoopBackOff 反复崩溃"],
      ["software_install", "服务端软件安装失败"],
      ["container_config", "CreateContainerConfigError 配置错误"],
      ["pod_missing", "GamePodMissing Pod 丢失"],
      ["disk_full", "DiskFull 磁盘配额满"],
      ["hibernation_blocked", "休眠唤醒节点内存不足"],
      ["crash_limit", "CrashLimit 超限停服"],
    ];
    const currentCollab = (accountId) =>
      (curSrv.collaborators || []).find((c) => c.username === accountId)?.role ?? "";

    return el("div", {},
      el("div", {},
        el("div", { class: "sec-title" }, "目标服务器"),
        el("select", {
          value: selectedServer,
          onChange: (e) => { selectedServer = e.target.value; render(); },
        }, servers.map((s) => el("option", { value: s.name, selected: s.name === selectedServer }, `${s.displayName} (${s.name} · ${s.phase})`))),
      ),
      el("div", { style: "margin-top:10px" },
        el("div", { class: "sec-title" }, "快速切换运行状态"),
        el("div", { class: "row" },
          ["Running", "Starting", "Stopped", "Hibernated", "Failed"].map((phase) =>
            el("button", {
              type: "button",
              class: curSrv.phase === phase ? "active" : "",
              onClick: async () => { await postMock("server", { name: selectedServer, phase }); location.reload(); },
            }, phase),
          ),
        ),
      ),
      el("div", { style: "margin-top:10px" },
        el("div", { class: "sec-title" }, "单服故障注入（触发双层诊断卡）"),
        el("div", { class: "row", style: "flex-wrap:nowrap" },
          el("select", {
            value: selectedFault,
            onChange: (e) => { selectedFault = e.target.value; },
          }, faults.map(([id, label]) => el("option", { value: id, selected: id === selectedFault }, label))),
          el("button", {
            type: "button",
            class: "primary",
            style: "flex-shrink:0",
            onClick: async () => { await postMock("server", { name: selectedServer, fault: selectedFault }); location.reload(); },
          }, "应用"),
        ),
      ),
      el("div", { style: "margin-top:10px" },
        el("div", { class: "sec-title" }, "权限保护与协作者"),
        el("div", { class: "kv" },
          el("label", { class: "toggle" },
            el("input", { type: "checkbox", checked: curSrv.protected, onChange: async (e) => { await postMock("server", { name: selectedServer, protected: e.target.checked }); location.reload(); } }),
            "服务器保护",
          ),
        ),
        ["user", "admin"].map((accId) =>
          el("div", { class: "kv" },
            el("span", {}, `协作者 ${accId}`),
            el("div", { class: "row" },
              [["", "无"], ["operator", "操作员"], ["manager", "管理组"]].map(([role, label]) =>
                el("button", {
                  type: "button",
                  class: currentCollab(accId) === role ? "active" : "",
                  onClick: async () => { await postMock("server", { name: selectedServer, collaborator: { userId: accId, role: role || null } }); location.reload(); },
                }, label),
              ),
            ),
          ),
        ),
      ),
    );
  };

  const renderNetworkTab = () => {
    const cfg = state.mockConfig;
    return el("div", {},
      el("div", {},
        el("div", { class: "sec-title" }, "接口延迟模拟"),
        el("div", { class: "row" },
          [0, 300, 1200].map((ms) =>
            el("button", {
              type: "button",
              class: cfg.latencyMs === ms ? "active" : "",
              onClick: () => void postMock("config", { mockConfig: { latencyMs: ms } }),
            }, `${ms} ms`),
          ),
        ),
      ),
      el("div", { style: "margin-top:10px" },
        el("div", { class: "sec-title" }, "启停过渡与异常响应"),
        el("div", { class: "kv" },
          el("label", { class: "toggle" },
            el("input", { type: "checkbox", checked: cfg.autoFinishStart, onChange: (e) => void postMock("config", { mockConfig: { autoFinishStart: e.target.checked } }) }),
            "开机自动推进启动阶段至 Running",
          ),
        ),
        el("div", { class: "kv" },
          el("label", { class: "toggle" },
            el("input", { type: "checkbox", checked: cfg.statusOutage, onChange: (e) => void postMock("config", { mockConfig: { statusOutage: e.target.checked } }) }),
            "持续模拟状态接口 503（触发技术详情）",
          ),
        ),
        el("div", { class: "row", style: "margin-top:6px" },
          el("button", { type: "button", onClick: () => void postMock("config", { mockConfig: { failNextRequest: true } }) }, "下次请求返回 503"),
          el("button", {
            type: "button",
            class: "danger",
            onClick: async () => { await postMock("reset"); location.reload(); },
          }, "重置全部 Mock 数据"),
        ),
      ),
    );
  };

  const render = () => {
    root.replaceChildren();
    if (!state) return;

    const cfg = state.mockConfig;
    const isDegraded = cfg.latencyMs > 0 || cfg.statusOutage || cfg.failNextRequest || !cfg.ownerBound;
    const onLogin = location.pathname === "/login";

    if (onLogin && !state.currentAccount) {
      root.append(
        el("aside", { class: "bar", "aria-label": "Mock 快捷登录栏" },
          el("span", { class: "bar-title" }, "Mock 快捷登录"),
          el("button", { type: "button", class: "primary", onClick: () => void quickSignIn("owner") }, "Owner"),
          el("button", { type: "button", onClick: () => void quickSignIn("admin") }, "Admin"),
          el("button", { type: "button", onClick: () => void quickSignIn("linked") }, "Linked"),
          el("button", { type: "button", onClick: () => void quickSignIn("user") }, "User"),
          el("button", { type: "button", onClick: () => setOpen(!open) }, open ? "收起工具" : "Mock 工具箱"),
        ),
      );
    }

    if (open) {
      const tabs = [
        ["auth", "身份"],
        ["scenario", "场景"],
        ["server", "单服"],
        ["network", "网络"],
      ];
      const panelBody = activeTab === "auth" ? renderAuthTab()
        : activeTab === "scenario" ? renderScenarioTab()
          : activeTab === "server" ? renderServerTab()
            : renderNetworkTab();

      const head = el("div", { class: "head", title: "拖动移动位置" },
        el("div", {},
          "Felis Mock 调试台",
          el("span", { class: "head-meta" }, `${state.currentAccount?.id ?? "未登录"} · ${state.features.mode}`),
        ),
        el("button", { type: "button", class: "icon-btn", "aria-label": "关闭 Mock 调试台", onClick: () => setOpen(false) }, "×"),
      );
      attachDrag(head);

      root.append(
        el("section", { class: "panel", "aria-label": "Mock 调试控制台" },
          head,
          el("div", { class: "tabs" },
            tabs.map(([id, label]) =>
              el("button", {
                type: "button",
                class: `tab ${activeTab === id ? "active" : ""}`,
                onClick: () => { activeTab = id; render(); },
              }, label),
            ),
          ),
          el("div", { class: "body" }, panelBody),
        ),
      );
    } else if (!onLogin || state.currentAccount) {
      const pill = el("button", {
        type: "button",
        class: "pill",
        title: "拖动可移动位置，点击打开",
        "aria-label": "打开 Mock 调试台",
        onClick: () => {
          if (suppressNextClick) return;
          setOpen(true);
        },
      },
      el("span", { class: `dot ${isDegraded ? "warn" : ""}` }),
      `Mock · ${state.currentAccount?.id ?? "未登录"} · ${state.features.mode}`,
      );
      attachDrag(pill);
      root.append(pill);
    }

    requestAnimationFrame(clampAndApplyPos);
  };

  window.addEventListener("resize", clampAndApplyPos);

  window.addEventListener("keydown", (e) => {
    if (e.altKey && e.shiftKey && e.code === "KeyM") {
      e.preventDefault();
      setOpen(!open);
    }
  });

  const onNav = () => setTimeout(() => { void refresh(); }, 0);
  for (const key of ["pushState", "replaceState"]) {
    const orig = history[key];
    history[key] = function (...args) {
      const out = orig.apply(this, args);
      onNav();
      return out;
    };
  }
  window.addEventListener("popstate", onNav);
  void refresh();
}

if (!navigator.webdriver || forceMount) {
  initMockDevtools();
}
