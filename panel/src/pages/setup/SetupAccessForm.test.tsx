// @vitest-environment jsdom
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { expect, it, vi } from "vitest";
import { useAsync } from "@/lib/hooks";
import type { HostOverview, NodeControlTask } from "@/lib/types";
import { SetupAccessForm } from "./SetupAccessForm";

const calls = vi.hoisted(() => ({ hostOverview: vi.fn(), nodeTasks: vi.fn(), nodeTask: vi.fn(), startNodeTask: vi.fn() }));
vi.mock("@/lib/api", async (original) => ({ ...await original<typeof import("@/lib/api")>(), api: calls }));

const bareIP: HostOverview = {
  host: "kubernetes", at: "2026-12-09T00:00:00Z", version: "v1", disks: [], units: [], proxy: {},
  alerts: [], databaseBackups: [], offsite: { configured: false, keyKept: false },
  settings: { dbBackupTime: "03:30", dbBackupKeep: 14, velocityXmx: "1G" },
  connection: { mode: "local", panelHost: "", adminHost: "", accessAud: "", accessTeamDomain: "", trustedProxies: [] },
  storage: { mode: "local" }, rootDomain: "",
};
const finding = "No root domain or console hostname is set, so there is no domain to check.";
const checked: NodeControlTask = {
  id: "t1", request: { action: "domain-check", confirmMaintenance: false }, actor: "owner",
  state: "succeeded", stage: "complete", startedAt: "2026-12-09T00:00:00Z", log: finding,
};

function Wizard() {
  return <SetupAccessForm overview={useAsync(calls.hostOverview, [])} />;
}

it("shows what the domain check found and reloads the overview once", async () => {
  calls.hostOverview.mockImplementation(() => new Promise((resolve) => setTimeout(() => resolve(bareIP), 5)));
  calls.nodeTasks.mockResolvedValue({ available: true, tasks: [] });
  calls.startNodeTask.mockResolvedValue(checked);
  calls.nodeTask.mockResolvedValue(checked);
  render(<MemoryRouter><Wizard /></MemoryRouter>);
  const check = screen.getByRole("button", { name: "Check current domain" });
  await waitFor(() => expect(check).toHaveProperty("disabled", false));
  await userEvent.click(check);
  expect((await screen.findByText(finding)).closest("details")).toHaveProperty("open", true);
  await new Promise((r) => setTimeout(r, 300));
  expect(calls.hostOverview).toHaveBeenCalledTimes(2);
});
