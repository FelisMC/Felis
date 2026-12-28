// panel.cjs ACTION checks the installed panel in headless Chromium; panel.sh prepares the machine and the accounts.
const crypto = require("crypto");
const fs = require("fs");
const net = require("net");
const path = require("path");
const { chromium, request } = require("playwright");

const { FELIS_BASE: BASE, HUNT_ROOT, OUT, PANEL_RESULTS } = process.env;
const PASSWORD = "Tr0ub4dor&Horse#2026";
const LANGS = { zh: "zh-CN", en: "en-US" };
const NAMESPACES = [
  "account", "admin", "auth", "authSources", "backups", "common", "dashboard", "errors",
  "files", "lobby", "navigation", "ops", "schedules", "servers", "submissions",
];
const WIDE = 1440;
const NARROW = 390;
const TASKS = "/api/v1/settings/node-control";
const REFUSALS = ["forbidden", "session_required", "setup_required", "access_denied", "permission_command_needs_manager", "login_owner_only", "cross_site"].map((code) => `errors:${code}`);
const TEXTS = {};
let shots = 0;

const sleep = (ms) => new Promise((done) => setTimeout(done, ms));
const literal = (text) => text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&").replace(/\s+/g, "\\s+");
const address = (req) => `${req.method()} ${req.url().replace(BASE, "")}`;

function brief(err) {
  const lines = String(err?.message ?? err).replace(/\u001b\[[0-9;]*m/g, "").split("\n");
  return lines.map((line) => line.trim()).filter(Boolean).slice(0, 4).join(" | ");
}

function ok(condition, problem) {
  if (!condition) throw new Error(problem);
}

async function until(test, secs, what, every = 500) {
  const end = Date.now() + secs * 1000;
  let last = "";
  for (;;) {
    try {
      const got = await test();
      if (got) return got;
      last = "";
    } catch (err) {
      last = `; last error: ${brief(err)}`;
    }
    if (Date.now() > end) throw new Error(`not within ${secs} s: ${what}${last}`);
    await sleep(every);
  }
}

function record(good, title, since, details = []) {
  const clean = (text) => String(text).replace(/[\t\r\n\u001f]+/g, " ").slice(0, 900);
  const secs = Math.round((Date.now() - since) / 1000);
  const line = [good ? "PASS" : "FAIL", secs, clean(title), details.map(clean).join("\u001f")];
  fs.appendFileSync(PANEL_RESULTS, `${line.join("\t")}\n`);
  console.log(`${new Date().toISOString().slice(11, 19)} ${line.slice(0, 3).join(" ")}`);
}

async function readTexts(refs, lang, ns) {
  const file = `panel/src/i18n/resources/${lang}/${ns}.json`;
  for (const ref of refs) {
    for (let turn = 0; turn < 3; turn++) {
      const res = await fetch(`https://raw.githubusercontent.com/FelisMC/Felis/${ref}/${file}`).catch(() => null);
      if (res?.ok) return res.json();
      if (res?.status === 404) break;
      await sleep(2000);
    }
  }
  return JSON.parse(fs.readFileSync(path.join(__dirname, "..", file), "utf8"));
}

async function loadTexts() {
  const probe = await request.newContext({ ignoreHTTPSErrors: true });
  const config = await (await probe.get(`${BASE}/config.json`)).json();
  await probe.dispose();
  const { commit, version = "" } = config.build ?? {};
  const list = path.join(__dirname, "run.txt");
  const branch = fs.existsSync(list) ? fs.readFileSync(list, "utf8").match(/^source: *(\S+) *$/m)?.[1] : null;
  const refs = [commit ?? version.match(/^dev-([0-9a-f]{7,40})$/)?.[1], branch, "main"].filter(Boolean);
  console.log(`panel build ${version}, texts of ${refs[0]}`);
  for (const lang of Object.values(LANGS)) {
    const tables = await Promise.all(NAMESPACES.map((ns) => readTexts(refs, lang, ns)));
    TEXTS[lang] = Object.fromEntries(NAMESPACES.map((ns, i) => [ns, tables[i]]));
  }
}

const named = (label) => {
  if (label instanceof RegExp) return String(label);
  if (Array.isArray(label)) return label.map(named).join(" or ");
  return typeof label === "string" ? label : `${label.key} ${JSON.stringify(label.vars)}`;
};

// A label is a text key, {key, vars}, a RegExp, or a list of which any may match.
class Words {
  constructor(lang) {
    this.lang = lang;
    this.tables = TEXTS[LANGS[lang]];
    this.loading = Object.values(this.tables)
      .flatMap((table) => Object.entries(table))
      .filter(([key, text]) => /(^|_)loading(_|$)/.test(key) && typeof text === "string" && !text.includes("{{"))
      .map(([, text]) => text.trim());
  }

  forms(key) {
    const [ns, name] = key.split(":");
    return [name, `${name}_one`, `${name}_other`].map((one) => this.tables[ns]?.[one]).filter((text) => typeof text === "string");
  }

  source(label) {
    if (label instanceof RegExp) return label.source;
    if (Array.isArray(label)) {
      const known = label.filter((one) => typeof one !== "string" || this.forms(one).length);
      ok(known.length, `the panel has none of the texts ${named(label)}`);
      return known.map((one) => this.source(one)).join("|");
    }
    const { key, vars = {} } = typeof label === "string" ? { key: label } : label;
    const forms = this.forms(key);
    ok(forms.length, `the panel has no text ${key} in ${this.lang}`);
    const fill = (part, i) => {
      if (i % 2 === 0) return literal(part);
      return part in vars ? literal(String(vars[part])) : ".+?";
    };
    return forms.map((text) => text.split(/\{\{\s*(\w+)\s*\}\}/).map(fill).join("")).join("|");
  }

  exact(label) {
    return new RegExp(`^\\s*(?:${this.source(label)})\\s*$`);
  }

  part(label) {
    return new RegExp(this.source(label));
  }

  start(label) {
    return label instanceof RegExp ? label : new RegExp(`^\\s*(?:${this.source(label)})`);
  }
}

// Chromium drops its requests whenever the runner gains or loses a network interface.
const NET_CHANGED = "net::ERR_NETWORK_CHANGED";

async function visit(page, to, timeout = 30000) {
  let dropped = false;
  const watch = (req) => {
    dropped ||= req.failure()?.errorText === NET_CHANGED;
  };
  const open = () => page.goto(BASE + to, { waitUntil: "domcontentloaded", timeout });
  page.on("requestfailed", watch);
  await open().catch((err) => {
    if (!String(err).includes(NET_CHANGED)) throw err;
    dropped = true;
  });
  page.off("requestfailed", watch);
  if (!dropped) return;
  await sleep(2000);
  await open();
}

class Watch {
  constructor(page) {
    this.open = new Set();
    this.reset();
    page.on("console", (message) => {
      const text = message.text();
      if (message.type() === "error" && !text.startsWith("Failed to load resource")) this.faults.push(`console error: ${text.slice(0, 400)}`);
    });
    page.on("pageerror", (err) => this.faults.push(`script error: ${brief(err)}`));
    page.on("request", (req) => {
      if (req.resourceType() !== "eventsource") this.open.add(req);
    });
    page.on("requestfinished", (req) => this.open.delete(req));
    page.on("requestfailed", (req) => {
      this.open.delete(req);
      const why = req.failure()?.errorText ?? "";
      if (why !== "net::ERR_ABORTED" && why !== NET_CHANGED) this.faults.push(`request failed: ${address(req)} ${why}`);
    });
    page.on("response", (res) => {
      const line = `HTTP ${res.status()} ${address(res.request())}`;
      if (res.status() >= 500) this.faults.push(line);
      else if (res.status() >= 400) this.refusals.push(line);
    });
  }

  reset() {
    this.faults = [];
    this.refusals = [];
    this.open.clear();
  }
}

function jarCookies(jar) {
  return fs
    .readFileSync(path.join(HUNT_ROOT, "jars", `${jar}.jar`), "utf8")
    .split("\n")
    .map((line) => line.replace(/^#HttpOnly_/, "").split("\t"))
    .filter((fields) => fields.length === 7)
    .map((fields) => ({ name: fields[5], value: fields[6].trim(), url: `${BASE}/`, httpOnly: true, secure: true, sameSite: "Lax" }));
}

class Desk {
  static all = new Set();
  static left = [];

  static async open(browser, { tag, jar, lang = "zh", width = WIDE, me = 200, ...more }) {
    const context = await browser.newContext({
      ...more,
      ignoreHTTPSErrors: true,
      acceptDownloads: true,
      locale: LANGS[lang],
      timezoneId: "Asia/Shanghai",
      viewport: { width, height: width === NARROW ? 844 : 900 },
    });
    await context.addInitScript((code) => {
      try {
        if (!localStorage.getItem("felis-lang")) localStorage.setItem("felis-lang", code);
      } catch {}
    }, LANGS[lang]);
    if (jar) await context.addCookies(jarCookies(jar));
    const desk = new Desk(context, await context.newPage(), lang, tag);
    if (jar) {
      const { status } = await desk.api("GET", "/api/v1/me");
      ok(status === me, `the session of ${jar} answers ${status} for /api/v1/me instead of ${me}`);
    }
    return desk;
  }

  constructor(context, page, lang, tag) {
    this.context = context;
    this.tag = tag;
    this.lang = lang;
    this.words = new Words(lang);
    this.use(page);
    Desk.all.add(this);
  }

  use(page) {
    this.page = page;
    page.setDefaultTimeout(20000);
    this.watch = new Watch(page);
  }

  async close() {
    Desk.all.delete(this);
    Desk.left.push(...this.watch.faults.map((fault) => `${this.tag}: ${fault}`));
    await this.context.close();
  }

  async speak(lang) {
    this.lang = lang;
    this.words = new Words(lang);
    await this.page.evaluate((code) => localStorage.setItem("felis-lang", code), LANGS[lang]);
    await this.page.reload({ waitUntil: "domcontentloaded" });
  }

  here() {
    return new URL(this.page.url()).pathname;
  }

  // A loose name begins with the label, as in option cards that go on with a description.
  find(role, label, { loose = false, within = this.page } = {}) {
    const name = loose ? this.words.start(label) : this.words.exact(label);
    return within.getByRole(role, { name }).filter({ visible: true }).first();
  }

  text(label, { within = this.page } = {}) {
    return within.getByText(this.words.exact(label)).filter({ visible: true }).first();
  }

  field(label, within = this.page) {
    return within.getByLabel(this.words.exact(label)).filter({ visible: true }).first();
  }

  async click(role, label, { secs = 20, ...where } = {}) {
    await this.find(role, label, where).click({ timeout: secs * 1000 });
  }

  async see(label, { secs = 15, ...where } = {}) {
    await this.text(label, where)
      .waitFor({ timeout: secs * 1000 })
      .catch(() => {
        throw new Error(`the page does not show ${named(label)} within ${secs} s`);
      });
  }

  async go(to, see) {
    await visit(this.page, to);
    if (see) await this.see(see, { secs: 30 });
  }

  async arrive(pathname, secs = 20) {
    await until(() => (pathname instanceof RegExp ? pathname.test(this.here()) : this.here() === pathname), secs, `the panel opening ${pathname}`, 200);
  }

  async dialog(title) {
    const box = this.page.locator("[role=dialog], [role=alertdialog]").filter({ hasText: this.words.part(title) }).filter({ visible: true }).last();
    await box.waitFor({ timeout: 15000 }).catch(() => {
      throw new Error(`no dialog ${named(title)} within 15 s`);
    });
    return box;
  }

  async confirm(title, button) {
    const box = await this.dialog(title);
    await this.click("button", button, { within: box });
    await box.waitFor({ state: "hidden", timeout: 60000 });
  }

  async choose(trigger, option, how) {
    await trigger.click();
    await this.click("option", option, how);
  }

  async download(start, secs = 120) {
    const [file] = await Promise.all([this.page.waitForEvent("download", { timeout: secs * 1000 }), start()]);
    return { name: file.suggestedFilename(), data: fs.readFileSync(await file.path()) };
  }

  // answer returns the status of the writing request that start sends to an address matching url.
  async answer(url, start) {
    const mine = (res) => url.test(res.url()) && res.request().method() !== "GET";
    const [res] = await Promise.all([this.page.waitForResponse(mine, { timeout: 60000 }), start()]);
    return res.status();
  }

  async api(method, url, body) {
    const res = await this.context.request.fetch(BASE + url, { method, data: body, timeout: 120000 });
    const text = await res.text();
    let json = null;
    try {
      json = JSON.parse(text);
    } catch {}
    return { status: res.status(), text, json };
  }

  async status(server) {
    return (await this.api("GET", `/api/v1/servers/${server}/status`)).json ?? {};
  }

  async reach(server, phase, secs) {
    await until(async () => (await this.status(server)).phase === phase, secs, `${server} reaching ${phase}`, 2000);
  }

  async stored(server, file) {
    const { status, json } = await this.api("GET", `/api/v1/servers/${server}/file?path=${encodeURIComponent(file)}`);
    return status === 200 ? Buffer.from(json.content ?? "", "base64").toString("utf8") : null;
  }
}

class Stop extends Error {}

async function picture(desk) {
  if (++shots > 60) return [];
  const file = `panel-${desk.tag.replace(/[^\w-]+/g, "-")}-${shots}.png`;
  await desk.page.screenshot({ path: path.join(OUT, file), timeout: 15000 }).catch(() => {});
  return [`picture: ${file}`];
}

async function scene(desk) {
  const spoken = await desk.page
    .evaluate(() =>
      [...document.querySelectorAll("[role=dialog], [role=alertdialog], [role=alert], [role=status]")]
        .filter((el) => el.checkVisibility())
        .map((el) => el.innerText.replace(/\s+/g, " ").trim().slice(0, 240))
        .filter(Boolean),
    )
    .catch(() => []);
  return [
    `at ${desk.page.url().replace(BASE, "")}`,
    ...[...new Set(spoken)].slice(0, 6).map((text) => `shows: ${text}`),
    ...desk.watch.refusals.slice(-4),
    ...(await picture(desk)),
  ];
}

// evidence also describes the other open desks, since a step can fail on a page that is not its own.
async function evidence(desk, err) {
  const lines = [brief(err), ...(await scene(desk))];
  for (const other of [...Desk.all].filter((one) => one !== desk).slice(-3)) lines.push(...(await scene(other)).map((line) => `${other.tag}: ${line}`));
  return lines;
}

async function step(desk, title, run) {
  const since = Date.now();
  try {
    await run();
    record(true, title, since);
    return true;
  } catch (err) {
    record(false, title, since, await evidence(desk, err));
    return false;
  }
}

async function need(desk, title, run) {
  if (!(await step(desk, title, run))) throw new Stop();
}

// section ends with one check on everything its pages reported meanwhile.
async function section(title, run) {
  const since = Date.now();
  let through = false;
  Desk.left.length = 0;
  for (const desk of Desk.all) desk.watch.reset();
  try {
    await run();
    through = true;
  } catch (err) {
    if (!(err instanceof Stop)) record(false, `${title}: every step could be tried`, since, [brief(err)]);
  }
  const faults = [...Desk.left, ...[...Desk.all].flatMap((desk) => desk.watch.faults.map((fault) => `${desk.tag}: ${fault}`))];
  record(faults.length === 0, `${title}: no console error, failed request or 5xx answer`, since, [...new Set(faults)].slice(0, 15));
  return through;
}

// inspect runs in the page and reports what a visitor would call broken.
function inspect({ want, css, ban, loading, english }) {
  const shown = (el) => el.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true });
  const foreign = 'textarea, .cm-editor, script, style, noscript, [class*="bg-[#09090b]"] .font-mono';
  const texts = [];
  const add = (el, value) => {
    const text = value?.replace(/\s+/g, " ").trim();
    if (text && el && !el.closest(foreign) && shown(el)) texts.push({ text, code: el.closest("code, pre, kbd, samp, .font-mono") !== null });
  };
  const nodes = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
  while (nodes.nextNode()) add(nodes.currentNode.parentElement, nodes.currentNode.data);
  for (const el of document.querySelectorAll("[aria-label], [title], [placeholder], [alt]")) {
    for (const name of ["aria-label", "title", "placeholder", "alt"]) add(el, el.getAttribute(name));
  }
  texts.push({ text: document.title, code: false });

  const problems = new Set();
  for (const { text, code } of texts) {
    const quoted = JSON.stringify(text.slice(0, 120));
    if (/\bundefined\b|\bNaN\b|\[object |\{\{\s*\w+|Invalid Date/.test(text)) problems.add(`broken text ${quoted}`);
    for (const { key, source } of ban) if (new RegExp(source).test(text)) problems.add(`shows ${key}: ${quoted}`);
    if (code) continue;
    if (/^(?:[a-z][a-zA-Z]*:)?[a-z][a-z0-9]*(?:_[a-z0-9]+)+$/.test(text) && !text.startsWith("world_")) problems.add(`raw key ${quoted}`);
    if (english && /[\u3400-\u9fff]/.test(text) && !/^(?:\u7b80\u4f53)?\u4e2d\u6587$/.test(text)) problems.add(`Chinese text on an English page ${quoted}`);
  }

  const describe = (el) => (el ? `<${el.tagName.toLowerCase()}${el.id ? `#${el.id}` : ""}> ${JSON.stringify((el.getAttribute("aria-label") ?? el.innerText ?? "").replace(/\s+/g, " ").slice(0, 50))}` : "unknown element");
  const held = (el, stop, kinds) => {
    for (let up = el.parentElement; up && up !== stop; up = up.parentElement) if (kinds.includes(getComputedStyle(up).overflowX)) return true;
    return false;
  };
  for (const [box, name] of [[document.documentElement, "the document"], [document.querySelector("main"), "the page content"]]) {
    if (!box || box.scrollWidth <= box.clientWidth + 1) continue;
    const edge = box.getBoundingClientRect().left + box.clientWidth + 1;
    const wide = [...box.querySelectorAll("*")].filter((el) => shown(el) && el.getBoundingClientRect().right > edge && !held(el, box, ["auto", "scroll", "hidden", "clip"]));
    problems.add(`${name} is ${box.scrollWidth} px wide in a ${box.clientWidth} px window because of ${describe(wide.pop())}`);
  }
  for (const el of document.querySelectorAll("button, a[href], input, [role=tab], [role=switch], [role=combobox]")) {
    const { left, right, width } = el.getBoundingClientRect();
    if (width < 3 || (right <= innerWidth + 1 && left >= -1) || !shown(el)) continue;
    if (!el.closest("[aria-hidden=true]") && !held(el, null, ["auto", "scroll"])) problems.add(`control outside the window: ${describe(el)}`);
  }

  const busy = texts.filter(({ text }) => loading.includes(text)).map(({ text }) => text);
  if ([...document.querySelectorAll(".animate-spin")].some(shown)) busy.push("a spinner");
  return {
    problems: [...problems],
    loading: [...new Set(busy)],
    missing: Boolean((want && !texts.some(({ text }) => new RegExp(want).test(text))) || (css && ![...document.querySelectorAll(css)].some(shown))),
    links: [...document.querySelectorAll('a[href^="/"]')].filter(shown).map((a) => a.getAttribute("href").split("#")[0]),
  };
}

// look opens the path, or takes the page as it is, waits until it rests and returns its problems; see may be {field: label}.
async function look(desk, { path: to, at, see, css = null, waiting = false, broken = false }) {
  const { page, watch, words } = desk;
  const field = see?.field;
  const text = field ? null : see;
  if (to) {
    watch.reset();
    await visit(page, to, 45000);
  }
  const banned = ["common:crash_title", ...REFUSALS, ...(broken ? [] : ["common:try_again"])].filter((key) => words.forms(key).length);
  const facts = {
    want: text ? words.exact(text).source : null,
    css,
    ban: banned.map((key) => ({ key, source: words.exact(key).source })),
    loading: words.loading,
    english: desk.lang === "en",
  };
  const end = Date.now() + 15000;
  let view = null;
  let wait = "";
  for (let calm = 0; calm < 2 && Date.now() < end; ) {
    view = await page.evaluate(inspect, facts).catch(() => null);
    const [open] = watch.open;
    if (!view) wait = "the page keeps navigating";
    else if (view.missing) wait = `the page does not show ${[text && named(text), css].filter(Boolean).join(" and ")}`;
    else if (field && !(await desk.field(field).isVisible())) wait = `the page does not show the field ${named(field)}`;
    else if (!waiting && view.loading.length) wait = `the page still shows ${view.loading.join(", ")}`;
    else if (open) wait = `no answer to ${address(open)}`;
    else wait = "";
    calm = wait ? 0 : calm + 1;
    if (calm < 2) await sleep(250);
  }
  const problems = [...(view?.problems ?? [])];
  if (wait) problems.unshift(`after 15 s ${wait}`);
  if (to) {
    const here = new URL(page.url());
    if (at && here.pathname + here.search !== at) problems.push(`ends at ${here.pathname + here.search} instead of ${at}`);
    problems.push(...watch.faults);
    if (problems.length) problems.push(...watch.refusals.slice(-3));
  }
  return { problems: [...new Set(problems)], links: view?.links ?? [] };
}

// fit takes the page as it is at both widths and leaves it at the wide one.
async function fit(desk, see) {
  const found = [];
  for (const width of [NARROW, WIDE]) {
    await desk.page.setViewportSize({ width, height: width === NARROW ? 844 : 900 });
    const { problems } = await look(desk, { see });
    found.push(...problems.map((problem) => `at ${width} px: ${problem}`));
  }
  ok(found.length === 0, found.join("; "));
}

const SERVER_TABS = ["", "monitor", "players", "backups", "files", "extensions", "schedules", "luckperms", "settings"];
const LEVELS = {
  alpha: { owner: "manage", anna: "manage", otto: "operate", mira: "manage", uma: "none" },
  gamma: { owner: "manage", anna: "readonly", otto: "none", mira: "none", uma: "manage" },
};

function tabText(server, tab, level) {
  const running = server === "alpha";
  const manage = level === "manage";
  const operate = manage || level === "operate";
  switch (tab) {
    case "":
      if (operate) return running ? { field: "servers:command_label" } : "servers:wake";
      return level === "readonly" ? "servers:protected_readonly_title" : "servers:console_not_yours_title";
    case "monitor":
      return ["servers:events_title", "servers:events_empty_title"];
    case "players":
      return operate ? "servers:access_whitelist_title" : "servers:players_not_yours_title";
    case "backups":
      return operate ? "backups:backup_now" : "backups:not_yours_title";
    case "files":
      return manage ? "files:new_file" : "files:not_yours_title";
    case "extensions":
      return manage ? "servers:extensions_upload" : "servers:extensions_not_yours_title";
    case "schedules":
      return manage ? "schedules:notes_title" : "schedules:not_yours_title";
    case "luckperms":
      if (!manage) return "servers:luckperms_not_yours_title";
      return running ? "servers:luckperms_select_player_prompt" : "servers:players_not_running_title";
    default:
      return manage ? "servers:settings_section_general" : "servers:settings_none_title";
  }
}

const LOGIN = ["auth:login_subtitle", "auth:login_subtitle_team", "auth:login_subtitle_op"];
const HOME = "dashboard:title";

// routes lists every path of App.tsx with what this visitor must find there.
function routes(who) {
  const out = who === "out";
  const owner = who === "owner";
  const staff = owner || who === "anna";
  const uma = process.env.WALK_USER;
  const list = [];
  const add = (to, see, more) => list.push({ path: to, at: to, see, ...more });
  const member = (to, see, more) => {
    if (out) add(to, LOGIN, { at: to === "/" ? "/login" : `/login?next=${encodeURIComponent(to)}` });
    else add(to, see, more);
  };
  const gated = (open, to, see, more) => {
    if (open) member(to, see, more);
    else member(to, "common:not_authorized_title", { refused: true, denied: true });
  };

  member("/", HOME);
  member("/servers", staff ? "ops:fleet_title" : "servers:my_servers_title");
  for (const [server, levels] of Object.entries(LEVELS)) {
    for (const tab of SERVER_TABS) {
      const level = levels[who] ?? "none";
      const see = tabText(server, tab, level);
      const denied = tab !== "" && /not_yours_title$|settings_none_title$/.test(see);
      member(`/servers/${server}${tab && `/${tab}`}`, see, { refused: denied || level === "none" || level === "readonly", denied });
    }
  }
  member("/servers/no-such-server", "common:try_again", { broken: true, refused: true });
  member("/servers/Bad_Name", "common:not_found_title", { refused: true });
  member("/submissions", "submissions:title");
  member("/archives", "backups:archives_title");
  member("/account", "account:title");
  member("/no-such-page", HOME, { at: "/" });
  // This page asks for no session, so its link back to the platform settings is the same for every visitor.
  add("/console-moved", "admin:console_moved_waiting_title", { waiting: true, anyone: true });
  if (out) {
    add("/login", LOGIN);
    add("/setup", "auth:setup_invalid_title", { refused: true });
  } else {
    add("/login", HOME, { at: "/" });
    add("/setup", owner ? "auth:setup_title" : HOME, owner ? {} : { at: "/" });
  }

  gated(staff, "/admin", ["lobby:title", "lobby:title_no_lobby"], { at: "/admin/lobby" });
  gated(staff, "/admin/lobby", ["lobby:title", "lobby:title_no_lobby"]);
  gated(staff, "/admin/images", "admin:images_hub_title");
  gated(staff, "/admin/images?tab=images", "admin:images_hub_title");
  gated(staff, "/admin/builds", "admin:images_hub_title", { at: "/admin/images?tab=builds" });
  gated(staff, "/admin/submissions", "admin:images_hub_title", { at: "/admin/images?tab=submissions" });
  for (const tab of ["status", "backups", "offsite", "diagnostics", "updates"]) {
    gated(owner, `/admin/updates?tab=${tab}`, "admin:updates_title", { css: `#maintenance-panel-${tab}` });
  }
  for (const tab of ["general", "entry", "notices", "access", "nodes"]) {
    gated(owner, `/admin/platform?tab=${tab}`, "admin:platform_title", { css: `#platform-panel-${tab}` });
  }
  gated(owner, "/admin/auth-sources", "authSources:title");
  gated(owner, "/admin/audit", "admin:audit_title");
  gated(owner, "/admin/users", "admin:users_title");
  gated(owner, `/admin/users/${uma}`, "admin:users_danger_zone");
  gated(owner, "/admin/users/no%20such", "common:not_found_title", { refused: true });
  return list;
}

// walkOffered opens the links no route covers; a page must not offer what the same visitor is refused.
async function walkOffered(desk, offered, seen, list) {
  const refusals = [
    "common:not_authorized_title", "common:not_found_title", "servers:console_not_yours_title", "servers:players_not_yours_title", "servers:luckperms_not_yours_title",
    "backups:not_yours_title", "files:not_yours_title", "servers:extensions_not_yours_title", "schedules:not_yours_title", "servers:settings_none_title",
  ];
  const problems = list.filter((route) => route.denied && offered.has(route.path)).map(({ path: to }) => `${offered.get(to)} offers ${to}, which this visitor may not use`);
  const fresh = [...offered].filter(([link]) => !seen.has(link) && !/^\/(api|login)\b/.test(link)).slice(0, 25);
  for (const [link, from] of fresh) {
    const { problems: found } = await look(desk, { path: link, css: "h1, h2" });
    for (const key of refusals) if (await desk.text(key).isVisible()) found.push(`the link leads to ${key}`);
    if (found.length) problems.push(`${link} (offered on ${from}): ${found.slice(0, 3).join("; ")}`);
  }
  return problems;
}

async function walkMenu(desk) {
  await desk.go("/account", "account:title");
  await desk.click("button", "common:open_menu");
  await desk.page.getByRole("dialog").last().locator('a[href="/servers"]').first().click();
  await desk.arrive("/servers");
  await until(async () => (await desk.page.getByRole("dialog").filter({ visible: true }).count()) === 0, 5, "the menu closing after a tap on an entry");
}

async function walkJob(browser, { who, mode, lang, width }) {
  const since = Date.now();
  const list = routes(who);
  const tag = `${mode}-${who}-${lang}-${width}`;
  const problems = [];
  const offered = new Map();
  const seen = new Set();
  let desk = null;
  const note = async (line) => problems.push(line, ...(await picture(desk)));
  try {
    desk = await Desk.open(browser, { tag, lang, width, jar: who === "out" ? null : who === "owner" ? "main" : who });
    for (const route of list) {
      const { problems: found, links } = await look(desk, route).catch((err) => ({ problems: [brief(err)], links: [] }));
      if (found.length) await note(`${route.path}: ${found.slice(0, 4).join("; ")}`);
      seen.add(route.path).add(route.at);
      if (!route.refused && !route.anyone) for (const link of links) if (!offered.has(link)) offered.set(link, route.path);
    }
    if (width === NARROW && who !== "out") await walkMenu(desk).catch((err) => note(`the menu on a phone: ${brief(err)}`));
    if (width === WIDE && lang === "zh" && who !== "out") problems.push(...(await walkOffered(desk, offered, seen, list)));
  } catch (err) {
    problems.push(`stopped: ${brief(err)}`);
  } finally {
    await desk?.close();
  }
  const person = { owner: "Owner", anna: "admin", uma: "ordinary user", otto: "collaborator operator", mira: "collaborator manager", out: "signed out" }[who];
  const title = `[${mode} mode, ${person}, ${LANGS[lang]}, ${width} px] ${list.length} routes show the right page, complete, without errors, raw keys or overflow`;
  const lines = problems.length > 40 ? [...problems.slice(0, 40), `and ${problems.length - 40} more lines`] : problems;
  record(problems.length === 0, title, since, lines);
}

async function walk(browser, mode) {
  const jobs = ["owner", "anna", "uma", "otto", "mira", "out"].flatMap((who) =>
    ["zh", "en"].flatMap((lang) => [WIDE, NARROW].map((width) => ({ who, mode, lang, width }))),
  );
  await Promise.all(
    [1, 2, 3].map(async () => {
      while (jobs.length) await walkJob(browser, jobs.shift());
    }),
  );
  if (mode !== "team") return;
  const desk = await Desk.open(browser, { tag: "team-vic", jar: "vic", me: 403 });
  await step(desk, "[team mode, user without a server] the sign-in page says why the panel stays closed", async () => {
    await desk.go("/servers");
    await desk.arrive("/login");
    await fit(desk, "auth:team_mode_blocked_notice");
  });
  await desk.close();
}

function totp(secret) {
  const bits = [...secret.replace(/[\s=]/g, "").toUpperCase()].map((c) => "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567".indexOf(c).toString(2).padStart(5, "0")).join("");
  const key = Buffer.from(bits.match(/.{8}/g).map((byte) => parseInt(byte, 2)));
  const count = Buffer.alloc(8);
  count.writeBigUInt64BE(BigInt(Math.floor(Date.now() / 30000)));
  const digest = crypto.createHmac("sha1", key).update(count).digest();
  return String((digest.readUInt32BE(digest[19] & 15) & 0x7fffffff) % 1000000).padStart(6, "0");
}

// A code is accepted once, so every sign-in waits for the next one.
async function freshCode(secret) {
  await sleep(30500 - (Date.now() % 30000));
  return totp(secret);
}

async function shownSecret(desk) {
  return (await desk.page.locator("code").filter({ hasText: /^\s*[A-Z2-7]{16,}\s*$/ }).first().innerText()).trim();
}

async function fillLogin(desk, kind, account, secret, from) {
  await desk.go(from, LOGIN);
  await desk.arrive("/login");
  await desk.click("button", `auth:${kind}_login_toggle`);
  await desk.page.fill(kind === "totp" ? "#totp-account" : "#pw-account", account);
  await desk.page.fill(kind === "totp" ? "#totp-code" : "#pw-secret", secret);
  await desk.click("button", `auth:${kind}_login_submit`);
}

async function signIn(desk, { kind = "password", account = "owner", secret = PASSWORD, from = "/account" } = {}) {
  await fillLogin(desk, kind, account, secret, from);
  await desk.arrive(from.split("?")[0]);
}

async function refusedSignIn(desk, { kind = "password", account = "owner", secret }) {
  const status = await desk.answer(/\/api\/v1\/auth\/(password|totp)\/login$/, () => fillLogin(desk, kind, account, secret, "/account"));
  ok(status === 401, `the sign-in answers ${status} instead of 401`);
  await desk.page.getByRole("alert").filter({ visible: true }).first().waitFor({ timeout: 15000 });
  ok(desk.here() === "/login", `a refused sign-in ends at ${desk.here()}`);
}

async function wizard(browser) {
  const link = process.env.SETUP_LINK;
  const mode = () => desk.api("GET", "/api/v1/settings/features").then(({ json }) => json.mode);
  const titled = (id) => desk.page.getByRole("heading", { level: 2, name: desk.words.exact(`auth:setup_wizard_${id}`) });
  const next = async (id) => {
    await desk.click("button", ["auth:setup_wizard_continue_optional", "auth:setup_wizard_next"]);
    await titled(id).waitFor({ timeout: 10000 });
  };
  const desk = await Desk.open(browser, { tag: "wizard" });

  const done = await section("setup wizard", async () => {
    await need(desk, "the link the installer prints opens the setup wizard at the sign-in step", async () => {
      await desk.go(link.replace(BASE, ""), "auth:setup_title");
      await titled("auth").waitFor();
      ok(!desk.page.url().includes("token"), "the one-time token stays in the address bar");
      await fit(desk, "auth:setup_wizard_auth");
    });
    await step(desk, "the wizard cannot be finished before the Owner can sign in again", async () => {
      ok(await desk.find("button", "auth:setup_wizard_finish").isDisabled(), "the finish button can be clicked");
    });
    await need(desk, "wizard, sign-in step: two different passwords are refused, a password makes the wizard finishable", async () => {
      await desk.click("tab", "auth:setup_password_title", { loose: true });
      await fit(desk, "auth:setup_wizard_auth");
      await desk.field("auth:setup_password_input").fill(PASSWORD);
      await desk.field("auth:setup_password_confirm").fill(`${PASSWORD}x`);
      await desk.see("auth:setup_password_mismatch");
      ok(await desk.find("button", "auth:setup_password_submit").isDisabled(), "two different passwords can be submitted");
      await desk.field("auth:setup_password_confirm").fill(PASSWORD);
      await desk.click("button", "auth:setup_password_submit");
      await desk.see("auth:setup_password_enabled_desc");
      await until(() => desk.find("button", "auth:setup_wizard_finish").isEnabled(), 10, "the finish button becoming available");
    });
    await need(desk, "wizard, access step", async () => {
      await next("access");
      await fit(desk, "auth:setup_wizard_access");
    });
    await need(desk, "wizard, storage step", async () => {
      await next("storage");
      await fit(desk, "auth:setup_wizard_storage");
    });
    await need(desk, "wizard, mode step: community mode is saved", async () => {
      await next("mode");
      await fit(desk, "auth:setup_wizard_mode");
      for (const want of (await mode()) === "community" ? ["team", "community"] : ["community"]) {
        await desk.click("radio", `admin:features_mode_${want}`, { loose: true });
        await desk.click("button", "admin:features_save");
        const box = await desk.dialog(`admin:features_switch_title_${want}`);
        await desk.click("button", "admin:features_switch_confirm", { within: box });
        await desk.see("admin:features_saved", { secs: 30 });
        await until(async () => (await mode()) === want, 10, `the API reporting ${want} mode`);
      }
    });
    await need(desk, "wizard, mail step: leaving with unapplied input asks first and keeps the input", async () => {
      await next("mail");
      await fit(desk, "auth:setup_wizard_mail");
      await desk.click("radio", "auth:setup_mail_enable_label", { loose: true });
      await desk.page.fill("#setup-mail-host", "mail.lab.example");
      await fit(desk, "auth:setup_wizard_unsaved");
      await desk.click("button", "auth:setup_wizard_prev");
      await desk.confirm("auth:setup_unapplied_title", "auth:setup_unapplied_back");
      ok((await desk.page.inputValue("#setup-mail-host")) === "mail.lab.example", "the typed mail server is gone");
      await desk.click("radio", "auth:setup_mail_skip_label", { loose: true });
      await desk.page.locator("#setup-mail-host").waitFor({ state: "hidden" });
    });
    await step(desk, "a reload keeps the wizard and the saved mode", async () => {
      await desk.page.reload({ waitUntil: "domcontentloaded" });
      await titled("auth").waitFor();
      await desk.click("button", "auth:setup_wizard_mode");
      await titled("mode").waitFor();
      const community = desk.find("radio", "admin:features_mode_community", { loose: true });
      await until(async () => (await community.getAttribute("aria-checked")) === "true", 10, "community mode being the selected mode");
    });
    await step(desk, "every wizard step reads well in English at both widths", async () => {
      await desk.speak("en");
      await titled("auth").waitFor();
      await fit(desk, "auth:setup_wizard_auth");
      for (const id of ["access", "storage", "mode", "mail"]) {
        await next(id);
        await fit(desk, `auth:setup_wizard_${id}`);
      }
      await desk.speak("zh");
      await titled("auth").waitFor();
    });
    await need(desk, "the last click opens the dashboard", async () => {
      await desk.click("button", "auth:setup_wizard_finish");
      await desk.arrive("/");
      await fit(desk, HOME);
    });
  });
  await desk.close();

  await section("after the wizard", async () => {
    const guest = await Desk.open(browser, { tag: "guest" });
    await step(guest, "the used setup link is refused with an explanation", async () => {
      await guest.go(link.replace(BASE, ""));
      await fit(guest, "auth:setup_invalid_title");
    });
    await step(guest, "a wrong password is refused with a message", () => refusedSignIn(guest, { secret: "not-the-password" }));
    await step(guest, "the new password opens the page that was asked for", async () => {
      await signIn(guest, { from: "/admin/audit" });
      await guest.see("admin:audit_title");
    });
    await guest.close();
  });
  ok(done, "the setup wizard was not finished");
}

const FLOW = "flow-one";

// The console lays out only the rows in view, so their text is read from the document.
function consoleText(desk) {
  const log = desk.page.locator("main .font-mono.overflow-y-auto").first();
  return log.evaluate((box) => [...box.querySelectorAll(".whitespace-pre-wrap")].map((row) => row.textContent).join("\n"));
}

async function say(desk, server, command, reply) {
  if (desk.here() !== `/servers/${server}`) await desk.go(`/servers/${server}`);
  const input = desk.field("servers:command_label");
  const count = async () => ((await consoleText(desk)).match(new RegExp(reply.source, `g${reply.flags}`)) ?? []).length;
  await input.fill(command);
  // Earlier answers have to be on the page before they are counted.
  let shown = "";
  await until(async () => {
    const past = shown;
    shown = await consoleText(desk);
    return shown !== "" && shown === past;
  }, 30, "the console showing the earlier output", 1500);
  const before = await count();
  await input.press("Enter");
  await until(async () => (await count()) > before, 30, `the console answering ${command} with ${reply}`);
}

async function power(desk, key) {
  await desk.click("button", `servers:${key}`);
  const ask = desk.page.getByRole("alert").filter({ has: desk.page.getByRole("button", { name: desk.words.exact("common:cancel") }) }).filter({ visible: true }).first();
  const asked = await ask.waitFor({ timeout: 2500 }).then(() => true, () => false);
  if (asked) await desk.click("button", `servers:${key}`, { within: ask });
}

async function restart(desk, server) {
  await desk.go(`/servers/${server}`);
  await power(desk, "restart");
  await until(async () => (await desk.status(server)).phase !== "Running", 90, "the server leaving Running after the restart click", 1000);
  await desk.reach(server, "Running", 600);
}

async function openFile(desk, file) {
  await desk.click("button", { key: "files:open_file", vars: { name: file } });
  const box = await desk.dialog(new RegExp(literal(file)));
  await box.locator(".cm-content").waitFor();
  return box;
}

async function typeAtEnd(desk, box, text) {
  await box.locator(".cm-content").click();
  await desk.page.keyboard.press("Control+End");
  await desk.page.keyboard.type(text);
}

async function saveSettings(desk) {
  const bar = desk.field("servers:settings_save_bar");
  await desk.click("button", "servers:edit_server_submit");
  await bar.waitFor({ state: "hidden", timeout: 30000 });
}

async function flowCreate(desk) {
  return section("create and start a server", async () => {
    await need(desk, "Owner creates a Paper server by clicking and arrives at its page", async () => {
      await desk.go("/servers");
      await desk.click("button", "servers:create_server_btn");
      const box = await desk.dialog("servers:create_server_title");
      await box.locator("#cs-title").fill("Flow One");
      await desk.click("radio", "servers:software_type_paper", { within: box });
      await until(async () => /\d+\.\d+/.test(await box.locator("#cs-sw-version").innerText()), 90, "the dialog offering a Minecraft version");
      await box.locator("#create-server-memory").fill("1");
      await box.locator("#create-server-storage").fill("2");
      await box.locator('label:has(a[href*="MinecraftEULA"]) input[type=checkbox]').check();
      await fit(desk, "servers:create_server_title");
      await desk.click("button", "servers:create_server_submit", { within: box, secs: 90 });
      await box.waitFor({ state: "hidden", timeout: 60000 });
      await desk.arrive(`/servers/${FLOW}`);
    });
    await need(desk, "the new server starts by itself", async () => {
      await desk.see("servers:phase_running", { secs: 900 });
      await desk.reach(FLOW, "Running", 60);
      ok((await desk.api("PATCH", `/api/v1/servers/${FLOW}`, { idleStopSeconds: 0 })).status < 300, "the idle stop could not be switched off");
    });
    await step(desk, "the console answers a command", () => say(desk, FLOW, "list", /There are \d+ of a max/));
    await step(desk, "the console shows what the server logs", () => say(desk, FLOW, "say hello-from-the-panel", /\] hello-from-the-panel/));
    await step(desk, "arrow up brings the last command back", async () => {
      const input = desk.field("servers:command_label");
      await until(async () => (await input.inputValue()) === "" && (await input.isEnabled()), 10, "an empty command line");
      await input.press("ArrowUp");
      ok((await input.inputValue()) === "say hello-from-the-panel", `the command line holds ${await input.inputValue()}`);
    });
  });
}

async function flowFiles(desk) {
  await section("files", async () => {
    await need(desk, "a new file is written in the editor and stored", async () => {
      await desk.go(`/servers/${FLOW}/files`);
      await desk.page.evaluate((key) => localStorage.setItem(key, "1"), `felis:files:live-world-ok:${FLOW}`);
      await desk.page.reload({ waitUntil: "domcontentloaded" });
      await desk.click("button", "files:new_file");
      await desk.page.locator("#file-name").fill("hello.txt");
      await desk.click("button", "files:create");
      const box = await desk.dialog(/hello\.txt/);
      await box.locator(".cm-content").waitFor();
      await typeAtEnd(desk, box, "first line");
      await desk.click("button", "files:save", { within: box });
      await desk.see({ key: "files:saved", vars: { path: "hello.txt" } });
      await desk.find("button", { key: "files:open_file", vars: { name: "hello.txt" } }).waitFor();
      ok((await desk.stored(FLOW, "hello.txt")) === "first line", `the file holds ${JSON.stringify(await desk.stored(FLOW, "hello.txt"))}`);
    });
    await step(desk, "closing the editor with changes asks first and keeps or drops them as chosen", async () => {
      const box = await openFile(desk, "hello.txt");
      await typeAtEnd(desk, box, " unwanted");
      await desk.click("button", "common:cancel", { within: box });
      await desk.see("files:discard_prompt");
      await desk.click("button", "files:keep_editing");
      ok((await box.locator(".cm-content").innerText()).includes("unwanted"), "the text is gone after choosing to keep editing");
      await desk.click("button", "common:cancel", { within: box });
      await desk.click("button", "files:discard");
      await box.waitFor({ state: "hidden", timeout: 10000 });
      ok((await desk.stored(FLOW, "hello.txt")) === "first line", "discarded text was stored");
    });
    const sent = crypto.randomBytes(3 * 1024 * 1024);
    await need(desk, "a 3 MiB file is uploaded", async () => {
      await desk.page.locator("input[type=file][multiple]").first().setInputFiles({ name: "big.bin", mimeType: "application/octet-stream", buffer: sent });
      await desk.find("button", { key: "files:download_item", vars: { name: "big.bin" } }).waitFor({ timeout: 90000 });
    });
    await step(desk, "the download returns the same bytes", async () => {
      const got = await desk.download(() => desk.click("button", { key: "files:download_item", vars: { name: "big.bin" } }, { secs: 60 }));
      ok(got.name === "big.bin", `the browser saves ${got.name}`);
      ok(got.data.equals(sent), `${got.data.length} bytes came back for ${sent.length}, or their content differs`);
    });
    await step(desk, "a file is renamed and deleted", async () => {
      const remove = desk.find("button", { key: "files:delete_item", vars: { name: "renamed.bin" } });
      await desk.click("button", { key: "files:rename_item", vars: { name: "big.bin" } }, { secs: 60 });
      await desk.page.locator("#file-name").fill("renamed.bin");
      await desk.click("button", "files:rename");
      await remove.click({ timeout: 90000 });
      await desk.confirm({ key: "files:delete_file_title", vars: { name: "renamed.bin" } }, "files:delete");
      await desk.see({ key: "files:deleted", vars: { path: "renamed.bin" } }, { secs: 60 });
      await remove.waitFor({ state: "hidden", timeout: 15000 });
      ok((await desk.stored(FLOW, "renamed.bin")) === null, "the deleted file can still be read");
    });
  });
}

async function flowSettings(desk) {
  const settings = `/servers/${FLOW}/settings`;
  await section("settings", async () => {
    await step(desk, "2 GiB of memory are saved and shown after a reload", async () => {
      await desk.go(settings);
      await desk.page.locator("#edit-server-memory").fill("2");
      await desk.see("servers:settings_unsaved");
      await saveSettings(desk);
      await desk.page.reload({ waitUntil: "domcontentloaded" });
      await until(async () => (await desk.page.locator("#edit-server-memory").inputValue()) === "2", 15, "the memory field showing 2");
      ok((await desk.status(FLOW)).memory === "2Gi", `the API reports ${(await desk.status(FLOW)).memory}`);
    });
    await need(desk, "the form for server.properties saves the message, the difficulty and the player limit", async () => {
      await desk.go(`/servers/${FLOW}/files`);
      await desk.click("button", { key: "files:open_file", vars: { name: "server.properties" } });
      const box = await desk.dialog(/server\.properties/);
      await desk.click("radio", "files:properties_form", { within: box });
      await box.locator("#property-motd").fill("Lab panel flow");
      await desk.choose(box.locator("#property-difficulty"), "files:properties_option_hard");
      await box.locator("#property-max_players").fill("17");
      await fit(desk, /^server\.properties$/);
      await desk.click("button", "files:save", { within: box });
      await desk.see({ key: "files:saved", vars: { path: "server.properties" } });
      const stored = await desk.stored(FLOW, "server.properties");
      ok(/^difficulty=hard$/m.test(stored) && /^motd=Lab panel flow$/m.test(stored) && /^max-players=17$/m.test(stored), "the stored file misses the new values");
    });
    await step(desk, "after a restart by clicking the server runs with the new player limit", async () => {
      await restart(desk, FLOW);
      await say(desk, FLOW, "list", /max of 17 players/i);
    });
    await step(desk, "a new name and a tag appear in the server list, and the tag goes away again", async () => {
      await desk.go(settings);
      await desk.page.locator("#es-display").fill("Flow Renamed");
      await desk.page.locator("#es-tags").fill("lab-tag");
      await desk.page.locator("#es-tags").press("Enter");
      await saveSettings(desk);
      await desk.go("/servers", /^Flow Renamed$/);
      await desk.see(/^lab-tag$/);
      await desk.go(settings);
      await desk.click("button", { key: "servers:edit_server_tag_remove", vars: { tag: "lab-tag" } });
      await saveSettings(desk);
      await desk.go("/servers", /^Flow Renamed$/);
      ok(!(await desk.text(/^lab-tag$/).isVisible()), "the removed tag is still in the list");
    });
  });
}

async function flowUnsaved(desk) {
  const name = () => desk.page.locator("#es-display");
  let saved = "";
  // Browsers ask before leaving only after a real click, which fill alone is not.
  const fresh = async (text) => {
    await desk.go(`/servers/${FLOW}/settings`);
    await name().click();
    saved = await name().inputValue();
    await name().fill(text);
    await desk.see("servers:settings_unsaved");
  };
  await section("unsaved changes", async () => {
    await step(desk, "a click on another page with unsaved settings asks first and staying keeps them", async () => {
      await fresh("Unsaved name");
      await desk.find("link", "servers:tab_players").click();
      const box = desk.page.locator("[role=dialog], [role=alertdialog]").filter({ visible: true }).last();
      await box.waitFor({ timeout: 5000 }).catch(() => {
        throw new Error(`no question before leaving; the panel is at ${desk.here()}`);
      });
      await fit(desk);
      await desk.page.keyboard.press("Escape");
      await box.waitFor({ state: "hidden", timeout: 5000 });
      ok(desk.here().endsWith("/settings"), `the panel left for ${desk.here()}`);
      ok((await name().inputValue()) === "Unsaved name", "the typed name is gone");
    });
    await step(desk, "reloading the browser with unsaved settings asks first", async () => {
      await fresh("Unsaved again");
      const [question] = await Promise.all([
        desk.page.waitForEvent("dialog", { timeout: 10000 }),
        desk.page.evaluate(() => void setTimeout(() => location.reload(), 300)),
      ]);
      const kind = question.type();
      await question.dismiss();
      ok(kind === "beforeunload", `the browser opened a ${kind} dialog`);
      ok((await name().inputValue()) === "Unsaved again", "the typed name is gone");
    });
    await step(desk, "after discarding the changes the panel leaves without a question", async () => {
      await fresh("Unsaved third");
      await desk.click("button", "servers:settings_discard");
      ok((await name().inputValue()) === saved, `the name field shows ${await name().inputValue()} instead of ${saved}`);
      await desk.find("link", "servers:tab_players").click();
      await desk.arrive(`/servers/${FLOW}/players`, 5);
    });
  });
}

async function flowExpired(browser) {
  await section("session ends while editing", async () => {
    const desk = await Desk.open(browser, { tag: "expired" });
    await need(desk, "Owner signs in and opens a file", async () => {
      await signIn(desk, { from: `/servers/${FLOW}/files` });
      await typeAtEnd(desk, await openFile(desk, "hello.txt"), " kept after the session ended");
    });
    const editor = desk.page;
    await step(desk, "a session that ends while editing keeps the typed text, and signing in again lets it be saved", async () => {
      ok((await desk.api("POST", "/api/v1/auth/logout")).status < 300, "the session could not be ended");
      await desk.click("button", "files:save");
      await sleep(5000);
      const content = editor.locator(".cm-content");
      ok((await content.count()) === 1 && (await content.innerText()).includes("kept after the session ended"), `the editor with the typed text is gone; the page is at ${desk.here()}`);
      desk.use(await desk.context.newPage());
      await signIn(desk, { from: "/account" });
      await desk.page.close();
      desk.use(editor);
      await editor.bringToFront();
      await until(async () => (await desk.find("button", "files:save").isVisible()) && (await desk.find("button", "files:save").isEnabled()), 60, "the editor being usable after signing in again");
      ok((await content.innerText()).includes("kept after the session ended"), "the typed text is gone after signing in again");
      await desk.click("button", "files:save");
      await desk.see({ key: "files:saved", vars: { path: "hello.txt" } });
      ok((await desk.stored(FLOW, "hello.txt")).includes("kept after the session ended"), "the text was not stored");
    });
    await desk.close();
  });
}

async function flowSchedules(desk) {
  const vars = { name: "Lab task" };
  await section("schedules", async () => {
    await need(desk, "a schedule with a console command is created", async () => {
      await desk.go(`/servers/${FLOW}/schedules`);
      await desk.click("button", "schedules:new_task");
      const box = await desk.dialog("schedules:create_title");
      await desk.choose(desk.field({ key: "schedules:step_type_label", vars: { n: 1 } }, box), "schedules:step_command");
      await desk.field({ key: "schedules:step_command_label", vars: { n: 1 } }, box).fill("say scheduled-by-the-panel");
      await desk.field("schedules:field_label", box).fill("Lab task");
      await fit(desk, "schedules:create_title");
      await desk.click("button", "schedules:create", { within: box });
      await desk.see({ key: "schedules:created", vars });
    });
    await step(desk, "running it now reports success and the server executes the command", async () => {
      await desk.click("button", "schedules:run_now");
      await desk.confirm({ key: "schedules:run_title", vars }, "schedules:run_confirm");
      await desk.see({ key: "schedules:run_started", vars });
      await desk.see("schedules:result_ok", { secs: 180 });
      await desk.go(`/servers/${FLOW}`);
      await until(async () => /\] scheduled-by-the-panel/.test(await consoleText(desk)), 30, "the console showing the scheduled command");
    });
    await step(desk, "switching it off survives a reload, and it can be deleted", async () => {
      await desk.go(`/servers/${FLOW}/schedules`);
      const toggle = desk.find("switch", { key: "schedules:toggle_label", vars });
      await toggle.click();
      await until(async () => (await toggle.getAttribute("aria-checked")) === "false", 10, "the switch turning off");
      await desk.page.reload({ waitUntil: "domcontentloaded" });
      await toggle.waitFor();
      ok((await toggle.getAttribute("aria-checked")) === "false", "the schedule is on again after a reload");
      await desk.click("button", "schedules:delete");
      await desk.confirm({ key: "schedules:delete_title", vars }, "schedules:delete_confirm");
      await desk.see({ key: "schedules:deleted", vars });
      await desk.page.reload({ waitUntil: "domcontentloaded" });
      await desk.see("schedules:empty_title");
    });
  });
}

async function flowBackups(desk) {
  await section("backup and restore", async () => {
    const before = await desk.stored(FLOW, "hello.txt");
    await need(desk, "a backup of the running server is made and listed", async () => {
      ok(before, "hello.txt cannot be read before the backup");
      await desk.go(`/servers/${FLOW}/backups`);
      await desk.click("button", "backups:backup_now");
      await desk.see("backups:backup_started", { secs: 30 });
      await desk.find("button", ["backups:restore_btn_short", "backups:restore_btn"]).waitFor({ timeout: 300000 });
      await fit(desk, "backups:backup_now");
    });
    await step(desk, "the backup can be downloaded", async () => {
      const got = await desk.download(() => desk.click("button", "backups:download_btn"), 240);
      ok(got.data.length > 10000, `${got.name} holds only ${got.data.length} bytes`);
    });
    await need(desk, "restoring it by clicking brings the old file content back", async () => {
      const content = Buffer.from("written after the backup");
      const { status } = await desk.api("PUT", `/api/v1/servers/${FLOW}/file?path=hello.txt`, {
        content: content.toString("base64"),
        content_sha256: crypto.createHash("sha256").update(content).digest("hex"),
      });
      ok(status < 300, `changing the file answers ${status}`);
      ok((await desk.stored(FLOW, "hello.txt")) !== before, "the file did not change");
      await desk.go(`/servers/${FLOW}/backups`);
      await desk.click("button", ["backups:restore_btn_short", "backups:restore_btn"]);
      const box = await desk.dialog("backups:restore_btn");
      await desk.click("button", "backups:restore_confirm_yes", { within: box });
      await box.waitFor({ state: "hidden", timeout: 240000 });
      await until(async () => (await desk.stored(FLOW, "hello.txt")) === before, 480, "hello.txt holding the text from the backup", 5000);
    });
    await need(desk, "the restored server starts again", async () => {
      const resting = async () => {
        const { status, json } = await desk.api("GET", `/api/v1/servers/${FLOW}/jobs`);
        return status === 200 && !json.jobs.some((job) => (job.state === "running" && job.kind !== "export_backup") || job.then_restore === "pending");
      };
      await until(resting, 180, "the restore ending", 3000);
      await desk.reach(FLOW, "Stopped", 180);
      await desk.go(`/servers/${FLOW}`);
      await power(desk, "wake");
      await desk.see("servers:phase_running", { secs: 600 });
    });
  });
}

async function flowWhitelist(desk) {
  const player = "jeb_";
  // The message goes on with whether the running server has the change already.
  const applied = (key) => new RegExp(`(?:${desk.words.source({ key, vars: { player } })}).+`);
  await section("whitelist", async () => {
    await need(desk, "a player is added to the whitelist and the server knows the name", async () => {
      await desk.go(`/servers/${FLOW}/players`);
      const toggle = desk.page.locator("button[aria-expanded]").filter({ hasText: desk.words.part("servers:access_whitelist_title") }).first();
      await toggle.waitFor();
      if ((await toggle.getAttribute("aria-expanded")) === "false") await toggle.click();
      await desk.page.getByPlaceholder(desk.words.exact("servers:access_player_placeholder")).filter({ visible: true }).first().fill(player);
      await desk.click("button", "servers:access_whitelist_add");
      await desk.see(applied("servers:access_whitelist_added_from"), { secs: 30 });
      await desk.find("button", { key: "servers:access_whitelist_remove", vars: { player } }).waitFor();
      await say(desk, FLOW, "whitelist list", /whitelisted player[^\n]*jeb_/);
    });
    await step(desk, "the player is removed again", async () => {
      await desk.go(`/servers/${FLOW}/players`);
      const toggle = desk.page.locator("button[aria-expanded]").filter({ hasText: desk.words.part("servers:access_whitelist_title") }).first();
      await toggle.waitFor();
      if ((await toggle.getAttribute("aria-expanded")) === "false") await toggle.click();
      await desk.click("button", { key: "servers:access_whitelist_remove", vars: { player } });
      await desk.click("button", "servers:access_remove");
      await desk.see(applied("servers:access_whitelist_removed"), { secs: 30 });
      await desk.see("servers:access_whitelist_empty");
    });
  });
}

async function flowPeople(browser, desk) {
  const settings = `/servers/${FLOW}/settings`;
  await section("collaborators and protection", async () => {
    const mira = await Desk.open(browser, { tag: "mira", jar: "mira" });
    const anna = await Desk.open(browser, { tag: "anna", jar: "anna" });
    await step(mira, "a stranger does not get the console", () => mira.go(`/servers/${FLOW}`, "servers:console_not_yours_title"));
    await need(desk, "Owner adds a collaborator operator, who then finds the server and its console", async () => {
      await desk.go(settings, "servers:access_card_title");
      await desk.field("servers:collaborator_search_placeholder").fill("mira");
      await sleep(1000);
      await desk.choose(desk.field("servers:collaborator_select_placeholder"), /mira/, { loose: true });
      await desk.choose(desk.field("servers:collaborator_role_label"), "servers:collaborator_role_operator");
      await desk.click("button", "servers:collaborator_add");
      await desk.see({ key: "servers:collaborator_saved", vars: { name: "mira" } });
      await mira.go("/servers", /^Flow (Renamed|One)$/);
      await say(mira, FLOW, "list", /There are \d+ of a max/);
      ok(!(await mira.find("link", "servers:tab_files").isVisible()), "an operator is offered the files");
    });
    await step(mira, "a promotion to manager opens files and settings", async () => {
      await desk.choose(desk.field({ key: "servers:collaborator_role_for", vars: { name: "mira" } }), "servers:collaborator_role_manager");
      await until(async () => (await mira.status(FLOW)).accessRole === "manager", 15, "the API calling her a manager");
      await mira.go(`/servers/${FLOW}`);
      await mira.click("link", "servers:tab_files");
      await mira.find("button", { key: "files:open_file", vars: { name: "hello.txt" } }).waitFor();
      await mira.click("link", "servers:tab_settings");
      await mira.page.locator("#es-display").waitFor();
    });
    await step(mira, "a removed collaborator is out", async () => {
      await desk.click("button", { key: "servers:collaborator_remove_aria", vars: { name: "mira" } });
      await desk.see({ key: "servers:collaborator_removed", vars: { name: "mira" } });
      await mira.go(`/servers/${FLOW}`, "servers:console_not_yours_title");
    });
    await step(anna, "protection makes the server read-only for an admin, and lifting it opens it again", async () => {
      await desk.go(settings);
      await desk.page.locator("#server-protected-toggle").click();
      await desk.see("servers:protected_enabled_success");
      await desk.see("servers:protected_badge");
      await anna.go(`/servers/${FLOW}`, "servers:protected_readonly_title");
      ok(!(await anna.field("servers:command_label").isVisible()), "an admin can still type commands");
      await desk.page.locator("#server-protected-toggle").click();
      await desk.see("servers:protected_disabled_success");
      await anna.go(`/servers/${FLOW}`);
      await anna.field("servers:command_label").waitFor();
    });
    await mira.close();
    await anna.close();
  });
}

async function flowPhone(browser) {
  await section("on a phone", async () => {
    const desk = await Desk.open(browser, { tag: "phone", jar: "main", width: NARROW });
    await step(desk, "at 390 px the menu leads to the server, its console and its settings", async () => {
      await walkMenu(desk);
      await desk.page.locator(`a[href="/servers/${FLOW}"]`).filter({ visible: true }).first().click();
      await desk.arrive(`/servers/${FLOW}`);
      await say(desk, FLOW, "say typed-on-a-phone", /\] typed-on-a-phone/);
      await desk.click("link", "servers:tab_settings");
      await desk.page.locator("#es-display").waitFor();
    });
    await step(desk, "at 390 px a file is edited and saved", async () => {
      await desk.go(`/servers/${FLOW}/files`);
      const box = await openFile(desk, "hello.txt");
      await typeAtEnd(desk, box, " phone");
      const { problems } = await look(desk, { see: /^hello\.txt$/ });
      ok(problems.length === 0, problems.join("; "));
      await desk.click("button", "files:save", { within: box });
      await desk.see({ key: "files:saved", vars: { path: "hello.txt" } });
      ok((await desk.stored(FLOW, "hello.txt")).endsWith(" phone"), "the text was not stored");
    });
    await desk.close();
  });
}

async function retire(desk, server, kind) {
  await desk.go(`/servers/${server}/settings`, "servers:settings_danger_zone");
  await desk.click("button", `servers:retire_${kind}`);
  const box = desk.page.getByRole("dialog").filter({ has: desk.page.locator("#retire-confirm") });
  const confirm = desk.find("button", `servers:retire_confirm_${kind}`, { within: box });
  await confirm.waitFor();
  ok(await confirm.isDisabled(), "the dialog can be confirmed without typing the name");
  await desk.page.fill("#retire-confirm", server);
  await fit(desk, `servers:retire_confirm_${kind}`);
  await confirm.click();
  await box.waitFor({ state: "hidden", timeout: 30000 });
  await desk.go(`/servers/${server}`, `servers:retiring_title_${kind}`);
}

async function flowEnd(browser, desk) {
  await section("give up and delete", async () => {
    const uma = await Desk.open(browser, { tag: "uma", jar: "uma" });
    const created = await step(uma, "a user with a quota creates a server of her own", async () => {
      await uma.go("/servers");
      await uma.click("button", ["servers:create_server_btn", "dashboard:empty_onboarding_cta"]);
      const box = await uma.dialog("servers:self_create_title");
      await box.locator("#cs-title").fill("Uma Own");
      await uma.click("radio", "servers:software_type_paper", { within: box });
      await until(async () => /\d+\.\d+/.test(await box.locator("#cs-sw-version").innerText()), 90, "the dialog offering a Minecraft version");
      await box.locator("#create-server-memory").fill("1");
      await box.locator("#create-server-storage").fill("2");
      await uma.field("servers:create_server_start", box).uncheck();
      await box.locator('label:has(a[href*="MinecraftEULA"]) input[type=checkbox]').check();
      await fit(uma, "servers:self_create_title");
      await uma.click("button", "servers:create_server_submit", { within: box, secs: 90 });
      await box.waitFor({ state: "hidden", timeout: 60000 });
      await uma.arrive("/servers/uma-own");
      await uma.go("/servers", /^Uma Own$/);
    });
    const given = created && (await step(uma, "she gives it up by typing its name", () => retire(uma, "uma-own", "release")));
    const gone = await step(desk, "Owner deletes a server by typing its name", () => retire(desk, FLOW, "delete"));
    if (gone) {
      await step(desk, "the next reclaim run removes the deleted server and keeps its world as an archive", async () => {
        await until(async () => (await desk.api("GET", `/api/v1/servers/${FLOW}/status`)).status === 404, 1500, `${FLOW} disappearing`, 10000);
        await desk.go("/servers", "ops:fleet_title");
        await sleep(2000);
        ok(!(await desk.page.locator(`a[href="/servers/${FLOW}"]`).first().isVisible()), "the deleted server is still in the list");
        await desk.go("/archives", new RegExp(`^${FLOW}$`));
      });
    }
    if (given) {
      await step(uma, "the server she gave up leaves her list", async () => {
        await until(async () => {
          await uma.go("/servers", "servers:my_servers_title");
          await sleep(2000);
          return !(await uma.text(/^Uma Own$/).isVisible());
        }, gone ? 300 : 1500, "Uma Own leaving the list", 15000);
      });
    }
    await uma.close();
  });
}

async function flows(browser) {
  const desk = await Desk.open(browser, { tag: "owner", jar: "main" });
  if (await flowCreate(desk)) {
    await flowFiles(desk);
    await flowSettings(desk);
    await flowUnsaved(desk);
    await flowSchedules(desk);
    await flowBackups(desk);
    if (process.env.MOJANG === "yes") await flowWhitelist(desk);
    await flowPeople(browser, desk);
    await flowPhone(browser);
    await flowExpired(browser);
    await flowEnd(browser, desk);
  }
  await desk.close();
}

// mailSink accepts every message and keeps it, so that codes can be read back.
function mailSink(port) {
  const mails = [];
  const server = net.createServer((socket) => {
    let text = "";
    let data = null;
    const answer = (line) => socket.write(`${line}\r\n`);
    socket.on("error", () => {});
    socket.on("data", (chunk) => {
      text += chunk.toString("latin1");
      for (let end = text.indexOf("\r\n"); end >= 0; end = text.indexOf("\r\n")) {
        const line = text.slice(0, end);
        text = text.slice(end + 2);
        if (data && line === ".") {
          mails.push(data.join("\n"));
          data = null;
          answer("250 stored");
        } else if (data) {
          data.push(line.replace(/^\.\./, "."));
        } else if (/^DATA/i.test(line)) {
          data = [];
          answer("354 go on");
        } else if (/^QUIT/i.test(line)) {
          socket.end("221 bye\r\n");
        } else {
          answer("250 ok");
        }
      }
    });
    answer("220 lab mail sink");
  });
  return new Promise((ready, failed) => {
    server.on("error", failed);
    server.listen(port, "0.0.0.0", () => ready({ mails, close: () => server.close() }));
  });
}

async function mailCode(sink, from) {
  const mail = await until(() => sink.mails[from], 30, "a mail with a code arriving", 300);
  const code = mail.match(/^ {4}(\S+)$/m)?.[1];
  ok(code, "the mail holds no code");
  return code;
}

async function adminUsers(browser, desk) {
  const paula = await Desk.open(browser, { tag: "paula", lang: "en" });
  let page = "";
  let secret = "";
  const danger = async (button, title, confirm) => {
    await desk.click("button", `admin:${button}`);
    await desk.confirm(`admin:${title}`, `admin:${confirm}`);
  };
  await section("users", async () => {
    await need(desk, "Owner creates a user and gets a sign-in link", async () => {
      await desk.go("/admin/users");
      await desk.click("button", "admin:users_create_btn");
      const box = await desk.dialog("admin:users_create_title");
      await box.locator("#create-user-username").fill("paula");
      await fit(desk, "admin:users_create_title");
      await desk.click("button", "admin:users_create_btn", { within: box });
      await desk.arrive(/^\/admin\/users\/[^/]+$/);
      page = desk.here();
      const minted = await desk.dialog("admin:users_setup_link_title");
      await desk.click("button", "admin:users_setup_link_btn", { within: minted });
      await desk.see("admin:users_setup_link_expires", { within: minted });
      const shown = await minted.locator("code").filter({ hasText: "#token=" }).first().textContent();
      const token = shown.match(/#token=([A-Za-z0-9_-]+)/)?.[1];
      ok(token, "the dialog shows no link with a token");
      await desk.click("button", "common:close_sr", { within: minted });
      await paula.go(`/setup#token=${token}`, "account:no_sign_in_method");
      ok(paula.here() === "/account", `the link opens ${paula.here()}`);
    });
    await need(paula, "the page asks for a sign-in method until the user has set up an authenticator", async () => {
      await fit(paula, "account:no_sign_in_method");
      await paula.click("button", "auth:setup_totp_begin");
      secret = await shownSecret(paula);
      await paula.page.fill("#totp-enroll-code", totp(secret));
      await paula.click("button", "auth:setup_totp_verify");
      await paula.see("account:totp_enabled_label");
      await until(async () => !(await paula.text("account:no_sign_in_method").isVisible()), 15, "the request for a sign-in method going away");
      await paula.go("/", HOME);
    });
    await step(paula, "a user without a quota or without a linked player reads why she cannot create a server, with both she is offered one", async () => {
      const create = paula.find("button", "servers:create_server_btn");
      await paula.go("/servers", "servers:self_create_blocked_no_quota");
      ok(!(await create.isVisible()), "a user without a quota is offered a new server");
      await desk.go(page, "admin:users_quotas");
      await desk.click("radio", "admin:user_quota_mode_custom");
      for (const [field, value] of [["servers", "1"], ["memory", "2"], ["cpu", "2"], ["storage", "5"]]) await desk.page.fill(`#user-quota-${field}`, value);
      await desk.click("button", "admin:user_quota_save");
      await desk.see("admin:user_quota_saved");
      await paula.go("/servers");
      await paula.page.getByText(paula.words.part("servers:self_create_blocked_not_linked")).filter({ visible: true }).first().waitFor();
      ok(!(await create.isVisible()), "a user without a linked player is offered a new server");
      // The UUID of jeb_, because the panel asks Mojang about it.
      const player = "853c80ef-3c37-49fd-aa49-938b674adae6";
      await desk.click("button", "admin:users_link_add");
      await desk.page.fill("#user-detail-player", player);
      await desk.click("button", "admin:users_link_confirm");
      await desk.see(new RegExp(`^${player}$`));
      await paula.go("/servers", "servers:my_servers_title");
      await until(async () => (await create.isVisible()) && (await create.isEnabled()), 15, "the create button being offered");
    });
    await step(paula, "a disabled user is signed out at once and can sign in again when enabled", async () => {
      await desk.go(page);
      await danger("users_danger_disable_btn", "users_danger_disable_dlg_title", "users_danger_disable_btn");
      await desk.find("button", "admin:users_danger_enable_btn").waitFor();
      await paula.go("/account");
      await paula.arrive("/login");
      await danger("users_danger_enable_btn", "users_danger_enable_dlg_title", "users_danger_enable_btn");
      await desk.find("button", "admin:users_danger_disable_btn").waitFor();
      await signIn(paula, { kind: "totp", account: "paula", secret: await freshCode(secret) });
      await paula.see("account:title");
    });
  });
  return { paula, page: () => page, secret: () => secret, danger };
}

async function adminMode(browser, desk, paula) {
  const guest = await Desk.open(browser, { tag: "guest", lang: "en" });
  const change = async (mode) => {
    await desk.go("/admin/platform?tab=general");
    const group = desk.page.getByRole("group", { name: desk.words.exact("admin:features_mode_label") });
    await desk.click("button", `admin:features_mode_${mode}`, { loose: true, within: group });
    await desk.click("button", "admin:features_save");
    const box = await desk.dialog(`admin:features_switch_title_${mode}`);
    await desk.click("button", "admin:features_switch_confirm", { within: box });
    await desk.see("admin:features_saved", { secs: 30 });
    ok((await desk.api("GET", "/api/v1/settings/features")).json.mode === mode, `the API does not report ${mode} mode`);
  };
  await section("platform mode", async () => {
    await step(paula, "a switch to team mode shows on the sign-in page and closes the panel for a user without a server", async () => {
      await change("team");
      await guest.go("/login", "auth:login_subtitle_team");
      await paula.go("/account");
      await paula.arrive("/login");
      await paula.see("auth:team_mode_blocked_notice");
    });
    await need(desk, "a switch back to community mode opens the panel again", async () => {
      await change("community");
      await paula.go("/account", "account:title");
    });
  });
  await guest.close();
}

async function adminMail(browser, desk) {
  const sink = await mailSink(2525);
  const mailbox = "owner@lab.example";
  const guest = await Desk.open(browser, { tag: "mail-guest", lang: "en" });
  await section("mail", async () => {
    await need(desk, "a relay that does not answer is refused, a working one is saved", async () => {
      await desk.go("/admin/platform?tab=notices");
      await desk.page.fill("#mail-host", process.env.RUNNER_IP);
      await desk.choose(desk.page.locator("#mail-port"), "admin:mail_port_587");
      await desk.page.fill("#mail-from", "felis@lab.example");
      const tls = desk.page.locator("#mail-tls");
      if ((await tls.getAttribute("aria-checked")) === "true") await tls.click();
      const status = await desk.answer(/\/api\/v1\/settings\/smtp$/, () => desk.click("button", "admin:mail_save"));
      ok(status >= 400 && status < 500, `saving a relay that does not answer returns ${status}`);
      await desk.page.getByRole("alert").filter({ visible: true }).first().waitFor({ timeout: 15000 });
      await desk.choose(desk.page.locator("#mail-port"), "admin:mail_port_2525");
      await desk.click("button", "admin:mail_save");
      await desk.see("admin:mail_saved", { secs: 60 });
      await desk.see("admin:mail_source_panel");
    });
    await need(desk, "Owner verifies an address with the code from the mail", async () => {
      await desk.go("/account", "account:email_step1");
      const count = sink.mails.length;
      await desk.page.getByPlaceholder("user@example.com").fill(mailbox);
      await desk.click("button", "account:send_code");
      await desk.see("account:email_step2", { secs: 30 });
      await desk.page.getByPlaceholder(desk.words.exact("account:otp_code_placeholder")).fill(await mailCode(sink, count));
      await desk.click("button", "account:email_verify_btn");
      await desk.see("account:email_verified");
      await desk.see(new RegExp(`^${literal(mailbox)}$`));
    });
    await step(desk, "the test mail arrives", async () => {
      await desk.go("/admin/platform?tab=notices");
      const count = sink.mails.length;
      await desk.click("button", "admin:mail_test");
      await desk.see("admin:mail_test_sent", { secs: 60 });
      const mail = await until(() => sink.mails[count], 15, "the test mail arriving");
      ok(new RegExp(`^To: .*${literal(mailbox)}`, "mi").test(mail), "the test mail went to another address");
    });
    await step(guest, "the sign-in page offers mail and the code from the mail signs in", async () => {
      await guest.go("/login", "auth:email_address");
      const count = sink.mails.length;
      await guest.page.fill("#email", mailbox);
      await guest.click("button", "auth:send_otp");
      const code = await mailCode(sink, count);
      await guest.page.fill("#otpCode", code);
      await guest.click("button", "auth:otp_btn");
      await guest.arrive("/");
      await guest.see(HOME);
      await guest.click("button", "account:sign_out");
      await guest.arrive("/login");
    });
    await step(guest, "clearing the relay removes mail from the sign-in page", async () => {
      await desk.click("button", "admin:mail_clear");
      const box = await desk.dialog("admin:mail_clear");
      await desk.click("button", "admin:mail_clear", { within: box });
      await desk.see("admin:mail_cleared", { secs: 30 });
      await guest.go("/login", LOGIN);
      await sleep(2000);
      ok(!(await guest.page.locator("#email").isVisible()), "the sign-in page still offers mail");
    });
  });
  await guest.close();
  sink.close();
}

const LOGO = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==", "base64");

async function adminBranding(browser, desk) {
  const guest = await Desk.open(browser, { tag: "brand-guest", lang: "en" });
  const logo = () => guest.page.locator('img[alt="Lab Panel"]').first();
  await section("branding", async () => {
    await need(desk, "a new name and notice are saved", async () => {
      await desk.go("/admin/platform?tab=general", "admin:branding_title");
      await desk.page.fill("#branding-name", "Lab Panel");
      await desk.page.fill("#branding-notice", "Maintenance on Sunday");
      await desk.click("button", "admin:branding_save");
      await desk.see("admin:branding_saved");
    });
    await step(guest, "the sign-in page shows the name and the notice", async () => {
      await guest.go("/login", /Lab Panel/);
      await fit(guest, /^Maintenance on Sunday$/);
      ok((await guest.page.title()).includes("Lab Panel"), `the browser tab says ${await guest.page.title()}`);
    });
    await step(guest, "an uploaded logo is shown on the sign-in page and can be removed", async () => {
      await desk.page.locator("input[type=file]").and(desk.page.getByLabel(desk.words.exact("admin:branding_logo_upload"))).setInputFiles({ name: "logo.png", mimeType: "image/png", buffer: LOGO });
      await desk.see("admin:branding_image_uploaded", { secs: 30 });
      await guest.go("/login");
      await until(() => logo().evaluate((img) => img.naturalWidth > 0), 15, "the logo loading on the sign-in page");
      await desk.click("button", "admin:branding_logo_remove");
      await desk.see("admin:branding_image_removed", { secs: 30 });
      await guest.go("/login", /Lab Panel/);
      await sleep(1000);
      ok((await logo().count()) === 0, "the removed logo is still shown");
    });
    await step(desk, "the old name comes back", async () => {
      await desk.page.fill("#branding-name", "Felis");
      await desk.page.fill("#branding-notice", "");
      await desk.click("button", "admin:branding_save");
      await desk.see("admin:branding_saved");
      await guest.go("/login", LOGIN);
      ok(!(await guest.text(/^Maintenance on Sunday$/).isVisible()), "the old notice is still shown");
    });
  });
  await guest.close();
}

async function hostTask(desk, action, start, sign = "admin:node_control_state_succeeded") {
  const tasks = async () => (await desk.api("GET", TASKS)).json?.tasks ?? [];
  const before = new Set((await tasks()).map((task) => task.id));
  await start();
  const ended = await until(
    async () => (await tasks()).find((task) => task.request.action === action && !before.has(task.id) && task.state !== "running"),
    420,
    `the host task ${action} ending`,
    3000,
  );
  const task = (await desk.api("GET", `${TASKS}/tasks/${ended.id}`)).json ?? ended;
  ok(task.state === "succeeded", `the host task ${action} ended as ${task.state}: ${task.error ?? ""} ${(task.log ?? "").slice(-400)}`);
  await desk.see(sign);
  return task;
}

function filesBelow(dir) {
  let entries = [];
  try {
    entries = fs.readdirSync(dir, { withFileTypes: true });
  } catch {}
  return entries.flatMap((entry) => (entry.isDirectory() ? filesBelow(path.join(dir, entry.name)) : [path.join(dir, entry.name)]));
}

async function adminOffsite(desk) {
  const page = "/admin/updates?tab=offsite";
  await section("off-site copy", async () => {
    await need(desk, "a bucket is set up from the card", async () => {
      await desk.go(page, "admin:offsite_not_configured");
      await desk.click("button", "admin:offsite_configure");
      const values = { endpoint: `http://${process.env.RUNNER_IP}:7070`, bucket: "felis", region: "us-east-1", accessKey: "lab-access", secretKey: "lab-secret-key" };
      for (const [field, value] of Object.entries(values)) await desk.page.fill(`#offsite-${field}`, value);
      await fit(desk, "admin:offsite_title");
      await hostTask(desk, "offsite-configure", () => desk.click("button", "admin:offsite_save"));
      await desk.go(page);
      await desk.see(new RegExp(literal(values.endpoint)));
    });
    await need(desk, "a copy started by clicking reaches the bucket", async () => {
      await until(() => desk.find("button", "admin:offsite_sync_now").isEnabled(), 420, "the copy button becoming available", 3000);
      const since = Date.now() - 5000;
      await hostTask(desk, "offsite-sync", () => desk.click("button", "admin:offsite_sync_now"));
      const copied = async () => {
        const status = (await desk.api("GET", "/api/v1/platform/host")).json?.offsite?.status;
        ok(status, "the host reports no copy");
        ok(!status.last_error, status.last_error);
        return Date.parse(status.last_success) >= since;
      };
      await until(copied, 420, "the copy ending without an error", 5000);
      const files = filesBelow(process.env.S3_DIR);
      ok(files.some((file) => /felis-db-\d{8}T\d{6}Z/.test(file)), `the bucket holds ${files.length} files and no database bundle`);
      await desk.go(page, "admin:offsite_state_ok");
    });
    await step(desk, "the key check and the list of copies answer", async () => {
      await hostTask(desk, "offsite-check-key", () => desk.click("button", "admin:offsite_check_key"));
      const { log } = await hostTask(desk, "offsite-list", () => desk.click("button", "admin:offsite_list"));
      ok(/felis-db-\d{8}T\d{6}Z/.test(log ?? ""), `the list names no database bundle: ${(log ?? "").slice(-300)}`);
    });
    await step(desk, "the off-site copy is switched off again", async () => {
      await hostTask(desk, "offsite-disable", async () => {
        await desk.click("button", "admin:offsite_disable");
        await desk.confirm("admin:offsite_disable_title", "admin:offsite_disable");
      });
      await desk.go(page, "admin:offsite_not_configured");
    });
  });
}

async function adminMaintenance(desk) {
  const day = (days) => new Date(Date.now() + days * 86400000).toISOString().slice(0, 10);
  await section("update page and nodes", async () => {
    await step(desk, "the update page names the installed version", async () => {
      const { version } = (await desk.api("GET", "/config.json")).json.build;
      await desk.go("/admin/updates?tab=updates");
      // A badge stands in the same heading, so the heading only begins with the title.
      await desk.find("heading", "admin:versions_title", { loose: true }).waitFor({ timeout: 30000 });
      await desk.see({ key: "admin:versions_checked", vars: { felis: version } }, { secs: 30 });
      await fit(desk, "admin:versions_title");
    });
    await step(desk, "an update window that ends before it starts is refused, a right one is kept until it is cleared", async () => {
      await desk.page.fill("#startTime", `${day(2)}T04:00`);
      await desk.page.fill("#endTime", `${day(2)}T02:00`);
      await desk.click("button", "admin:updates_submit_btn");
      await desk.see("admin:updates_validation_order");
      await desk.page.fill("#endTime", `${day(2)}T06:00`);
      await desk.click("button", "admin:updates_submit_btn");
      await desk.see("admin:updates_save_success");
      await desk.go("/admin/updates?tab=updates", "admin:updates_status_pending");
      const kept = await desk.page.inputValue("#endTime");
      ok(kept === `${day(2)}T06:00`, `the form shows ${kept}`);
      await desk.click("button", "admin:updates_clear_btn");
      await desk.see("admin:updates_clear_success");
      await desk.see("admin:updates_status_unset");
    });
    await step(desk, "the health check runs from the panel and shows its report", async () => {
      await desk.go("/admin/updates?tab=diagnostics", "admin:doctor_title");
      await hostTask(desk, "doctor", () => desk.click("button", "admin:doctor_run"), "admin:doctor_at");
      await fit(desk, "admin:doctor_title");
    });
    await step(desk, "a support bundle is made and downloaded", async () => {
      await hostTask(desk, "support-bundle", () => desk.click("button", "admin:support_create"));
      const got = await desk.download(() => desk.text("admin:host_task_download").click());
      ok(got.data.length > 1000, `${got.name} holds only ${got.data.length} bytes`);
    });
    await step(desk, "the node page lists the host and its servers", async () => {
      await desk.go("/admin/platform?tab=nodes", "servers:nodes_cluster_title");
      await desk.see("servers:nodes_single_footer");
      await fit(desk, "servers:nodes_cluster_title");
      await desk.click("button", "servers:nodes_toggle_expand");
      await desk.see(/anchor/);
    });
  });
}

async function adminAudit(desk) {
  await section("audit", async () => {
    await step(desk, "a filter on the action finds the created user, a filter without a match says so", async () => {
      await desk.go("/admin/audit", "admin:audit_title");
      await desk.page.fill("#audit-filter-action", "user.create");
      await desk.click("button", "admin:audit_filter_apply");
      await until(async () => {
        const rows = await desk.page.locator("main tbody tr").allInnerTexts();
        return rows.length > 0 && rows.every((row) => row.includes("user.create"));
      }, 15, "only rows with user.create remaining");
      await desk.click("button", "admin:audit_open_detail");
      const box = await desk.dialog("admin:audit_detail_title");
      ok(/user\.create/.test(await box.innerText()), "the details name another action");
      await fit(desk, "admin:audit_detail_title");
      await desk.page.keyboard.press("Escape");
      await desk.page.fill("#audit-filter-action", "no.such.action");
      await desk.click("button", "admin:audit_filter_apply");
      await desk.see("admin:audit_empty_title");
    });
    await step(desk, "the exported file holds the created user, one JSON object per line", async () => {
      await desk.go("/admin/updates?tab=backups", "admin:audit_export_title");
      await desk.page.fill("#audit-since", new Date(Date.now() - 2 * 86400000).toISOString().slice(0, 10));
      const got = await desk.download(() => desk.click("button", "admin:audit_export_download"));
      const rows = got.data.toString("utf8").trim().split("\n").map((line) => JSON.parse(line));
      ok(got.name.endsWith(".jsonl"), `the browser saves ${got.name}`);
      ok(rows.some((row) => JSON.stringify(row).includes('"user.create"')), `${rows.length} rows without user.create`);
    });
  });
}

async function adminAccount(browser, desk) {
  const other = await Desk.open(browser, { tag: "other", lang: "en" });
  const setPassword = async (password) => {
    await desk.go("/account", "account:title");
    await desk.field("auth:setup_password_input").fill(password);
    await desk.field("auth:setup_password_confirm").fill(password);
    await desk.click("button", "auth:setup_password_change");
    await desk.see("auth:setup_password_saved");
  };
  await section("account", async () => {
    await step(desk, "signing out the other devices ends their sessions", async () => {
      await signIn(other);
      await desk.go("/account", "account:session_this_device");
      await desk.click("button", "account:sessions_sign_out_others");
      const box = await desk.dialog("account:sessions_sign_out_others_title");
      await desk.click("button", "account:sessions_sign_out_others", { within: box });
      await desk.see("account:sessions_signed_out_others", { secs: 30 });
      await other.go("/account");
      await other.arrive("/login");
      ok((await desk.api("GET", "/api/v1/me")).status === 200, "this device was signed out as well");
    });
    await step(desk, "after a password change the old password is refused and the new one works", async () => {
      await setPassword("lab-owner-password-2");
      await refusedSignIn(other, { secret: PASSWORD });
      await signIn(other, { secret: "lab-owner-password-2" });
    });
    await step(desk, "the first password is set again", () => setPassword(PASSWORD));
    await step(desk, "an authenticator is added, signs in and is removed", async () => {
      await desk.go("/account", "account:totp_card_title");
      await desk.click("button", "auth:setup_totp_begin");
      const secret = await shownSecret(desk);
      await fit(desk, "account:totp_card_title");
      await desk.page.fill("#totp-enroll-code", totp(secret));
      await desk.click("button", "auth:setup_totp_verify");
      await desk.see("account:totp_enabled_label");
      const phone = await Desk.open(browser, { tag: "totp", lang: "en", width: NARROW });
      try {
        await signIn(phone, { kind: "totp", secret: await freshCode(secret) });
        await phone.see("account:title");
      } finally {
        await phone.close();
      }
      await desk.click("button", "account:totp_remove_btn");
      const box = await desk.dialog("account:totp_remove_title");
      await desk.click("button", "account:totp_remove_btn", { within: box });
      await desk.find("button", "auth:setup_totp_begin").waitFor();
    });
    await step(desk, "an API key works until it is revoked", async () => {
      await desk.go("/admin/platform?tab=access", "admin:api_tokens_title");
      const toggle = desk.page.locator("#api-tokens-enabled");
      await toggle.waitFor();
      if ((await toggle.getAttribute("aria-checked")) === "false") {
        await toggle.click();
        await desk.click("button", "admin:api_tokens_save");
        await desk.see("admin:api_tokens_saved");
      }
      await desk.go("/account", "account:api_tokens_title");
      await desk.click("button", "account:api_token_create");
      await desk.page.fill("#api-token-name", "lab");
      await desk.click("button", "account:api_token_create_submit");
      const box = await desk.dialog("account:api_token_created_title");
      const key = (await box.locator("code").first().innerText()).trim();
      await desk.click("button", "account:api_token_saved", { within: box });
      const robot = await request.newContext({ ignoreHTTPSErrors: true, extraHTTPHeaders: { Authorization: `Bearer ${key}` } });
      const answer = async () => {
        const res = await robot.get(`${BASE}/api/v1/me`);
        return res.ok() ? (await res.json()).username : res.status();
      };
      ok((await answer()) === "owner", `the key answers ${await answer()}`);
      await desk.click("button", { key: "account:api_token_revoke_aria", vars: { name: "lab" } });
      await desk.confirm({ key: "account:api_token_revoke_title", vars: { name: "lab" } }, "account:api_token_revoke");
      await desk.see({ key: "account:api_token_revoked", vars: { name: "lab" } });
      ok((await answer()) === 401, `the revoked key answers ${await answer()}`);
      await robot.dispose();
    });
  });
  await other.close();
}

async function admin(browser) {
  const desk = await Desk.open(browser, { tag: "admin", lang: "en" });
  const signedIn = await section("sign in", () =>
    need(desk, "Owner signs in with the password and lands on the page that was asked for", async () => {
      await signIn(desk, { from: "/admin/users" });
      await desk.see("admin:users_title");
    }),
  );
  if (!signedIn) return;
  const { paula, page, secret, danger } = await adminUsers(browser, desk);
  if (secret()) {
    await adminMode(browser, desk, paula);
    await section("reset and delete a user", async () => {
      await step(paula, "a reset authenticator no longer signs in", async () => {
        await desk.go(page());
        await danger("users_danger_totp_btn", "users_danger_totp_dlg_title", "users_danger_totp_yes");
        await paula.context.clearCookies();
        await refusedSignIn(paula, { kind: "totp", account: "paula", secret: await freshCode(secret()) });
      });
      await step(desk, "a deleted user leaves the list", async () => {
        await desk.go(page());
        await danger("users_danger_delete_btn", "users_danger_delete_dlg_title", "users_danger_delete_yes");
        await desk.arrive("/admin/users");
        await desk.see(/^owner$/);
        ok(!(await desk.page.locator(`a[href="${page()}"]`).first().isVisible()), "the deleted user is still listed");
      });
    });
  }
  await paula.close();
  await adminMail(browser, desk);
  await adminBranding(browser, desk);
  await adminMaintenance(desk);
  await adminAudit(desk);
  await adminOffsite(desk);
  await adminAccount(browser, desk);
  await section("sign out", () =>
    step(desk, "signing out closes the panel", async () => {
      await desk.go("/", HOME);
      await desk.click("button", "account:sign_out");
      await desk.arrive("/login");
      await desk.go("/account");
      await desk.arrive("/login");
    }),
  );
  await desk.close();
}

async function launch(actions) {
  const [action, ...args] = process.argv.slice(2);
  await loadTexts();
  // At the time limit the whole script has to end, which Playwright's own handler would prevent.
  const browser = await chromium.launch({ handleSIGTERM: false });
  try {
    await actions[action](browser, ...args);
  } finally {
    await browser.close();
  }
  console.log(`${action} reached its end`);
}

const run = (actions) =>
  launch(actions).catch((err) => {
    console.error(err.stack ?? String(err));
    process.exit(1);
  });

module.exports = {
  BASE, Desk, HUNT_ROOT, LOGIN, PASSWORD, WIDE,
  consoleText, freshCode, hostTask, look, need, ok, openFile, power, run, saveSettings, section, shownSecret, signIn, sleep, step, totp, typeAtEnd, until,
};

if (require.main === module) run({ wizard, walk, flows, admin });
