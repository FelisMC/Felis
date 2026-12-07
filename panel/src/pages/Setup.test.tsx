// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import i18next from "i18next";
import { Setup } from "./Setup";

const calls = vi.hoisted(() => ({
  setupRedeem: vi.fn(),
  setupStatus: vi.fn(),
  emailStart: vi.fn(),
  emailVerify: vi.fn(),
  passkeyRegisterBegin: vi.fn(),
  totpEnrollBegin: vi.fn(),
  totpEnrollFinish: vi.fn(),
  ownerPasswordSet: vi.fn(),
  nodeTasks: vi.fn(),
  hostOverview: vi.fn(),
  getFeatures: vi.fn(),
  getMailSettings: vi.fn(),
  refresh: vi.fn(),
}));
vi.mock("@/lib/tier", () => ({
  useTier: () => ({ loading: false, identity: null, refresh: calls.refresh }),
}));
vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return {
    ...actual,
    api: {
      ...actual.api,
      setupRedeem: calls.setupRedeem,
      setupStatus: calls.setupStatus,
      emailStart: calls.emailStart,
      emailVerify: calls.emailVerify,
      passkeyRegisterBegin: calls.passkeyRegisterBegin,
      totpEnrollBegin: calls.totpEnrollBegin,
      totpEnrollFinish: calls.totpEnrollFinish,
      ownerPasswordSet: calls.ownerPasswordSet,
      nodeTasks: calls.nodeTasks,
      hostOverview: calls.hostOverview,
      getFeatures: calls.getFeatures,
      getMailSettings: calls.getMailSettings,
    },
  };
});

const t = (key: string, opts?: Record<string, unknown>) => i18next.t(key, opts);

const fresh = {
  user_id: "o1",
  username: "owner",
  role: "owner",
  email: "",
  email_verified: false,
  has_passkey: false,
  has_totp: false,
  has_password: false,
  totp_available: true,
  setup_required: true,
  mail_available: false,
};

function renderSetup(initialEntry = "/setup#token=raw-token") {
  return render(
    <MemoryRouter initialEntries={[initialEntry]}>
      <Setup />
    </MemoryRouter>,
  );
}

beforeEach(() => {
  for (const fn of Object.values(calls)) fn.mockReset();
  calls.setupStatus.mockRejectedValue({ status: 401, code: "unauthenticated", message: "" });
  calls.nodeTasks.mockResolvedValue({ available: true, tasks: [] });
  calls.hostOverview.mockResolvedValue({
    version: "v0.4.0",
    settings: { dbBackupTime: "03:30", dbBackupKeep: 14, velocityXmx: "1G" },
    offsite: { configured: false, keyKept: false },
    connection: { mode: "local", panelHost: "console.example.test", adminHost: "op.console.example.test", accessAud: "", accessTeamDomain: "", trustedProxies: [] },
    storage: { mode: "local" },
    rootDomain: "example.test",
  });
  calls.getFeatures.mockResolvedValue({
    mode: "team",
    useLobby: false,
    lobbyAvailable: false,
    customImages: false,
    allowSubmissions: false,
    requireAccountLink: false,
    revision: "rev-1",
  });
  calls.getMailSettings.mockResolvedValue({
    source: "none",
    host: "",
    port: 587,
    from: "",
    username: "",
    password_set: false,
    require_tls: true,
    max_per_hour: 0,
    revision: "",
  });
});

describe("Setup", () => {
  it.each([
    [500, "internal"],
    [503, "service_unavailable"],
    [429, "rate_limited"],
    [0, "network_error"],
  ])("offers another try with the same link after a %i %s", async (status, code) => {
    calls.setupRedeem.mockRejectedValueOnce({ status, code, message: "" });
    calls.setupRedeem.mockResolvedValueOnce(fresh);
    renderSetup();

    expect(await screen.findByText(t("auth:setup_failed_title"))).toBeTruthy();
    expect(screen.queryByText(t("auth:setup_invalid_subtitle"))).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: t("auth:setup_retry") }));

    expect(await screen.findByText(t("auth:setup_welcome", { name: "owner" }))).toBeTruthy();
    expect(screen.getByText(t("auth:setup_access_mode_section")).closest("[hidden]")).toBeNull();
    expect(calls.setupRedeem.mock.calls).toEqual([["raw-token"], ["raw-token"]]);
  });

  it("walks through dedicated setup forms and finishes with TOTP without SMTP", async () => {
    calls.setupRedeem.mockResolvedValue(fresh);
    calls.totpEnrollBegin.mockResolvedValue({
      secret: "JBSWY3DPEHPK3PXP",
      otpauth_uri: "otpauth://totp/Felis:owner?secret=JBSWY3DPEHPK3PXP&issuer=Felis",
      issuer: "Felis",
      account: "owner",
    });
    calls.totpEnrollFinish.mockResolvedValue({ enabled: true });
    calls.setupStatus.mockResolvedValue({ ...fresh, has_totp: true, setup_required: false });
    renderSetup();

    expect(await screen.findByText(t("auth:setup_wizard_header_pending"))).toBeTruthy();
    expect(screen.getByText(t("auth:setup_access_mode_section")).closest("[hidden]")).toBeNull();

    await userEvent.click(screen.getByRole("button", { name: t("auth:setup_wizard_next") }));
    expect(screen.getByText(t("auth:setup_storage_policy_note")).closest("[hidden]")).toBeNull();

    await userEvent.click(screen.getByRole("button", { name: t("auth:setup_wizard_next") }));
    expect(screen.getByText(t("auth:setup_mode_components_section")).closest("[hidden]")).toBeNull();

    await userEvent.click(screen.getByRole("button", { name: t("auth:setup_wizard_next") }));
    expect(screen.getByText(t("auth:setup_mail_enable_label")).closest("[hidden]")).toBeNull();

    await userEvent.click(screen.getByRole("button", { name: t("auth:setup_wizard_next") }));
    expect((screen.getByRole("button", { name: t("auth:setup_wizard_finish") }) as HTMLButtonElement).disabled).toBe(true);

    await userEvent.click(screen.getByRole("tab", { name: new RegExp(t("auth:setup_totp_title")) }));
    await userEvent.click(screen.getByRole("button", { name: t("auth:setup_totp_begin") }));
    await userEvent.type(await screen.findByLabelText(t("auth:setup_totp_code_label")), "123456");
    await userEvent.click(screen.getByRole("button", { name: t("auth:setup_totp_verify") }));

    await vi.waitFor(() => expect(calls.refresh).toHaveBeenCalled());
    expect((screen.getByRole("button", { name: t("auth:setup_wizard_finish") }) as HTMLButtonElement).disabled).toBe(false);
  });

  it("defaults to TOTP and disables bare-IP passkey enrollment when passkey_available is false", async () => {
    const escapeRegex = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    calls.setupRedeem.mockResolvedValue({ ...fresh, passkey_available: false });
    renderSetup();

    expect(await screen.findByText(t("auth:setup_wizard_header_pending"))).toBeTruthy();
    for (let i = 0; i < 4; i++) {
      await userEvent.click(screen.getByRole("button", { name: t("auth:setup_wizard_next") }));
    }

    const totpTab = screen.getByRole("tab", { name: new RegExp(escapeRegex(t("auth:setup_totp_title"))) });
    expect(totpTab.getAttribute("aria-selected")).toBe("true");
    expect(screen.getByRole("button", { name: t("auth:setup_totp_begin") })).toBeTruthy();

    await userEvent.click(screen.getByRole("tab", { name: new RegExp(escapeRegex(t("auth:setup_passkey_option"))) }));
    expect(screen.getByText(t("auth:setup_passkey_unavailable_desc"))).toBeTruthy();
    expect(calls.passkeyRegisterBegin).not.toHaveBeenCalled();
  });

  it("sends a spent link back to felis setup, with nothing to retry", async () => {
    calls.setupRedeem.mockRejectedValue({ status: 400, code: "setup_token_invalid", message: "" });
    renderSetup();

    expect(await screen.findByText(t("auth:setup_invalid_subtitle"))).toBeTruthy();
    expect(await screen.findByText(t("errors:setup_token_invalid"))).toBeTruthy();
    expect(screen.queryByRole("button", { name: t("auth:setup_retry") })).toBeNull();
  });

  it("blocks wizard navigation while a host task is running", async () => {
    calls.setupRedeem.mockResolvedValue({ ...fresh, email: "owner@example.net", email_verified: true, setup_required: false });
    calls.nodeTasks.mockResolvedValue({
      available: true,
      tasks: [{
        id: "t1",
        request: { action: "connection-configure", confirmMaintenance: true },
        actor: "owner",
        state: "running",
        stage: "deploy_tunnel",
        startedAt: "2026-12-01T00:00:00Z",
      }],
    });
    renderSetup();

    expect(await screen.findByText(t("auth:setup_done_title"))).toBeTruthy();
    expect((screen.getByRole("button", { name: t("auth:setup_wizard_next") }) as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByRole("button", { name: t("auth:setup_wizard_finish") }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("blocks wizard navigation and shows reconnect notice when backend disconnects", async () => {
    calls.setupRedeem.mockResolvedValue({ ...fresh, email: "owner@example.net", email_verified: true, setup_required: false });
    calls.nodeTasks.mockRejectedValue({ status: 503, code: "service_unavailable", message: "" });
    renderSetup();

    expect(await screen.findByText(t("auth:setup_wizard_disconnected_title"))).toBeTruthy();
    expect((screen.getByRole("button", { name: t("auth:setup_wizard_next") }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("also falls back to legacy query ?token= when fragment #token= is absent", async () => {
    calls.setupRedeem.mockResolvedValue(fresh);
    renderSetup("/setup?token=query-token");

    expect(await screen.findByText(t("auth:setup_wizard_header_pending"))).toBeTruthy();
    expect(calls.setupRedeem).toHaveBeenCalledWith("query-token");
  });
});
