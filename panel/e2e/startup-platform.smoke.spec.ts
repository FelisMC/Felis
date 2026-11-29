import { test, expect, t, expectFitsScreen } from "./fixtures";
import type { Page } from "@playwright/test";

async function signInProvenOwner(page: Page, next = "/admin/auth-sources") {
  await page.goto(next);
  await expect(page).toHaveURL(/\/login/);
  await page.getByLabel(t("auth:email_address")).fill("owner@mock.felis.local");
  await page.getByRole("button", { name: t("auth:send_otp") }).click();
  await page.getByLabel(t("auth:otp_code")).fill("123456");
  await page.getByRole("button", { name: t("auth:otp_btn") }).click();
  await expect(page).toHaveURL(new RegExp(next.replace(/\//g, "\\/")));
}

test("source disclosure does not scale on press and long pages keep bottom breathing room", async ({ page, signIn }) => {
  await signIn("owner");
  for (const viewport of [{ width: 1440, height: 600 }, { width: 375, height: 812 }]) {
    await page.setViewportSize(viewport);
    await page.goto("/admin/auth-sources");
    const disclosure = page.getByRole("button", { name: t("authSources:expand", { name: "guild-auth" }) });
    const box = await disclosure.boundingBox();
    await page.mouse.move(box!.x + box!.width / 2, box!.y + box!.height / 2);
    await page.mouse.down();
    await expect.poll(() => disclosure.evaluate((el) => getComputedStyle(el).transform)).toMatch(/^(none|matrix\(1, 0, 0, 1, 0, 0\))$/);
    await page.mouse.up();
    await expect(page.getByRole("button", { name: t("authSources:collapse", { name: "guild-auth" }) })).toHaveAttribute("aria-expanded", "true");
    const main = page.getByRole("main");
    await main.evaluate((el) => { el.scrollTop = el.scrollHeight; });
    const save = page.getByRole("button", { name: t("authSources:save"), exact: true });
    await expect(save).toBeInViewport();
    const room = await save.evaluate((el) => el.closest("main")!.getBoundingClientRect().bottom - el.parentElement!.parentElement!.getBoundingClientRect().bottom);
    expect(room).toBeGreaterThanOrEqual(23);
    await expectFitsScreen(page);
  }
});

test("Mojang can be reordered, all auth sources can be disabled with confirmation, and role linking reflects it", async ({ page }) => {
  await signInProvenOwner(page, "/admin/auth-sources");
  await expect(page.getByRole("button", { name: t("authSources:expand", { name: "guild-auth" }) })).toBeVisible();

  await page.getByRole("button", { name: t("authSources:move_down_named", { name: t("authSources:builtin_title") }) }).click();
  await page.getByRole("button", { name: t("authSources:save"), exact: true }).click();
  await expect(page.getByText(t("authSources:saved"))).toBeVisible();

  await page.getByRole("switch", { name: t("authSources:source_enabled", { name: t("authSources:builtin_title") }) }).click();
  await page.getByRole("switch", { name: t("authSources:source_enabled", { name: "guild-auth" }) }).click();
  await expect(page.getByText(t("authSources:all_disabled_warning"))).toBeVisible();

  await page.getByRole("button", { name: t("authSources:save"), exact: true }).click();
  await expect(page.getByRole("dialog", { name: t("authSources:disable_all_title") })).toBeVisible();
  await page.getByRole("button", { name: t("authSources:disable_all_confirm"), exact: true }).click();
  await expect(page.getByText(t("authSources:saved"))).toBeVisible();

  await page.route("**/api/v1/account/link/start", (route) => route.fulfill({ json: { linked: false } }));
  await page.goto("/account");
  await expect(page.getByText(t("account:staff_sources_empty"))).toBeVisible();
  await expect(page.getByRole("combobox", { name: t("account:staff_source") })).toBeDisabled();
  await expect(page.getByLabel(t("account:staff_profile"))).toBeDisabled();
  await expect(page.getByRole("button", { name: t("account:staff_lookup") })).toBeDisabled();
  await expectFitsScreen(page);
});

test("platform maintenance stays closed to an Admin who is not the Owner", async ({ page, signIn }) => {
  await signIn("owner");
  expect((await page.request.patch("/api/v1/users/user", { data: { role: "admin" } })).ok()).toBe(true);
  await signIn("user");
  await page.goto("/admin/updates");
  await expect(page.getByText(t("common:not_authorized_title"))).toBeVisible();
  await expect(page.getByRole("heading", { name: t("admin:updates_title"), exact: true })).toHaveCount(0);
});
