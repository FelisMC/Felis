import { expect, test, t } from "./fixtures";
import type { Page } from "@playwright/test";

async function signInProvenOwner(page: Page, next = "/") {
  await page.goto(next);
  await expect(page).toHaveURL(/\/login/);
  await page.getByLabel(t("auth:email_address")).fill("owner@mock.felis.local");
  await page.getByRole("button", { name: t("auth:send_otp") }).click();
  await page.getByLabel(t("auth:otp_code")).fill("123456");
  await page.getByRole("button", { name: t("auth:otp_btn") }).click();
  await expect(page).toHaveURL(new RegExp(next === "/" ? "\\/$" : next.replace(/\//g, "\\/")));
}

test("dashboard inserts horizontal zero-server onboarding banner without hiding layout", async ({ page, signIn }) => {
  await signIn("owner");
  await page.route("**/api/v1/me/servers", (route) => route.fulfill({ status: 200, json: { servers: [] } }));

  await page.goto("/");
  await expect(page.getByText(t("dashboard:empty_onboarding_title"))).toBeVisible();
  await expect(page.getByRole("main").getByText(t("dashboard:stat_servers"), { exact: true })).toBeVisible();
  await expect(page.getByText(t("dashboard:system_specs"))).toBeVisible();

  await page.getByRole("button", { name: t("dashboard:empty_onboarding_cta") }).click();
  await expect(page.getByRole("dialog")).toBeVisible();
});

test("console telemetry links to monitor/players and switches to static readonly mode on protected servers", async ({ page, context, baseURL }) => {
  await signInProvenOwner(page, "/servers/survival");

  const strip = page.getByRole("region", { name: t("servers:telemetry_label") });
  const cpuLink = strip.getByRole("link", { name: new RegExp(t("servers:usage_cpu")) });
  await expect(cpuLink).toBeVisible();
  await cpuLink.click();
  await expect(page).toHaveURL(/\/servers\/survival\/monitor$/);

  await page.goto("/servers/survival");
  await strip.getByRole("link", { name: new RegExp(t("servers:tab_players")) }).click();
  await expect(page).toHaveURL(/\/servers\/survival\/players$/);

  await page.goto("/servers/survival/settings");
  await page.getByRole("switch", { name: t("servers:protected_toggle_label") }).click();
  await expect(page.getByText(t("servers:protected_enabled_success"))).toBeVisible();

  await context.addCookies([{ name: "felis_mock_session", value: "admin", url: baseURL! }]);
  await page.goto("/servers/survival");
  await expect(page.getByText(t("servers:readonly_console_title"))).toBeVisible();
  await expect(strip.getByText("12 / 20")).toBeVisible();
  await expect(strip.getByRole("link")).toHaveCount(0);
});

test("startup failure shows readable action on top and folds raw details with owner-only kubectl commands", async ({ page, context, baseURL, signIn }) => {
  await page.route("**/api/v1/servers/survival/status", async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    await route.fulfill({
      response,
      json: {
        ...json,
        phase: "Failed",
        desiredState: "Running",
        startup: {
          stage: "failed",
          reason: "ImagePullBackOff",
          message: "manifest for custom:1.0 not found",
          logsAvailable: false,
        },
      },
    });
  });

  await signIn("owner");
  await page.goto("/servers/survival");

  await expect(page.getByText(t("servers:diag_image_pull"))).toBeVisible();
  await expect(page.getByRole("link", { name: t("servers:diag_open_settings") })).toBeVisible();
  await expect(page.getByText("manifest for custom:1.0 not found", { exact: true })).not.toBeVisible();

  await page.getByText(t("servers:diag_technical_details")).click();
  await expect(page.getByText("manifest for custom:1.0 not found", { exact: true })).toBeVisible();
  await expect(page.getByText(/kubectl patch minecraftserver survival/)).toBeVisible();

  await context.addCookies([{ name: "felis_mock_session", value: "admin", url: baseURL! }]);
  await page.goto("/servers/survival");
  await page.getByText(t("servers:diag_technical_details")).click();
  await expect(page.getByText("manifest for custom:1.0 not found", { exact: true })).toBeVisible();
  await expect(page.getByText(/kubectl patch minecraftserver/)).toHaveCount(0);
});

test("login page demotes operator sign-in to a secondary link in community and team modes", async ({ page }) => {
  await page.goto("/login");
  const communityTrigger = page.getByRole("button", { name: t("auth:tab_op_btn") });
  await expect(communityTrigger).toBeVisible();
  await expect(communityTrigger).not.toHaveClass(/border-input/);

  await page.route("**/api/v1/auth/owner-status", (route) =>
    route.fulfill({ status: 200, json: { owner_bound: true, mode: "team" } }),
  );
  await page.reload();
  const teamTrigger = page.getByRole("button", { name: t("auth:tab_op_btn") });
  await expect(teamTrigger).toBeVisible();
  await expect(teamTrigger).not.toHaveClass(/border-input/);

  await teamTrigger.click();
  await expect(page.getByRole("button", { name: t("auth:op_start_btn") })).toBeVisible();
});
