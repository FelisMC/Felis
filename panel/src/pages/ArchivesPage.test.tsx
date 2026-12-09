// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import i18next from "i18next";
import { ArchivesPage } from "./ArchivesPage";
import type { BackupView } from "@/lib/types";

const calls = vi.hoisted(() => ({
  listBackups: vi.fn(),
  myServers: vi.fn(),
  status: vi.fn(),
  restoreBackup: vi.fn(),
}));
vi.mock("@/lib/tier", () => ({
  useTier: () => ({ loading: false, isAdmin: false, isOwner: false }),
}));
vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: { ...actual.api, ...calls } };
});

const archive: BackupView = {
  id: "bk-1",
  server_name: "old-world",
  former_owner: "user-1",
  size_bytes: 1024 * 1024,
  reason: "released",
  status: "present",
  created_at: new Date(Date.now() - 3600_000).toISOString(),
  expires_at: new Date(Date.now() + 7 * 24 * 3600_000).toISOString(),
  corrupt: false,
};

beforeEach(() => {
  for (const fn of Object.values(calls)) fn.mockReset();
  calls.listBackups.mockResolvedValue({ backups: [archive], total: 1 });
  calls.status.mockResolvedValue({ name: "fresh", phase: "Stopped" });
  calls.restoreBackup.mockResolvedValue({ safety_snapshot: false });
});
afterEach(() => i18next.changeLanguage("en-US"));

function renderPage() {
  return render(
    <MemoryRouter>
      <ArchivesPage />
    </MemoryRouter>,
  );
}

describe("ArchivesPage", () => {
  it("restores a deleted server's archive into a server the user owns", async () => {
    calls.myServers.mockResolvedValue([
      { name: "shared", owned: false, playersOnline: 0, playersMax: 0 },
      { name: "fresh", owned: true, playersOnline: 0, playersMax: 0 },
    ]);
    renderPage();
    expect(await screen.findByText("old-world")).toBeTruthy();
    expect(calls.listBackups).toHaveBeenCalledWith(expect.objectContaining({ detached: true }));
    await userEvent.click(screen.getByRole("button", { name: i18next.t("backups:restore_btn_short") }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByRole("combobox").textContent).toContain("fresh");
    await userEvent.click(within(dialog).getByRole("button", { name: i18next.t("backups:restore_confirm_yes") }));
    expect(calls.restoreBackup).toHaveBeenCalledWith("fresh", "bk-1", true);
  });

  it("offers no restore without a server of the user's own", async () => {
    calls.myServers.mockResolvedValue([{ name: "shared", owned: false, playersOnline: 0, playersMax: 0 }]);
    renderPage();
    await userEvent.click(await screen.findByRole("button", { name: i18next.t("backups:restore_btn_short") }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText(i18next.t("backups:restore_target_none"))).toBeTruthy();
    expect(
      (within(dialog).getByRole("button", { name: i18next.t("backups:restore_confirm_yes") }) as HTMLButtonElement).disabled,
    ).toBe(true);
  });
});
