// panel-careful.cjs careful checks what needs two windows, an interruption or exact timing; panel.sh prepares the machine and the accounts.
const { execFileSync } = require("child_process");
const crypto = require("crypto");
const fs = require("fs");
const http = require("http");
const net = require("net");
const path = require("path");
const { request } = require("playwright");
const {
  BASE, Desk, HUNT_ROOT, LOGIN, PASSWORD, WIDE,
  consoleText, freshCode, hostTask, look, need, ok, openFile, power, run, saveSettings, section, shownSecret, signIn, sleep, step, totp, typeAtEnd, until,
} = require("./panel.cjs");

const { KIM, OTTO, RUNNER_IP, SOURCE_URL } = process.env;
const PHONE = 375;
const MIB = 1024 * 1024;
const BIG = 45 * MIB;
const FIREFOX = "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:140.0) Gecko/20100101 Firefox/140.0";

const secretOf = (name) => fs.readFileSync(path.join(HUNT_ROOT, "secrets", name), "utf8").trim();
const matches = (text, pattern) => (text.match(pattern) ?? []).length;

async function gone(locator, secs, what) {
  await locator.waitFor({ state: "hidden", timeout: secs * 1000 }).catch(() => {
    throw new Error(`still there after ${secs} s: ${what}`);
  });
}

async function put(desk, server, file, text) {
  const content = Buffer.from(text);
  const { status, text: answer } = await desk.api("PUT", `/api/v1/servers/${server}/file?path=${encodeURIComponent(file)}`, {
    content: content.toString("base64"),
    content_sha256: crypto.createHash("sha256").update(content).digest("hex"),
  });
  ok(status < 300, `writing ${file} answers ${status}: ${answer.slice(0, 200)}`);
}

async function sizeOf(desk, server, file) {
  const { status, json } = await desk.api("GET", `/api/v1/servers/${server}/files?path=`);
  ok(status === 200, `the file list of ${server} answers ${status}`);
  return json.entries.find((entry) => entry.name === file)?.size ?? null;
}

async function command(desk, server, text) {
  const { status, text: answer } = await desk.api("POST", `/api/v1/servers/${server}/command`, { command: text });
  ok(status < 300, `the command "${text}" answers ${status}: ${answer.slice(0, 200)}`);
}

async function openFiles(desk, server) {
  await desk.go(`/servers/${server}/files`);
  await desk.page.evaluate((key) => localStorage.setItem(key, "1"), `felis:files:live-world-ok:${server}`);
  await desk.page.reload({ waitUntil: "domcontentloaded" });
  await desk.find("button", "files:new_file").waitFor({ timeout: 30000 });
}

// forgive drops the faults a step causes on purpose, so that the check at the end of the section counts only the others.
function forgive(desk, pattern) {
  desk.watch.faults = desk.watch.faults.filter((fault) => !pattern.test(fault));
}

function listen(server, port, host, more) {
  return new Promise((ready, failed) => {
    server.on("error", failed);
    server.listen(port, host, () => ready({ port: server.address().port, ...more }));
  });
}

// slowSource serves 1 MiB per second and notes how far each request got.
function slowSource(port) {
  const visits = [];
  const server = http.createServer((req, res) => {
    const total = req.url.startsWith("/small") ? 1000 : BIG;
    const visit = { path: req.url, sent: 0, open: true };
    visits.push(visit);
    res.writeHead(200, { "Content-Type": "application/octet-stream", "Content-Length": total });
    const timer = setInterval(() => {
      const size = Math.min(MIB / 8, total - visit.sent);
      visit.sent += size;
      if (size) return res.write(Buffer.alloc(size, "a"));
      clearInterval(timer);
      res.end();
    }, 125);
    res.on("close", () => {
      clearInterval(timer);
      visit.open = false;
    });
  });
  const close = () => {
    server.close();
    server.closeAllConnections();
  };
  return listen(server, port, "0.0.0.0", { visits, close });
}

// openWire is a proxy whose connections can be cut, which also ends the streams that are already open.
function openWire() {
  const sockets = new Set();
  let whole = true;
  const keep = (socket) => {
    sockets.add(socket);
    socket.on("error", () => {});
    socket.on("close", () => sockets.delete(socket));
  };
  const cut = () => {
    whole = false;
    for (const socket of sockets) socket.destroy();
  };
  const mend = () => {
    whole = true;
  };
  const server = http.createServer((req, res) => res.writeHead(501).end());
  server.on("connection", (socket) => {
    keep(socket);
    if (!whole) socket.destroy();
  });
  server.on("connect", (req, socket, head) => {
    const { hostname, port } = new URL(`http://${req.url}`);
    const far = net.connect(Number(port), hostname, () => {
      socket.write("HTTP/1.1 200 OK\r\n\r\n");
      far.write(head);
      far.pipe(socket).pipe(far);
    });
    keep(far);
    far.on("close", () => socket.destroy());
    socket.on("close", () => far.destroy());
  });
  const close = () => {
    cut();
    server.close();
  };
  return listen(server, 0, "127.0.0.1", { cut, mend, close });
}

// stubborn checks when a dialog may be dismissed: with typed text, untouched, and while it saves.
async function stubborn(desk, name, { open, title, field, submit, sends, text, done }) {
  const beside = () => desk.page.mouse.click(8, 450);
  const typed = async () => {
    await open();
    const box = await desk.dialog(title);
    await field(box).fill(text);
    return box;
  };
  await step(desk, `${name}: a click beside the dialog keeps the typed text, Escape and Cancel close it`, async () => {
    const box = await typed();
    await beside();
    await sleep(1000);
    ok(await box.isVisible(), "a click beside the dialog closed it");
    ok((await field(box).inputValue()) === text, "the typed text is gone");
    await desk.page.keyboard.press("Escape");
    await gone(box, 5, "the dialog after Escape");
    await typed();
    await desk.click("button", "common:cancel", { within: box });
    await gone(box, 5, "the dialog after Cancel");
  });
  await step(desk, `${name}: a click beside the untouched dialog closes it`, async () => {
    await open();
    const box = await desk.dialog(title);
    await sleep(500);
    await beside();
    await gone(box, 5, "the untouched dialog after a click beside it");
  });
  return step(desk, `${name}: a running save cannot be dismissed`, async () => {
    let release;
    const held = new Promise((go) => {
      release = go;
    });
    const hold = async (route) => {
      if (route.request().method() !== "GET") await held;
      await route.continue().catch(() => {});
    };
    await desk.page.route(sends, hold);
    try {
      const box = await typed();
      await desk.click("button", submit, { within: box });
      await until(() => desk.find("button", "common:cancel", { within: box }).isDisabled(), 5, "Cancel being switched off during the save", 100);
      await desk.page.keyboard.press("Escape");
      await beside();
      await sleep(1000);
      ok(await box.isVisible(), "the dialog closed during the save");
      release();
      await done(box);
    } finally {
      release();
      await desk.page.unroute(sends, hold);
    }
  });
}

async function carefulLuckPerms(desk) {
  const vip = () => desk.find("button", { key: "servers:luckperms_remove_group", vars: { group: "vip" } });
  const reverts = () => desk.page.getByRole("button", { name: desk.words.exact("servers:luckperms_revert") }).filter({ visible: true }).count();
  const lookUp = async (player) => {
    await desk.field("servers:luckperms_player_lookup").fill(player);
    await desk.field("servers:luckperms_player_lookup").press("Enter");
  };
  const open = async () => {
    await desk.go("/servers/alpha/luckperms", "servers:luckperms_select_player_prompt");
    await lookUp("LabAnna");
    await desk.page.locator("#lp-group-name").waitFor({ timeout: 30000 });
  };
  const addVip = async () => {
    await desk.page.fill("#lp-group-name", "vip");
    await desk.click("button", "servers:luckperms_add_group_btn");
  };
  await section("LuckPerms", async () => {
    await need(desk, "a group is added to a player who is offline, and the change offers a revert", async () => {
      await command(desk, "alpha", "lp creategroup vip");
      await open();
      ok(!(await vip().isVisible()), "the player has the group vip already");
      await addVip();
      await vip().waitFor({ timeout: 30000 });
      await until(async () => (await reverts()) === 1, 10, "one change offering a revert");
    });
    await step(desk, "a group the player already has is reported as unchanged and offers no revert", async () => {
      await addVip();
      await desk.page.getByText(desk.words.part("servers:luckperms_unchanged")).filter({ visible: true }).first().waitFor({ timeout: 30000 });
      ok((await reverts()) === 1, `${await reverts()} changes offer a revert instead of one`);
    });
    await step(desk, "the revert takes the group away again", async () => {
      await desk.click("button", "servers:luckperms_revert");
      await desk.see("servers:luckperms_revert_success", { secs: 30 });
      await gone(vip(), 15, "the group vip");
      ok((await reverts()) === 0, "the reverted change still offers a revert");
      await open();
      ok(!(await vip().isVisible()), "the group vip is back after a reload");
    });
    await step(desk, "a player LuckPerms does not know gets a message of its own and nothing to change", async () => {
      await lookUp("NobodyHere");
      await desk.see("errors:luckperms_player_unknown", { secs: 30 });
      ok(!(await desk.text("servers:luckperms_permissions_title").isVisible()), "permissions can be set for an unknown player");
      ok((await reverts()) === 0, "a refused change offers a revert");
    });
  });
}

async function carefulText(browser, desk) {
  const anna = await Desk.open(browser, { tag: "anna", jar: "anna" });
  await section("text files", async () => {
    await step(desk, "one changed word is the only difference in a file with a BOM and CRLF line ends", async () => {
      const before = "\ufefffirst line\r\nsecond line\r\nthird line\r\n";
      await put(desk, "alpha", "windows.txt", before);
      await openFiles(desk, "alpha");
      const box = await openFile(desk, "windows.txt");
      await box.locator(".cm-content").click();
      for (const key of ["Control+Home", "ArrowDown", "Control+Shift+ArrowRight"]) await desk.page.keyboard.press(key);
      await desk.page.keyboard.type("changed");
      await desk.click("button", "files:save", { within: box });
      await desk.see({ key: "files:saved", vars: { path: "windows.txt" } });
      const { data } = await desk.download(() => desk.click("button", { key: "files:download_item", vars: { name: "windows.txt" } }));
      ok(data.equals(Buffer.from(before.replace("second", "changed"))), `the file now holds ${JSON.stringify(data.toString("utf8").slice(0, 200))}`);
    });
    await step(anna, "typing has no effect in a file that may only be read", async () => {
      const { json } = await desk.api("GET", "/api/v1/servers/login/files?path=");
      const file = json.entries.find((entry) => !entry.is_dir && entry.size > 0 && entry.size < 100000 && /\.(properties|ya?ml|toml|txt|conf|json)$/.test(entry.name))?.name;
      ok(file, "the login server has no text file at the top");
      const stored = await desk.stored("login", file);
      await anna.go("/servers/login/files", "files:login_owner_only");
      const box = await openFile(anna, file);
      const editor = box.locator(".cm-content");
      const shown = await editor.innerText();
      ok(shown.trim(), "the editor shows no text");
      await editor.click();
      await anna.page.keyboard.type("no effect");
      await sleep(1000);
      ok((await editor.innerText()) === shown, `the text of ${file} changed`);
      ok(!(await anna.find("button", "files:save", { within: box }).isVisible()), "the dialog offers to save");
      await anna.click("button", "common:cancel", { within: box });
      await gone(box, 10, "the dialog after Cancel");
      ok((await desk.stored("login", file)) === stored, `the stored ${file} changed`);
    });
  });
  await anna.close();
}

async function carefulDownloads(desk) {
  const source = await slowSource(Number(new URL(SOURCE_URL).port));
  const bar = (target) => desk.find("progressbar", { key: "files:op_progress_label", vars: { path: target } });
  const percent = async (target) => Number(await bar(target).getAttribute("aria-valuenow"));
  const start = async (file, target) => {
    await openFiles(desk, "alpha");
    await desk.click("button", "files:from_url");
    const box = await desk.dialog("files:from_url");
    await desk.field("files:url_label", box).fill(`${SOURCE_URL}/${file}`);
    await desk.field("files:target_path", box).fill(target);
    await desk.click("button", "files:from_url_start", { within: box });
  };
  await section("downloads from an address", async () => {
    await step(desk, "the progress moves, cancelling ends the download, and its row can be closed", async () => {
      await start("cancelled.bin", "cancelled.bin");
      const first = await until(() => percent("cancelled.bin"), 30, "the progress leaving 0");
      await until(async () => (await percent("cancelled.bin")) > first, 30, `the progress passing ${first} percent`);
      await desk.click("button", "files:op_cancel");
      await desk.see("errors:download_cancelled", { secs: 30 });
      const visit = source.visits.find((one) => one.path === "/cancelled.bin");
      await until(() => !visit.open, 10, "the platform leaving the source");
      ok(visit.sent < BIG, "the platform fetched the whole file in spite of the cancellation");
      ok((await sizeOf(desk, "alpha", "cancelled.bin")) === null, "a part of the cancelled file stays on the server");
      await desk.click("button", { key: "files:op_dismiss", vars: { path: "cancelled.bin" } });
      await gone(desk.text("errors:download_cancelled"), 10, "the closed row");
    });
    await step(desk, "an existing name is reported as a conflict and the file stays as it was", async () => {
      await put(desk, "alpha", "taken.txt", "keep me");
      await start("small.bin", "taken.txt");
      const box = await desk.dialog({ key: "files:task_conflicts_title", vars: {} });
      await desk.see("files:task_conflicts_body", { within: box });
      await desk.click("button", "common:cancel", { within: box });
      await gone(box, 10, "the conflict dialog after Cancel");
      ok((await desk.stored("alpha", "taken.txt")) === "keep me", "the existing file was overwritten");
    });
    await step(desk, "a running download is back after a reload and still arrives whole", async () => {
      await start("reload.bin", "reload.bin");
      await until(() => percent("reload.bin"), 30, "the progress leaving 0");
      await desk.page.reload({ waitUntil: "domcontentloaded" });
      await bar("reload.bin").waitFor({ timeout: 15000 });
      await until(async () => (await sizeOf(desk, "alpha", "reload.bin")) === BIG, 180, "reload.bin arriving whole", 2000);
    });
  });
  source.close();
}

async function carefulUnsaved(desk) {
  const settings = "/servers/spare/settings";
  const name = () => desk.page.locator("#es-display");
  const back = () => desk.page.evaluate(() => history.back());
  // answer wants the question to name this loss and no other.
  const answer = async (loss, button) => {
    const within = await desk.dialog("common:leave_title");
    for (const kind of ["changes", "upload", "restore"]) {
      const shown = await desk.text(`common:leave_loses_${kind}`, { within }).isVisible();
      ok(shown === (kind === loss), `the question ${shown ? "mentions" : "does not mention"} the loss of ${kind}`);
    }
    await desk.confirm("common:leave_title", button);
  };
  const stay = async (at, loss) => {
    await answer(loss, "common:unsaved_stay");
    ok(desk.here() === at, `the panel left for ${desk.here()}`);
  };
  const edit = async () => {
    await desk.go("/servers");
    await desk.page.locator('a[href="/servers/spare"]').filter({ visible: true }).first().click();
    await desk.arrive("/servers/spare");
    await desk.click("link", "servers:tab_settings");
    await name().click();
    const saved = await name().inputValue();
    await name().fill("Not saved");
    await desk.see("servers:settings_unsaved");
    return saved;
  };
  const upload = async (file) => {
    await openFiles(desk, "alpha");
    const wire = await desk.context.newCDPSession(desk.page);
    const speed = (uploadThroughput) => wire.send("Network.emulateNetworkConditions", { offline: false, latency: 0, downloadThroughput: -1, uploadThroughput });
    await wire.send("Network.enable");
    await speed(MIB);
    await desk.page.locator("input[type=file][multiple]").first().setInputFiles({ name: file, mimeType: "application/octet-stream", buffer: Buffer.alloc(24 * MIB, "b") });
    await desk.see("files:upload_sending", { secs: 30 });
    return {
      faster: () => speed(-1),
      end: async () => {
        await speed(-1);
        await wire.detach();
      },
    };
  };
  await section("leaving with something unfinished", async () => {
    await step(desk, "the browser's back button asks every time, and staying keeps the typed name", async () => {
      await edit();
      for (const turn of ["first", "second"]) {
        await back();
        await stay(settings, "changes");
        ok((await name().inputValue()) === "Not saved", `the typed name is gone after the ${turn} question`);
      }
    });
    await step(desk, "choosing to leave follows a menu entry and the back button, and nothing is saved", async () => {
      const saved = await edit();
      await desk.click("link", "servers:tab_players");
      await answer("changes", "common:unsaved_leave");
      await desk.arrive("/servers/spare/players");
      await edit();
      await back();
      await answer("changes", "common:unsaved_leave");
      await desk.arrive("/servers/spare");
      await desk.click("link", "servers:tab_settings");
      await name().waitFor();
      ok((await name().inputValue()) === saved, `the settings show ${await name().inputValue()} instead of ${saved}`);
    });
    await step(desk, "leaving during an upload asks first, and staying lets the upload finish", async () => {
      const wire = await upload("slow.bin");
      try {
        await desk.click("link", "servers:tab_players");
        await stay("/servers/alpha/files", "upload");
        await wire.faster();
        await until(async () => (await sizeOf(desk, "alpha", "slow.bin")) === 24 * MIB, 120, "slow.bin arriving whole", 2000);
        await desk.see("files:upload_done", { secs: 30 });
        await desk.click("link", "servers:tab_players");
        await desk.arrive("/servers/alpha/players", 5);
      } finally {
        await wire.end();
      }
    });
    await step(desk, "leaving in spite of the question ends the upload", async () => {
      const wire = await upload("dropped.bin");
      try {
        await desk.click("link", "servers:tab_players");
        await answer("upload", "common:unsaved_leave");
        await desk.arrive("/servers/alpha/players");
        await wire.faster();
        await sleep(10000);
        ok((await sizeOf(desk, "alpha", "dropped.bin")) === null, "the abandoned file is on the server");
      } finally {
        await wire.end();
      }
    });
  });
}

async function carefulSettings(browser, desk) {
  const second = await Desk.open(browser, { tag: "second-tab", jar: "main" });
  const name = (one) => one.page.locator("#es-display");
  const chip = (one, tag) => one.find("button", { key: "servers:edit_server_tag_remove", vars: { tag } });
  const open = async (one) => {
    await one.go("/servers/spare/settings");
    await name(one).waitFor({ timeout: 30000 });
  };
  const addTag = async (one, tag) => {
    await one.page.fill("#es-tags", tag);
    await one.page.press("#es-tags", "Enter");
    await chip(one, tag).waitFor({ timeout: 5000 });
  };
  await section("server settings in two tabs", async () => {
    await step(second, "tags saved in another tab arrive, and the name being typed stays", async () => {
      await open(desk);
      await open(second);
      await addTag(desk, "from-first");
      await saveSettings(desk);
      await name(second).fill("Typed in the second tab");
      await chip(second, "from-first").waitFor({ timeout: 40000 }).catch(() => {
        throw new Error("the tag from the other tab does not arrive within 40 s");
      });
      ok((await name(second).inputValue()) === "Typed in the second tab", `the name field shows ${await name(second).inputValue()}`);
    });
    await step(second, "tags edited in both tabs: the second save is refused and its edit stays visible", async () => {
      await open(desk);
      await open(second);
      await addTag(second, "from-second");
      await addTag(desk, "also-first");
      await saveSettings(desk);
      await second.click("button", "servers:edit_server_submit");
      await second.see("servers:settings_conflict");
      await sleep(16000);
      ok(await chip(second, "from-second").isVisible(), "the refused tag is gone from the form");
      const { tags } = await desk.status("spare");
      ok(tags.includes("also-first") && !tags.includes("from-second"), `the API reports the tags ${tags.join(", ")}`);
    });
    await step(desk, "a refused name does not hold back the tags saved with it, and it can be corrected", async () => {
      const { displayName: before } = await desk.status("spare");
      await open(desk);
      await addTag(desk, "kept-tag");
      await name(desk).fill("Bad\u200bname");
      await desk.click("button", "servers:edit_server_submit");
      await desk.see({ key: "servers:settings_partial_tags", vars: { reason: desk.words.forms("errors:bad_display_name")[0] } });
      await until(async () => (await desk.status("spare")).tags?.includes("kept-tag"), 10, "the API reporting the new tag", 1000);
      const { displayName: now } = await desk.status("spare");
      ok(now === before, `the API reports the name ${now}`);
      ok((await name(desk).inputValue()) === "Bad\u200bname", "the refused name is gone from its field");
      await name(desk).fill("Careful Spare");
      await saveSettings(desk);
      await until(async () => (await desk.status("spare")).displayName === "Careful Spare", 10, "the API reporting the corrected name", 1000);
      ok((await desk.status("spare")).tags?.includes("kept-tag"), "saving the corrected name removed the tag");
    });
  });
  await second.close();
}

async function carefulSession(browser, desk) {
  const writer = await Desk.open(browser, { tag: "writer", userAgent: FIREFOX });
  const editor = writer.page;
  const typed = " typed before the session ended";
  await section("session ended from another device", async () => {
    await need(writer, "a second device opens a file and types", async () => {
      await put(desk, "alpha", "notes.txt", "note");
      await signIn(writer, { from: "/servers/alpha/files" });
      await openFiles(writer, "alpha");
      await typeAtEnd(writer, await openFile(writer, "notes.txt"), typed);
    });
    await need(writer, "ending its session under Sessions brings up the notice above the editor", async () => {
      await desk.go("/account", "account:session_this_device");
      await desk.click("button", /Firefox/, { loose: true });
      await desk.see("account:session_signed_out_device");
      await writer.see("auth:session_ended_title", { secs: 60 });
      await writer.see("auth:session_ended_unsaved");
    });
    await step(writer, "after signing in again in a new tab the notice closes by itself and the text can be saved", async () => {
      const [tab] = await Promise.all([writer.context.waitForEvent("page"), writer.click("link", "auth:session_ended_sign_in")]);
      writer.use(tab);
      await writer.see(LOGIN, { secs: 30 });
      await writer.click("button", "auth:password_login_toggle");
      await tab.fill("#pw-account", "owner");
      await tab.fill("#pw-secret", PASSWORD);
      await writer.click("button", "auth:password_login_submit");
      await writer.arrive("/");
      await tab.close();
      writer.use(editor);
      await editor.bringToFront();
      await gone(writer.text("auth:session_ended_title"), 30, "the notice after signing in again");
      ok((await editor.locator(".cm-content").innerText()).includes(typed), "the typed text is gone");
      await writer.click("button", "files:save");
      await writer.see({ key: "files:saved", vars: { path: "notes.txt" } });
      ok((await desk.stored("alpha", "notes.txt")) === `note${typed}`, `the file holds ${await desk.stored("alpha", "notes.txt")}`);
    });
  });
  await writer.close();
}

async function carefulSchedules(browser, desk) {
  const url = "/servers/spare/schedules";
  const second = await Desk.open(browser, { tag: "second-tab", jar: "main" });
  const label = (one, box) => one.field("schedules:field_label", box);
  const stored = async () => (await desk.api("GET", `/api/v1${url}`)).json.schedules.map((one) => one.label).join();
  const edit = async (one) => {
    await one.go(url, "schedules:notes_title");
    await one.click("button", "schedules:edit");
    return one.dialog("schedules:edit_title");
  };
  const save = (one, box) => one.click("button", "schedules:save", { within: box });
  // collide saves the same schedule in both tabs and returns the dialog of the second.
  const collide = async (first, mine) => {
    const box = await edit(desk);
    const other = await edit(second);
    await label(desk, box).fill(first);
    await save(desk, box);
    await gone(box, 30, "the dialog of the first tab after saving");
    await label(second, other).fill(mine);
    await save(second, other);
    await second.see("schedules:conflict_title", { within: other });
    await second.see("schedules:conflict_body", { within: other });
    ok((await stored()) === first, `the second save changed the schedule to ${await stored()} without asking`);
    return other;
  };
  await section("schedules in two tabs", async () => {
    const made = await stubborn(desk, "new schedule", {
      open: async () => {
        await desk.go(url, "schedules:notes_title");
        await desk.click("button", "schedules:new_task");
      },
      title: "schedules:create_title",
      field: (box) => label(desk, box),
      submit: "schedules:create",
      sends: /\/api\/v1\/servers\/spare\/schedules$/,
      text: "Two tabs",
      done: () => desk.see({ key: "schedules:created", vars: { name: "Two tabs" } }, { secs: 30 }),
    });
    ok(made, "there is no schedule to go on with");
    await step(second, "a schedule changed in another tab can be loaded again and then saved", async () => {
      const box = await collide("First tab", "Second tab");
      await second.click("button", "files:conflict_reload", { within: box });
      await until(async () => (await label(second, box).inputValue()) === "First tab", 10, "the dialog showing the name from the first tab");
      ok(!(await second.text("schedules:conflict_title", { within: box }).isVisible()), "the conflict is still shown after loading the newest content");
      await label(second, box).fill("Second tab");
      await save(second, box);
      await gone(box, 30, "the dialog after saving");
      ok((await stored()) === "Second tab", `the API reports ${await stored()}`);
    });
    await step(second, "a schedule changed in another tab can be overwritten", async () => {
      const box = await collide("First again", "Overwritten");
      await second.click("button", "files:conflict_overwrite", { within: box });
      await gone(box, 30, "the dialog after overwriting");
      ok((await stored()) === "Overwritten", `the API reports ${await stored()}`);
    });
    await step(second, "saving a schedule deleted in another tab is refused with a readable reason", async () => {
      const vars = { name: await stored() };
      const box = await edit(second);
      await desk.go(url, "schedules:notes_title");
      await desk.click("button", "schedules:delete");
      await desk.confirm({ key: "schedules:delete_title", vars }, "schedules:delete_confirm");
      await desk.see({ key: "schedules:deleted", vars });
      await label(second, box).fill("Too late");
      await save(second, box);
      const fresh = await second.dialog("schedules:create_title");
      await second.see("schedules:conflict_gone", { within: fresh });
      ok((await label(second, fresh).inputValue()) === "Too late", "the typed name is gone");
      ok((await stored()) === "", `the deleted schedule is back as ${await stored()}`);
    });
  });
  await second.close();
}

async function carefulBackups(desk) {
  const restore = desk.find("button", ["backups:restore_btn_short", "backups:restore_btn"]);
  const end = desk.find("button", "backups:end_downloads");
  // overhang runs in the page and tells how far the button reaches beyond its card or the window.
  const overhang = (button, title) => {
    let card = button.parentElement;
    while (!new RegExp(title).test(card.innerText)) card = card.parentElement;
    const { left, right } = button.getBoundingClientRect();
    const edge = card.getBoundingClientRect();
    return Math.round(Math.max(edge.left - left, right - Math.min(edge.right, innerWidth)));
  };
  await section("restore and downloads of the backup page", async () => {
    await step(desk, "a restore says that it started, and its button comes back when it is over", async () => {
      await put(desk, "spare", "marker.txt", "changed after the backup");
      await desk.go("/servers/spare/backups");
      await restore.click({ timeout: 30000 });
      const box = await desk.dialog("backups:restore_btn");
      await box.getByRole("checkbox").uncheck();
      await desk.click("button", "backups:restore_confirm_yes_unsafe", { within: box });
      await desk.see("backups:restore_started_short", { secs: 60 });
      ok(!(await restore.isVisible()), "the backup offers a second restore during the first");
      await restore.waitFor({ timeout: 300000 });
      await until(async () => (await desk.stored("spare", "marker.txt")) === "in the backup", 60, "marker.txt holding the text from the backup", 3000);
    });
    await step(desk, "a running archive download is ended from the job history, whose button fits at 375 px", async () => {
      // Started without a browser that collects it, the archive stays on offer.
      const { status, text } = await desk.api("POST", "/api/v1/servers/alpha/files/download?path=logs&dir=true");
      ok(status < 300, `starting the download answers ${status} ${text}`);
      await desk.go("/servers/alpha/backups");
      await end.waitFor({ timeout: 90000 });
      await desk.page.setViewportSize({ width: PHONE, height: 812 });
      await sleep(500);
      const beyond = await end.evaluate(overhang, desk.words.part("backups:jobs_title").source);
      ok(beyond <= 0, `at ${PHONE} px the button reaches ${beyond} px beyond its card`);
      await end.click();
      await desk.confirm("backups:end_downloads_title", "backups:end_downloads");
      await desk.see("backups:downloads_ended", { secs: 30 });
      await gone(end, 60, "the button of the ended download");
    });
    await desk.page.setViewportSize({ width: WIDE, height: 900 });
  });
}

async function carefulImage(desk) {
  const tag = desk.page.locator("#edit-server-image-tag");
  const tick = desk.page.getByRole("checkbox", { name: desk.words.exact("servers:edit_server_image_confirm") });
  await section("image with a wildcard", async () => {
    await step(desk, "saving waits for a complete tag and the confirmation, and then changes the image", async () => {
      await desk.go("/servers/imaged/settings");
      await desk.choose(desk.page.locator("#edit-server-image"), /registry\.k8s\.io\/pause:\*/);
      ok((await tag.inputValue()) === "", `the tag field already holds ${await tag.inputValue()}`);
      const save = desk.find("button", "servers:edit_server_submit");
      for (const [text, ticked, ready] of [["", true, false], [".9", true, false], ["3.10", false, false], ["3.10", true, true]]) {
        await tag.fill(text);
        await tick.setChecked(ticked);
        await sleep(300);
        ok((await save.isEnabled()) === ready, `with the tag "${text}" and the confirmation ${ticked ? "ticked" : "not ticked"} saving is ${ready ? "not possible" : "possible"}`);
      }
      await save.click();
      await until(async () => /^registry\.k8s\.io\/pause:3\.10(?:@|$)/.test((await desk.status("imaged")).image), 30, "the API reporting the image with the tag 3.10");
    });
  });
}

async function carefulQuota(browser, desk) {
  const page = `/admin/users/${KIM}`;
  const fields = ["servers", "memory", "cpu", "storage"];
  const second = await Desk.open(browser, { tag: "second-tab", jar: "main" });
  const enter = async (one, values) => {
    await one.click("radio", "admin:user_quota_mode_custom");
    for (const [i, field] of fields.entries()) await one.page.fill(`#user-quota-${field}`, values[i]);
    await one.click("button", "admin:user_quota_save");
  };
  await section("quota in two tabs", async () => {
    await step(second, "caps saved second are refused as a conflict, stay in their fields and can be saved again", async () => {
      await desk.go(page, "admin:users_quotas");
      await second.go(page, "admin:users_quotas");
      await second.find("radio", "admin:user_quota_mode_custom").waitFor();
      await enter(desk, ["2", "4", "2", "20"]);
      await desk.see("admin:user_quota_saved");
      const mine = ["3", "6", "3", "30"];
      await enter(second, mine);
      await second.see("common:settings_rebased");
      await sleep(5000);
      const kept = await Promise.all(fields.map((field) => second.page.inputValue(`#user-quota-${field}`)));
      ok(kept.join() === mine.join(), `the fields show ${kept.join(", ")} instead of ${mine.join(", ")}`);
      const stored = async () => (await desk.api("GET", `/api/v1/users/${KIM}/quotas`)).json.max_servers;
      ok((await stored()) === 2, `the API reports ${await stored()} servers instead of 2`);
      await second.click("button", "admin:user_quota_save");
      await second.see("admin:user_quota_saved");
      ok((await stored()) === 3, `after saving again the API reports ${await stored()} servers instead of 3`);
    });
  });
  await second.close();
}

async function carefulNodes(desk) {
  const steps = desk.page.locator("section[aria-labelledby=cluster-join-title]");
  // inView runs in the page and tells whether the element lies within the visible part of the scrolled area.
  const inView = (el) => {
    const { top, bottom } = el.getBoundingClientRect();
    const area = el.closest("main").getBoundingClientRect();
    return top >= area.top - 1 && bottom <= area.bottom + 1;
  };
  const title = steps.locator("#cluster-join-title");
  await section("adding a node", async () => {
    await step(desk, "the button leads to the join steps, and the next Tab reaches a control in them", async () => {
      await desk.go("/admin/platform?tab=nodes");
      await steps.waitFor({ timeout: 30000 });
      // The window shrinks until the steps lie below its edge.
      for (const height of [600, 500, 400]) {
        await desk.page.setViewportSize({ width: WIDE, height });
        await sleep(500);
        if (!(await title.evaluate(inView))) break;
      }
      ok(!(await title.evaluate(inView)), "the join steps are in view before the button is used");
      await desk.click("button", "servers:nodes_add_worker");
      let last = null;
      await until(async () => {
        const past = last;
        last = await desk.page.locator("main").evaluate((box) => box.scrollTop);
        return last === past;
      }, 15, "the page coming to rest", 700);
      ok(await title.evaluate(inView), "the title of the join steps is out of view");
      ok(await steps.locator("li").first().evaluate(inView), "the first join step is out of view");
      await desk.page.keyboard.press("Tab");
      const missed = await steps.evaluate((box) => {
        const at = document.activeElement;
        return at !== box && box.contains(at) ? "" : `<${at.tagName.toLowerCase()}> ${at.innerText?.slice(0, 60)}`;
      });
      ok(!missed, `Tab lands on ${missed}`);
    });
    await desk.page.setViewportSize({ width: WIDE, height: 900 });
  });
}

// gapBelow runs in the page and measures from the last visible thing to the lower edge of the area scrolled to its end.
function gapBelow() {
  const main = document.querySelector("main");
  main.scrollTop = main.scrollHeight;
  const floor = main.getBoundingClientRect().top + main.clientTop + main.clientHeight;
  const clear = /^transparent$|, 0\)$|\/ 0\)$/;
  let bottom = -Infinity;
  let last = "nothing";
  for (const el of main.querySelectorAll("*")) {
    const box = el.getBoundingClientRect();
    if (box.width < 2 || box.height < 2 || !el.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true })) continue;
    const style = getComputedStyle(el);
    const written = [...el.childNodes].some((node) => node.nodeType === Node.TEXT_NODE && node.data.trim());
    const drawn = !clear.test(style.backgroundColor) || style.backgroundImage !== "none" || parseFloat(style.borderBottomWidth) > 0;
    if (!written && !drawn && !el.matches("img, svg, input, textarea, canvas")) continue;
    let end = box.bottom;
    for (let up = el.parentElement; up !== main; up = up.parentElement) {
      if (getComputedStyle(up).overflowY !== "visible") end = Math.min(end, up.getBoundingClientRect().bottom);
    }
    if (end <= bottom) continue;
    bottom = end;
    last = `<${el.tagName.toLowerCase()}> ${(el.innerText ?? "").replace(/\s+/g, " ").slice(0, 60)}`;
  }
  return { gap: Math.round(floor - bottom), last };
}

async function carefulBottom(desk) {
  const pages = [
    ["/account", "account:title"],
    ["/servers/spare/settings", "servers:settings_section_general"],
    ["/servers/spare/backups", "backups:backup_now"],
    ["/servers/spare/files", "files:new_file"],
    ["/admin/platform", "admin:platform_title"],
    ["/admin/updates", "admin:updates_title"],
    [`/admin/users/${KIM}`, "admin:users_danger_zone"],
  ];
  const main = desk.page.locator("main");
  // The window shrinks until the page has something to scroll.
  const scrolls = async (width) => {
    for (const height of [600, 420, 320]) {
      await desk.page.setViewportSize({ width, height });
      await sleep(500);
      if (await main.evaluate((box) => box.scrollHeight > box.clientHeight + 1)) return true;
    }
    return false;
  };
  await section("page bottom", async () => {
    for (const [to, see] of pages) {
      await step(desk, `${to.replace(KIM, "{id}")} ends 24 px below its last element at ${WIDE} and ${PHONE} px`, async () => {
        const found = [];
        for (const width of [WIDE, PHONE]) {
          await desk.page.setViewportSize({ width, height: 900 });
          const { problems } = await look(desk, { path: to, see });
          found.push(...problems.map((problem) => `at ${width} px: ${problem}`));
          if (!(await scrolls(width))) {
            found.push(`at ${width} px the page does not scroll in a window 320 px high`);
            continue;
          }
          const { gap, last } = await desk.page.evaluate(gapBelow);
          if (Math.abs(gap - 24) > 1) found.push(`at ${width} px the gap is ${gap} px below ${last}`);
        }
        ok(!found.length, found.join("; "));
      });
    }
    await step(desk, `an alert with a long address stays inside a window of ${PHONE} px`, async () => {
      const source = "**/api/v1/platform/host";
      const page = "operations/troubleshooting#server-stuck-starting";
      const hint = `see https://docs.felismc.com/en/${page}`;
      const alert = { key: "system-server/login", severity: "critical", summary: "lab alert", summary_en: "lab alert", hint, firstSeen: new Date().toISOString() };
      await desk.page.route(source, async (route) => {
        const response = await route.fetch();
        await route.fulfill({ response, json: { ...(await response.json()), alerts: [alert] } });
      });
      try {
        await desk.page.setViewportSize({ width: PHONE, height: 900 });
        const { problems } = await look(desk, { path: "/admin/updates", see: "admin:updates_title" });
        await desk.page.getByText(`https://docs.felismc.com/${page}`).waitFor({ timeout: 15000 });
        ok(!problems.length, problems.join("; "));
      } finally {
        await desk.page.unroute(source);
      }
    });
    await desk.page.setViewportSize({ width: WIDE, height: 900 });
  });
}

async function carefulDeleted(browser, desk) {
  const page = `/admin/users/${KIM}`;
  const other = await Desk.open(browser, { tag: "second-tab", jar: "main" });
  const left = await Desk.open(browser, { tag: "left-open", jar: "main" });
  const cards = ["users_edit_profile", "users_linked_accounts", "users_quotas", "users_sessions", "users_danger_zone"];
  const buttons = ["assign_title", "users_setup_link_action"];
  const offered = async () => {
    const found = [];
    for (const key of cards) {
      const title = other.page.locator("main").getByText(other.words.start(`admin:${key}`)).filter({ visible: true }).first();
      if (await title.isVisible()) found.push(key);
    }
    for (const key of buttons) if (await other.find("button", `admin:${key}`).isVisible()) found.push(key);
    return found;
  };
  await section("a user deleted in another tab", async () => {
    await need(desk, "Owner deletes a user whose page is open in two more tabs", async () => {
      await left.go(page, "admin:users_danger_zone");
      await other.go(page, "admin:users_danger_zone");
      await until(async () => (await offered()).length === cards.length + buttons.length, 15, "the page of the user showing every card and button");
      await desk.go(page);
      await desk.click("button", "admin:users_danger_delete_btn");
      await desk.confirm("admin:users_danger_delete_dlg_title", "admin:users_danger_delete_yes");
      await desk.arrive("/admin/users");
    });
    await step(other, "after a reload the page shows the name, the badge and the time, and nothing to change", async () => {
      await other.page.reload({ waitUntil: "domcontentloaded" });
      await other.see("admin:users_deleted_note", { secs: 30 });
      const note = await other.text("admin:users_deleted_note").innerText();
      ok(/20\d\d/.test(note), `the note names no date: ${note}`);
      await other.see(/^kim$/);
      await other.see("admin:users_status_deleted");
      const found = await offered();
      ok(!found.length, `the page still shows ${found.join(", ")}`);
    });
    await step(left, "a button in a tab from before the deletion answers with a readable error", async () => {
      await left.click("button", "admin:users_danger_disable_btn");
      const box = await left.dialog("admin:users_danger_disable_dlg_title");
      await left.click("button", "admin:users_danger_disable_btn", { within: box });
      await left.see("errors:not_found", { within: box });
    });
  });
  await other.close();
  await left.close();
}

async function carefulAccount(browser) {
  const nora = await Desk.open(browser, { tag: "nora", jar: "nora" });
  const device = await Desk.open(browser, { tag: "nora-firefox", userAgent: FIREFOX });
  const revoke = nora.find("button", { key: "account:api_token_revoke_aria", vars: { name: "careful-key" } });
  let token = "";
  await section("API key and authenticator", async () => {
    const made = await stubborn(nora, "new API key", {
      open: async () => {
        await nora.go("/account", "account:api_tokens_title");
        await nora.click("button", "account:api_token_create");
      },
      title: "account:api_token_create_title",
      field: (box) => box.locator("#api-token-name"),
      submit: "account:api_token_create_submit",
      sends: /\/api\/v1\/account\/api-tokens$/,
      text: "careful-key",
      done: async () => {
        const box = await nora.dialog("account:api_token_created_title");
        token = (await box.locator("code").first().innerText()).trim();
        await nora.click("button", "account:api_token_saved", { within: box });
        await revoke.waitFor();
      },
    });
    ok(made, "there is no API key to go on with");
    await step(nora, "a new authenticator takes the other device and the API key off the page without a reload", async () => {
      const robot = await request.newContext({ ignoreHTTPSErrors: true, extraHTTPHeaders: { Authorization: `Bearer ${token}` } });
      const answers = async () => `${(await device.api("GET", "/api/v1/me")).status} and ${(await robot.get(`${BASE}/api/v1/me`)).status()}`;
      const firefox = nora.find("button", /Firefox/, { loose: true });
      await signIn(device, { kind: "totp", account: "nora", secret: await freshCode(secretOf("nora")) });
      ok((await answers()) === "200 and 200", `the device and the key answer ${await answers()}`);
      await nora.go("/account", "account:session_this_device");
      await firefox.waitFor();
      await revoke.waitFor();
      await nora.click("button", "account:totp_replace_btn");
      await nora.page.fill("#totp-enroll-code", totp(await shownSecret(nora)));
      await nora.click("button", "auth:setup_totp_verify");
      await nora.see("account:totp_replaced");
      await gone(firefox, 15, "the other device");
      await gone(revoke, 15, "the API key");
      await nora.see("account:api_tokens_empty");
      await nora.see("account:session_this_device");
      ok((await answers()) === "401 and 401", `the device and the key answer ${await answers()}`);
      await robot.dispose();
    });
  });
  await device.close();
  await nora.close();
}

async function carefulMigration(browser) {
  const mira = await Desk.open(browser, { tag: "mira", jar: "mira" });
  const secret = secretOf("mira");
  await section("account migration", async () => {
    await need(mira, "a wrong authenticator code is refused with a reason, the right one opens the next step", async () => {
      await mira.go("/account", "account:migration_confirm_title");
      const field = mira.field("account:migration_confirm_totp_label");
      await field.fill(totp(secret) === "000000" ? "111111" : "000000");
      await field.press("Enter");
      await mira.see("errors:invalid_totp_code");
      await field.fill(await freshCode(secret));
      await field.press("Enter");
      await mira.see("account:migration_issue_title");
    });
    await step(mira, "the transfer code is shown once; after a reload the card only says that it is pending", async () => {
      await mira.page.getByPlaceholder(mira.words.exact("account:migration_target_placeholder")).fill(OTTO);
      await mira.click("button", "account:migration_issue_btn");
      await mira.see("account:migration_code_title", { secs: 30 });
      const code = (await mira.text("account:migration_code_title").locator("xpath=following-sibling::div/code").innerText()).trim();
      ok(/^\S{4,}$/.test(code), `the page shows the code "${code}"`);
      await mira.page.reload({ waitUntil: "domcontentloaded" });
      await mira.page.getByText(mira.words.part("account:migration_code_pending")).filter({ visible: true }).first().waitFor();
      ok(!(await mira.text("account:migration_code_title").isVisible()), "the title of the code is shown again");
      ok(!(await mira.page.locator("main").innerText()).includes(code), "the code is shown again");
    });
  });
  await mira.close();
}

async function carefulLogin(browser) {
  const guest = await Desk.open(browser, { tag: "guest" });
  const options = "/api/v1/auth/options";
  const choices = {
    email_otp: guest.page.locator("#email"),
    passkey: guest.find("button", "auth:passkey_btn"),
    password: guest.find("button", "auth:password_login_toggle"),
    totp: guest.find("button", "auth:totp_login_toggle"),
  };
  const every = Object.keys(choices).join(", ");
  const offered = async () => {
    const shown = await Promise.all(Object.values(choices).map((choice) => choice.isVisible()));
    return Object.keys(choices).filter((_, i) => shown[i]).join(", ");
  };
  await section("sign-in page without an answer about its methods", async () => {
    await step(guest, "every method is offered until the server answers, then only its own, and the typed address stays", async () => {
      await guest.page.route(`**${options}`, (route) => route.abort());
      await guest.go("/login", LOGIN);
      await until(async () => (await offered()) === every, 20, "the page offering every method");
      await guest.page.fill("#email", "someone@lab.example");
      await sleep(5000);
      ok((await guest.page.inputValue("#email")) === "someone@lab.example", "the typed address is gone while the page asks again");
      const [answer] = await Promise.all([
        guest.page.waitForResponse((res) => res.url().endsWith(options) && res.ok(), { timeout: 40000 }),
        guest.page.unroute(`**${options}`),
      ]);
      const { methods } = await answer.json();
      const wanted = Object.keys(choices).filter((method) => methods.includes(method)).join(", ");
      ok(wanted !== every, "the server offers every method, so none can disappear");
      await until(async () => (await offered()) === wanted, 10, `the page offering only ${wanted}`);
      await guest.click("button", "auth:password_login_toggle");
      ok((await guest.page.inputValue("#pw-account")) === "someone@lab.example", `the account field shows "${await guest.page.inputValue("#pw-account")}"`);
    });
    forgive(guest, /auth\/options/);
  });
  await guest.close();
}

async function carefulOffsite(desk) {
  const values = { endpoint: `http://${RUNNER_IP}:7070`, bucket: "felis", region: "us-east-1", accessKey: "lab-access", secretKey: "lab-secret-key" };
  const store = (action) => execFileSync("docker", [action, "s3"], { stdio: "ignore", timeout: 60000 });
  const typed = { prefix: "typed-prefix", accessKey: "typed-key" };
  const kept = async () => {
    for (const [field, value] of Object.entries(typed)) {
      const now = await desk.page.inputValue(`#offsite-${field}`, { timeout: 2000 });
      ok(now === value, `the field ${field} shows "${now}" instead of "${value}"`);
    }
  };
  await section("off-site copy without a reload", async () => {
    await need(desk, "after the first setup the card waits for the first copy", async () => {
      await desk.go("/admin/updates?tab=offsite", "admin:offsite_not_configured");
      await desk.click("button", "admin:offsite_configure");
      for (const [field, value] of Object.entries(values)) await desk.page.fill(`#offsite-${field}`, value);
      await hostTask(desk, "offsite-configure", () => desk.click("button", "admin:offsite_save"), "admin:offsite_state_first");
    });
    await step(desk, "the badge follows the copy, and values typed meanwhile stay in the form", async () => {
      await until(() => desk.find("button", "admin:offsite_sync_now").isEnabled(), 420, "the copy button becoming available", 3000);
      // The paused bucket keeps the copy running until the form was checked.
      store("pause");
      try {
        await hostTask(desk, "offsite-sync", () => desk.click("button", "admin:offsite_sync_now"), "admin:offsite_state_syncing");
        await desk.click("button", "admin:offsite_change");
        for (const [field, value] of Object.entries(typed)) await desk.page.fill(`#offsite-${field}`, value);
        await sleep(12000);
        await kept();
      } finally {
        store("unpause");
      }
      await desk.see("admin:offsite_state_ok", { secs: 420 });
      await kept();
      await desk.click("button", "admin:platform_discard");
    });
  });
}

async function carefulConsole(browser, desk) {
  const wire = await openWire();
  const wired = await Desk.open(browser, { tag: "wired", jar: "main", proxy: { server: `http://127.0.0.1:${wire.port}` } });
  const otto = await Desk.open(browser, { tag: "otto", jar: "otto" });
  const input = desk.field("servers:command_label");
  const shown = async (one, pattern) => matches(await consoleText(one), pattern);
  const mark = (n) => new RegExp(`\\] mark-${n}\\b`, "g");
  await section("console", async () => {
    await step(desk, "the log goes on while the server stops, and a command not sent yet survives the restart", async () => {
      const stopping = /Stopping (?:the )?server/g;
      await desk.go("/servers/alpha", "servers:log_live");
      await input.fill("say never-sent");
      await sleep(2000);
      const before = await shown(desk, stopping);
      await power(desk, "restart");
      await until(async () => (await shown(desk, stopping)) > before, 120, "the console showing that the server stops", 200);
      await until(async () => (await desk.status("alpha")).phase !== "Running", 60, "the server leaving Running", 1000);
      await desk.reach("alpha", "Running", 600);
      await input.waitFor({ timeout: 30000 });
      ok((await input.inputValue()) === "say never-sent", `the command line holds "${await input.inputValue()}"`);
    });
    await step(wired, "after a network interruption the console misses no line and repeats none", async () => {
      await wired.go("/servers/alpha", "servers:log_live");
      await command(desk, "alpha", "say mark-1");
      await until(() => shown(wired, mark(1)), 30, "the console showing mark-1");
      const starts = await shown(wired, /Done \(/g);
      wire.cut();
      await wired.see("servers:log_reconnecting", { secs: 60 });
      await command(desk, "alpha", "say mark-2");
      await sleep(10000);
      wire.mend();
      await wired.see("servers:log_live", { secs: 90 });
      await command(desk, "alpha", "say mark-3");
      await until(() => shown(wired, mark(3)), 30, "the console showing mark-3");
      await sleep(3000);
      const log = await desk.stored("alpha", "logs/latest.log");
      ok(log, "logs/latest.log cannot be read");
      for (const n of [1, 2, 3]) {
        const [seen, logged] = [await shown(wired, mark(n)), matches(log, mark(n))];
        ok(logged > 0 && seen === logged, `the console shows mark-${n} ${seen} times, the log holds it ${logged} times`);
      }
      ok((await shown(wired, /Done \(/g)) === starts, "the console repeats lines from before the interruption");
    });
    forgive(wired, /request failed/);
    await step(otto, "a viewer who loses access reads why, and the console stops asking", async () => {
      await otto.go("/servers/alpha", "servers:log_live");
      const { status } = await desk.api("DELETE", `/api/v1/servers/alpha/collaborators/${OTTO}`);
      ok(status < 300, `removing the collaborator answers ${status}`);
      await otto.see("servers:console_not_yours_title", { secs: 45 });
      await otto.see("servers:console_not_yours_body");
      let asked = 0;
      otto.page.on("request", (req) => {
        if (/\/servers\/alpha\/console/.test(req.url())) asked++;
      });
      await sleep(15000);
      ok(asked === 0, `the page asks for the console ${asked} more times within 15 s`);
    });
  });
  await otto.close();
  await wired.close();
  wire.close();
}

async function careful(browser) {
  const desk = await Desk.open(browser, { tag: "careful", jar: "main" });
  await carefulLuckPerms(desk);
  await carefulText(browser, desk);
  await carefulDownloads(desk);
  await carefulUnsaved(desk);
  await carefulSettings(browser, desk);
  await carefulSession(browser, desk);
  await carefulSchedules(browser, desk);
  await carefulBackups(desk);
  await carefulImage(desk);
  await carefulQuota(browser, desk);
  await carefulNodes(desk);
  await carefulBottom(desk);
  await carefulDeleted(browser, desk);
  await carefulAccount(browser);
  await carefulMigration(browser);
  await carefulLogin(browser);
  await carefulOffsite(desk);
  await carefulConsole(browser, desk);
  await desk.close();
}

run({ careful });
