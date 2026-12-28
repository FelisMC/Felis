// newcomer.cjs newcomer follows the quick start in headless Chromium, from the setup link to two servers, and keeps a picture of every screen.
const path = require("path");
const { BASE, Desk, look, need, ok, PASSWORD, run, section, step, until, WIDE } = require("./panel.cjs");

const { OUT, SERVER_IP, SETUP_LINK } = process.env;
const NARROW = 390;

let shot = 0;

async function screen(desk, name, see, { waiting = false } = {}) {
  const found = [];
  shot += 1;
  for (const width of [NARROW, WIDE]) {
    await desk.page.setViewportSize({ width, height: width === NARROW ? 844 : 900 });
    const { problems } = await look(desk, { see, waiting });
    found.push(...problems.map((problem) => `at ${width} px: ${problem}`));
    await desk.page.screenshot({ path: path.join(OUT, `newcomer-${String(shot).padStart(2, "0")}-${name}-${width}.png`), fullPage: true });
  }
  ok(found.length === 0, found.join("; "));
}

async function fillDialog(desk, title) {
  const box = await desk.dialog("servers:create_server_title");
  await box.locator("#cs-title").fill(title);
  await desk.see("servers:create_server_id_auto", { within: box });
  await until(async () => /\d+\.\d+/.test(await box.locator("#cs-sw-version").innerText()), 120, "the dialog offering a Minecraft version");
  await box.locator('label:has(a[href*="MinecraftEULA"]) input[type=checkbox]').check();
  return box;
}

async function create(desk, box, server) {
  await desk.click("button", "servers:create_server_submit", { within: box, secs: 90 });
  await box.waitFor({ state: "hidden", timeout: 120000 });
  await desk.arrive(`/servers/${server}`);
}

async function newcomer(browser) {
  const desk = await Desk.open(browser, { tag: "newcomer" });

  await section("the wizard", async () => {
    await need(desk, "the link opens with the sign-in method", async () => {
      await desk.go(SETUP_LINK.replace(BASE, ""), "auth:setup_wizard_auth");
      await screen(desk, "wizard", "auth:setup_title");
    });
    await need(desk, "a password is enough to enter the panel", async () => {
      await desk.click("tab", "auth:setup_password_title", { loose: true });
      await desk.field("auth:setup_password_input").fill(PASSWORD);
      await desk.field("auth:setup_password_confirm").fill(PASSWORD);
      await desk.click("button", "auth:setup_password_submit");
      await desk.see({ key: "auth:setup_auth_ready_hint", vars: { name: "owner" } });
      await screen(desk, "wizard-ready", "auth:setup_title");
      await desk.click("button", "auth:setup_wizard_finish");
      await desk.arrive("/");
    });
    await step(desk, "the empty dashboard offers the first server", () => screen(desk, "dashboard-empty", "dashboard:empty_onboarding_cta"));
  });

  await section("the first server", async () => {
    await need(desk, "a server with a Chinese name is created without another choice", async () => {
      await desk.click("button", "dashboard:empty_onboarding_cta");
      const box = await fillDialog(desk, "生存世界");
      await screen(desk, "create", "servers:create_server_title");
      await create(desk, box, "server-1");
    });
    await step(desk, "its page while it starts", () => screen(desk, "starting", /^生存世界$/, { waiting: true }));
    await need(desk, "it starts by itself", async () => {
      await desk.reach("server-1", "Running", 1200);
      await desk.see("servers:phase_running", { secs: 60 });
    });
    await step(desk, "its page shows the address to enter in Minecraft", async () => {
      await desk.see(new RegExp(`^${SERVER_IP.replaceAll(".", "\\.")}$`));
      await screen(desk, "running", /^生存世界$/);
    });
  });

  await section("the second server", async () => {
    await need(desk, "it is created without starting", async () => {
      await desk.go("/servers");
      await desk.click("button", "servers:create_server_btn");
      const box = await fillDialog(desk, "创造世界");
      await desk.field("servers:create_server_start", box).uncheck();
      await create(desk, box, "server-2");
      const { phase } = await desk.status("server-2");
      ok(phase === "Stopped", `the server is ${phase}`);
    });
    await step(desk, "its page says how to give it an address", async () => {
      await desk.see("common:address_default_only");
      await screen(desk, "no-address", /^创造世界$/);
    });
    await step(desk, "the list shows both servers", async () => {
      await desk.go("/servers", /^创造世界$/);
      await screen(desk, "list", /^生存世界$/);
    });
    await step(desk, "the dashboard shows both servers", async () => {
      await desk.go("/", "dashboard:title");
      await screen(desk, "dashboard", "dashboard:title");
    });
  });
  await desk.close();
}

run({ newcomer });
