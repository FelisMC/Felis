import { expect, test, t } from "./fixtures";

test("mock quick sign-in bar and WebAuthn passkey shim authenticate smoothly on /login", async ({ page }) => {
  await page.goto("/login?mocktools=1");
  const devtools = page.locator("#felis-mock-devtools-host");
  await expect(devtools.getByRole("button", { name: "Owner", exact: true })).toBeVisible();

  await devtools.getByRole("button", { name: "Owner", exact: true }).click();
  await expect(page).toHaveURL(/\/$/);
  await expect(page.getByRole("heading", { name: t("dashboard:title") })).toBeVisible();

  await page.getByRole("button", { name: t("account:sign_out"), exact: true }).first().click();
  await expect(page).toHaveURL(/\/login/);

  await page.getByRole("button", { name: t("auth:passkey_btn"), exact: true }).click();
  await expect(page).toHaveURL(/\/$/);
  await expect(page.getByRole("heading", { name: t("dashboard:title") })).toBeVisible();
});

test("DevTools panel switches scenarios and injects server faults live", async ({ page, signIn }) => {
  await signIn("owner");
  await page.goto("/?mocktools=1");
  const devtools = page.locator("#felis-mock-devtools-host");

  await devtools.getByRole("button", { name: "打开 Mock 调试台" }).click();
  await devtools.getByRole("button", { name: "场景", exact: true }).click();
  await devtools.getByRole("button", { name: "零服引导", exact: true }).click();

  await expect(page.getByText(t("dashboard:empty_onboarding_title"))).toBeVisible();

  await devtools.getByRole("button", { name: "场景", exact: true }).click();
  await devtools.getByRole("button", { name: "默认集群", exact: true }).click();
  await expect(page.getByText(t("dashboard:empty_onboarding_title"))).toBeHidden();

  await page.goto("/servers/survival?mocktools=1");
  await devtools.getByRole("button", { name: "关闭 Mock 调试台" }).waitFor({ state: "visible" }).catch(async () => {
    await devtools.getByRole("button", { name: "打开 Mock 调试台" }).click();
  });
  await devtools.getByRole("button", { name: "单服", exact: true }).click();
  await devtools.locator("select").nth(1).selectOption("image_pull");
  await devtools.getByRole("button", { name: "应用", exact: true }).click();

  await expect(page.getByText(t("servers:diag_image_pull"))).toBeVisible();
});

test("mock /setup flow records email and registers synthetic Passkey via WebAuthn shim", async ({ page, request }) => {
  const prep = await request.post("/api/v1/__mock/setup/prepare", { data: { mailAvailable: false } });
  expect(prep.ok()).toBe(true);
  const { url } = (await prep.json()) as { url: string };

  await page.goto(`${url}&mocktools=1`);
  await expect(page.getByText(t("auth:setup_email_step"))).toBeVisible();
  await page.getByLabel(t("auth:email_address")).fill("owner@custom.local");
  await page.getByRole("button", { name: t("auth:setup_email_save") }).click();

  await expect(page.getByText(t("auth:setup_passkey_step"))).toBeVisible();
  await page.getByRole("button", { name: t("auth:setup_create_passkey") }).click();

  await expect(page.getByText(t("auth:setup_done_title"))).toBeVisible();
  await page.getByRole("button", { name: t("auth:setup_goto_dashboard") }).click();
  await expect(page).toHaveURL(/\/$/);
  await expect(page.getByRole("heading", { name: t("dashboard:title") })).toBeVisible();
});

test("disabled lobby hides formal lobby tab, blocks UI wake, and rejects wake API", async ({ page, request, signIn }) => {
  await signIn("owner");
  const res = await request.post("/api/v1/__mock/config", { data: { features: { useLobby: false } } });
  expect(res.ok()).toBe(true);

  await page.goto("/admin/lobby?space=lobby");
  await expect(page.getByRole("heading", { level: 1, name: t("lobby:title_no_lobby") })).toBeVisible();
  await expect(page.getByRole("tab")).toHaveCount(0);
  await expect(page.getByRole("heading", { level: 2, name: t("lobby:login") })).toBeVisible();
  await expect(page.getByLabel(t("lobby:menuTitleEn"))).toHaveCount(0);

  await page.goto("/servers/lobby");
  await expect(page.getByText(t("servers:lobby_disabled_banner_title"))).toBeVisible();
  await expect(page.getByRole("button", { name: t("servers:wake") })).toHaveCount(0);

  const wakeRes = await page.request.post("/api/v1/servers/lobby/wake");
  expect(wakeRes.status()).toBe(409);
  const wakeBody = (await wakeRes.json()) as { error?: { code?: string } };
  expect(wakeBody.error?.code).toBe("lobby_disabled");
});
