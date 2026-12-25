const fs = require("fs");
const { chromium } = require("playwright");

const [action, url] = process.argv.slice(2);
const store = "/var/lib/lab/passkey.json";
const b64 = (buf) => Buffer.from(buf).toString("base64url");
const bytes = (s) => Uint8Array.from(Buffer.from(s, "base64url"));

(async () => {
  const browser = await chromium.launch();
  const context = await browser.newContext({ locale: "zh-CN" });
  const page = await context.newPage();
  const cdp = await context.newCDPSession(page);
  await cdp.send("WebAuthn.enable");
  const { authenticatorId } = await cdp.send("WebAuthn.addVirtualAuthenticator", {
    options: { protocol: "ctap2", transport: "internal", hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true },
  });
  const shot = (name) => page.screenshot({ path: `/var/lib/lab/out/${action}-${name}.png`, fullPage: true });
  const signIn = async () => {
    await page.goto(url + "/login");
    await page.waitForLoadState("networkidle");
    await page.getByRole("button", { name: /Passkey/i }).first().click();
    await page.waitForURL((u) => !u.pathname.startsWith("/login"), { timeout: 20000 });
  };
  try {
    if (action === "passkey") {
      await page.goto(url + "/login");
      const res = await page.evaluate(
        async () =>
          (await fetch("/api/v1/auth/password/login", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ email: "owner", password: "lab-owner-password-1" }) })).status,
      );
      if (res !== 200) throw new Error("password sign-in answered " + res);
      await page.goto(url + "/account");
      await page.waitForLoadState("networkidle");
      await shot("account");
      await page.getByRole("button", { name: "注册新 Passkey" }).click();
      await page.locator("#pk-name").fill("lab");
      await page.getByRole("dialog").locator("button[type=submit]").click();
      for (let i = 0; i < 40; i++) {
        const { credentials } = await cdp.send("WebAuthn.getCredentials", { authenticatorId });
        if (credentials.length) {
          fs.writeFileSync(store, JSON.stringify(credentials[0]));
          break;
        }
        await page.waitForTimeout(500);
      }
      await shot("registered");
      if (!fs.existsSync(store)) throw new Error("no passkey was created");
      await page.waitForTimeout(1500);
      await context.clearCookies();
      await signIn();
    } else {
      await cdp.send("WebAuthn.addCredential", { authenticatorId, credential: JSON.parse(fs.readFileSync(store, "utf8")) });
      await signIn();
    }
    await shot("signed-in");
    console.log("signed in, now at " + page.url());
  } catch (e) {
    await shot("failed").catch(() => {});
    console.log((await page.locator("body").innerText().catch(() => "")).slice(0, 1500));
    throw e;
  } finally {
    await browser.close();
  }
})().catch((e) => {
  console.error(String(e));
  process.exit(1);
});
