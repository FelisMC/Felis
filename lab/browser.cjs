const fs = require("fs");
const { chromium } = require("playwright");

const [action, url] = process.argv.slice(2);
const store = "/var/lib/lab/passkey.json";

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
  const credentials = async () => (await cdp.send("WebAuthn.getCredentials", { authenticatorId })).credentials;
  // The stored passkey keeps the sign counter of the last sign-in.
  const signIn = async () => {
    await page.goto(url + "/login");
    await page.waitForLoadState("networkidle");
    await page.getByRole("button", { name: /Passkey/i }).first().click();
    await page.waitForURL((u) => !u.pathname.startsWith("/login"), { timeout: 20000 });
    fs.writeFileSync(store, JSON.stringify((await credentials())[0]));
  };
  try {
    if (action === "passkey") {
      await page.goto(url + "/login");
      const res = await page.evaluate(
        async () =>
          (await fetch("/api/v1/auth/password/login", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ email: "owner", password: "Tr0ub4dor&Horse#2026" }) })).status,
      );
      if (res !== 200) throw new Error("password sign-in answered " + res);
      await page.goto(url + "/account");
      await page.waitForLoadState("networkidle");
      await shot("account");
      await page.getByRole("button", { name: "注册新 Passkey" }).click();
      await page.locator("#pk-name").fill("lab");
      await page.getByRole("dialog").locator("button[type=submit]").click();
      for (let i = 0; i < 40 && !(await credentials()).length; i++) await page.waitForTimeout(500);
      await shot("registered");
      if (!(await credentials()).length) throw new Error("no passkey was created");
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
