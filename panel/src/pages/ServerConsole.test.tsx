// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Link, MemoryRouter, Route, Routes } from "react-router-dom";
import { ServerConsole } from "./ServerConsole";
import { ServerLayout } from "./ServerLayout";
import { ServerMonitor } from "./ServerMonitor";
import { ServerSettings } from "./ServerSettings";
import { ValidParam } from "@/components/ValidParam";
import { STATUS_POLL_FAST_MS, STATUS_POLL_SLOW_MS } from "@/lib/hooks";
import { humanizeError } from "@/lib/api";
import { commandHistoryKey } from "@/lib/commandHistory";
import i18next from "i18next";
import type { ConsoleCommandResult } from "@/lib/types";

const calls = vi.hoisted(() => ({ status: vi.fn(), myServers: vi.fn(), listImages: vi.fn(), sendCommand: vi.fn(), serverUsage: vi.fn(), serverConsoleHistory: vi.fn(), patchServer: vi.fn(), listServerCollaborators: vi.fn() }));
const tier = vi.hoisted(() => ({
  loading: false,
  identity: { user_id: "admin-1", email: "admin@example.test", role: "admin" },
  isAdmin: true,
  isOwner: false,
}));
vi.mock("@/lib/tier", () => ({ useTier: () => tier }));
vi.mock("@/lib/config", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/config")>();
  return {
    ...actual,
    loadConfig: () => Promise.resolve({ apiBase: "/api/v1", rootDomain: "example.test", gamePort: 25570 }),
  };
});
vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { ...actual.api, ...calls } };
});
vi.mock("@/components/LogConsole", async (importActual) => {
  const { useEffect, useState } = await import("react");
  type Writer = (raw: string, input?: boolean) => void;
  // The log view keeps what the console echoes into it, the way the live stream does.
  function FakeLog({ onWriter }: { onWriter?: (write: Writer | null) => void }) {
    const [lines, setLines] = useState<string[]>([]);
    useEffect(() => {
      onWriter?.((raw) => setLines((shown) => [...shown, raw]));
      return () => onWriter?.(null);
    }, [onWriter]);
    return <div data-testid="log-stream">{lines.map((line, i) => <div key={i}>{line}</div>)}</div>;
  }
  return { ...await importActual<typeof import("@/components/LogConsole")>(), LogConsole: FakeLog };
});

beforeEach(() => {
  tier.isAdmin = true;
  tier.isOwner = false;
  calls.status.mockReset();
  calls.myServers.mockReset();
  calls.myServers.mockResolvedValue([]);
  calls.listImages.mockReset();
  calls.listImages.mockResolvedValue([]);
  calls.sendCommand.mockReset();
  calls.patchServer.mockReset();
  calls.listServerCollaborators.mockReset();
  calls.listServerCollaborators.mockResolvedValue({ server: "survival", protected: false, collaborators: [], candidates: [] });
  calls.serverUsage.mockReset();
  calls.serverUsage.mockResolvedValue({ current: null, history: [] });
  calls.serverConsoleHistory.mockReset();
  calls.serverConsoleHistory.mockResolvedValue({ content: "", content_sha256: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", has_more: false, byte_limited: false });
});

// The routes App mounts: the layout keyed by the name, the console as its index and the settings tab.
const serverRoutes = (
  <Route path="/servers/:name" element={<ValidParam param="name" pattern={/^[a-z0-9-]+$/} />}>
    <Route element={<ServerLayout />}>
      <Route index element={<ServerConsole />} />
      <Route path="monitor" element={<ServerMonitor />} />
      <Route path="settings" element={<ServerSettings />} />
    </Route>
  </Route>
);

function renderConsole(path = "/servers/survival") {
  render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>{serverRoutes}</Routes>
    </MemoryRouter>,
  );
}

function status(over: Record<string, unknown>) {
  return { name: "survival", subdomain: "survival", phase: "Failed", ready: false, playersOnline: 0, playersMax: 20, ...over };
}

describe("ServerConsole host recovery", () => {
  it.each(["admin", "owner", "viewer"])("shows the extensions doorway only for a managing %s", async (role) => {
    tier.isAdmin = role === "admin";
    calls.myServers.mockResolvedValue([{ name: "survival", owned: role === "owner" }]);
    calls.status.mockResolvedValue(status({ phase: "Running", desiredState: "Running" }));
    renderConsole();
    const label = i18next.t("servers:extensions_title");
    if (role === "viewer") {
      await screen.findByRole("navigation", { name: "Server sections" });
      await waitFor(() => expect(calls.myServers).toHaveBeenCalled());
      expect(screen.queryByTestId("log-stream")).toBeNull();
      expect(screen.queryByText(label)).toBeNull();
    } else {
      await screen.findByTestId("log-stream");
      expect((await screen.findByText(label)).closest("a")?.getAttribute("href")).toBe("/servers/survival/extensions");
    }
  });
  it("does not fetch resource usage for a server the caller does not manage", async () => {
    tier.isAdmin = false;
    calls.myServers.mockResolvedValue([{ name: "survival", owned: false }]);
    calls.status.mockResolvedValue(status({ phase: "Running", desiredState: "Running", disk: { usedBytes: 100, limitBytes: 1000, sampledAt: "2026-10-24T00:00:00Z", stale: false } }));
    renderConsole("/servers/survival/monitor");
    await screen.findByText(i18next.t("servers:events_empty_title"));
    expect(screen.queryByLabelText("Resource usage")).toBeNull();
    expect(screen.queryByRole("region", { name: i18next.t("servers:disk_title") })).toBeNull();
    expect(calls.serverUsage).not.toHaveBeenCalled();
  });

  it("shows a stopped server's disk sample and refreshes its startup restriction", async () => {
    const disk = { usedBytes: 1200, limitBytes: 1000, sampledAt: "2026-10-24T00:00:00Z", stale: true };
    calls.status.mockResolvedValue(status({ phase: "Stopped", desiredState: "Stopped", disk, diskFull: true }));
    renderConsole("/servers/survival/monitor");
    const usage = await screen.findByRole("region", { name: i18next.t("servers:disk_title") });
    expect(within(usage).getByText("1.2 KiB / 1000 B")).toBeTruthy();
    expect(screen.getByRole("button", { name: i18next.t("servers:wake") })).toHaveProperty("disabled", true);
    calls.status.mockResolvedValue(status({ phase: "Stopped", desiredState: "Stopped", disk: { ...disk, usedBytes: 100, stale: false }, diskFull: false }));
    fireEvent(document, new Event("visibilitychange"));
    await waitFor(() => expect(screen.getByRole("button", { name: i18next.t("servers:wake") })).toHaveProperty("disabled", false));
    expect(within(usage).getByText("100 B / 1000 B")).toBeTruthy();
  });
  it("offers host recovery even when the first API read fails", async () => {
    tier.isOwner = true;
    calls.status.mockRejectedValue(new Error("API offline"));
    renderConsole();
    expect(await screen.findByText("Host emergency shutdown procedure")).toBeTruthy();
    expect(screen.getByText(/kubectl patch minecraftserver survival/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Stop" })).toBeNull();
    tier.isOwner = false;
  });
});

describe("ServerConsole failed start", () => {
  it("shows the failed attempt's log under what the owner can do once retries are spent", async () => {
    calls.status.mockResolvedValue(status({ desiredState: "Running", startGaveUp: true, autoRestarts: 3 }));
    renderConsole();

    const notice = await screen.findByRole("status", { name: "Server failed to start" });
    expect(within(notice).getByText(/automatic retry limit has been reached/)).toBeTruthy();
    expect(await screen.findByTestId("log-stream")).toBeTruthy();
    expect(screen.getByRole("button", { name: /Retry start/ })).toBeTruthy();
  });

  it("counts the retries used while the operator is still retrying", async () => {
    calls.status.mockResolvedValue(status({ desiredState: "Running", autoRestarts: 1 }));
    renderConsole();

    const notice = await screen.findByRole("status", { name: "Start timed out — retrying" });
    expect(within(notice).getByText(/1 of 3 retries used/)).toBeTruthy();
    expect(screen.getByText("Timed out · retrying")).toBeTruthy();
  });

  it("shows the saved log without failed-start actions once a failed server is stopped", async () => {
    calls.status.mockResolvedValue(status({ desiredState: "Stopped" }));
    renderConsole();

    expect(await screen.findByRole("region", { name: i18next.t("servers:log_history_title") })).toBeTruthy();
    expect(screen.queryByRole("status", { name: /failed to start|timed out/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /Retry start/ })).toBeNull();
  });
});

describe("ServerConsole settings", () => {
  it.each(["admin", "owner", "viewer"])("shows the extra ports with their addresses only to a managing %s", async (role) => {
    tier.isAdmin = role === "admin";
    calls.myServers.mockResolvedValue([{ name: "survival", owned: role === "owner" }]);
    calls.status.mockResolvedValue(status({ phase: "Running", desiredState: "Running", extraPorts: [{ protocol: "UDP", port: 24454, nodePort: 31001, address: "203.0.113.10:31001" }], extraPortsPending: true }));
    renderConsole("/servers/survival/settings");
    await screen.findByRole("navigation", { name: "Server sections" });
    const port = { name: i18next.t("servers:extra_ports_internal", { number: 1 }) };
    if (role === "viewer") {
      await waitFor(() => expect(calls.myServers).toHaveBeenCalled());
      expect(screen.queryByRole("spinbutton", port)).toBeNull();
      return;
    }
    const network = await screen.findByRole("region", { name: i18next.t("servers:settings_network_title") });
    expect(within(network).getByRole("spinbutton", port)).toHaveProperty("value", "24454");
    expect(within(network).getByText("203.0.113.10:31001")).toBeTruthy();
    expect(within(network).getByText(i18next.t("servers:extra_ports_pending"))).toBeTruthy();
  });

  it("offers the server's memory limit as the current memory, not the JVM heap", async () => {
    calls.status.mockResolvedValue(
      status({ phase: "Stopped", desiredState: "Stopped", memory: "4Gi", javaMemory: "3072M", cpu: "2" }),
    );
    renderConsole("/servers/survival/settings");

    const memory = (await screen.findByLabelText("Memory")) as HTMLInputElement;
    expect(memory.value).toBe("4");
    expect(screen.queryByText("3072M")).toBeNull();
    expect((screen.getByLabelText("CPU Limit") as HTMLInputElement).value).toBe("2");
  });

  it("turns idle auto-stop off with its switch and saves only that from the bar", async () => {
    calls.patchServer.mockResolvedValue({ name: "survival", patched: ["idleStopSeconds"] });
    calls.status.mockResolvedValue(status({ phase: "Stopped", desiredState: "Stopped", idleStopSeconds: 600 }));
    renderConsole("/servers/survival/settings");
    const bar = { name: i18next.t("servers:settings_save_bar") };
    const idle = await screen.findByRole("switch", { name: i18next.t("servers:edit_server_idle") });
    expect(screen.getByRole("combobox", { name: i18next.t("servers:settings_idle_after") })).toBeTruthy();
    expect(screen.queryByRole("region", bar)).toBeNull();

    await userEvent.click(idle);
    expect(screen.queryByRole("combobox", { name: i18next.t("servers:settings_idle_after") })).toBeNull();
    await userEvent.click(within(screen.getByRole("region", bar)).getByRole("button", { name: i18next.t("servers:edit_server_submit") }));
    expect(calls.patchServer).toHaveBeenCalledExactlyOnceWith("survival", { idleStopSeconds: 0 });
  });

  it("puts every field back and hides the bar when the changes are discarded", async () => {
    calls.status.mockResolvedValue(status({ phase: "Stopped", desiredState: "Stopped", memory: "4Gi", cpu: "2" }));
    renderConsole("/servers/survival/settings");
    const cpu = (await screen.findByLabelText("CPU Limit")) as HTMLInputElement;
    await userEvent.clear(cpu);
    await userEvent.type(cpu, "500m");
    const bar = screen.getByRole("region", { name: i18next.t("servers:settings_save_bar") });
    await userEvent.click(within(bar).getByRole("button", { name: i18next.t("servers:settings_discard") }));
    expect(cpu.value).toBe("2");
    expect(screen.queryByRole("region", { name: i18next.t("servers:settings_save_bar") })).toBeNull();
    expect(calls.patchServer).not.toHaveBeenCalled();
  });
});

describe("ServerConsole doorways", () => {
  it("links to the server's scheduled tasks from the section tabs while it is stopped", async () => {
    calls.status.mockResolvedValue(status({ phase: "Stopped", desiredState: "Stopped" }));
    renderConsole();

    const tabs = within(await screen.findByRole("navigation", { name: "Server sections" }));
    expect(tabs.getByRole("link", { name: "Schedules" }).getAttribute("href")).toBe("/servers/survival/schedules");
  });
});

describe("ServerConsole saved logs", () => {
  afterEach(() => vi.useRealTimers());

  it.each([
    ["Stopped", "Stopped", false, true],
    ["Failed", "Stopped", false, true],
    ["Running", "Stopped", false, false],
    ["Starting", "Stopped", false, false],
    ["Stopping", "Stopped", false, false],
    ["Stopped", "Running", false, false],
    ["Stopped", "Stopped", true, false],
    ["Failed", "Running", false, false],
  ])("gates saved logs for phase %s, desired %s and readiness %s", async (phase, desiredState, ready, expected) => {
    calls.status.mockResolvedValue(status({ phase, desiredState, ready }));
    renderConsole();
    await screen.findByRole("heading", { name: "survival" });
    const region = { name: i18next.t("servers:log_history_title") };
    if (expected) {
      expect(await screen.findByRole("region", region)).toBeTruthy();
      expect(calls.serverConsoleHistory).toHaveBeenCalledExactlyOnceWith("survival", undefined);
      expect(screen.queryByRole("textbox")).toBeNull();
    } else {
      expect(screen.queryByRole("region", region)).toBeNull();
      expect(calls.serverConsoleHistory).not.toHaveBeenCalled();
    }
  });

  it.each(["admin", "owner", "viewer"])("permits saved log reads only for a managing %s", async (role) => {
    tier.isAdmin = role === "admin";
    calls.myServers.mockResolvedValue([{ name: "survival", owned: role === "owner" }]);
    calls.status.mockResolvedValue(status({ phase: "Stopped", desiredState: "Stopped" }));
    renderConsole();
    await screen.findByRole("heading", { name: "survival" });
    if (role === "viewer") {
      await waitFor(() => expect(calls.myServers).toHaveBeenCalled());
      expect(calls.serverConsoleHistory).not.toHaveBeenCalled();
    } else {
      await screen.findByRole("region", { name: i18next.t("servers:log_history_title") });
      expect(calls.serverConsoleHistory).toHaveBeenCalledExactlyOnceWith("survival", undefined);
    }
  });

  it("does not poll saved logs and ignores a pending response after the server starts", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let resolve!: (page: { content: string; content_sha256: string; has_more: boolean; byte_limited: boolean }) => void;
    calls.serverConsoleHistory.mockImplementation(() => new Promise((done) => { resolve = done; }));
    calls.status.mockResolvedValue(status({ phase: "Stopped", desiredState: "Stopped" }));
    renderConsole();
    await screen.findByRole("region", { name: i18next.t("servers:log_history_title") });
    await act(() => vi.advanceTimersByTimeAsync(STATUS_POLL_SLOW_MS * 3));
    expect(calls.serverConsoleHistory).toHaveBeenCalledTimes(1);
    calls.status.mockResolvedValue(status({ phase: "Running", desiredState: "Running", ready: true }));
    await act(() => vi.advanceTimersByTimeAsync(STATUS_POLL_SLOW_MS));
    expect(await screen.findByTestId("log-stream")).toBeTruthy();
    await act(async () => { resolve({ content: btoa("late stopped log\n"), content_sha256: "a".repeat(64), has_more: false, byte_limited: false }); });
    expect(screen.queryByText("late stopped log")).toBeNull();
    expect(screen.queryByRole("region", { name: i18next.t("servers:log_history_title") })).toBeNull();
  });

  it("removes saved log access when cached server status becomes stale", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    calls.status.mockResolvedValue(status({ phase: "Stopped", desiredState: "Stopped" }));
    renderConsole();
    await screen.findByRole("region", { name: i18next.t("servers:log_history_title") });
    calls.status.mockRejectedValue({ code: "upstream", status: 503 });
    await act(() => vi.advanceTimersByTimeAsync(STATUS_POLL_SLOW_MS));
    await screen.findByText(/Cannot confirm the current server state/);
    expect(screen.queryByRole("region", { name: i18next.t("servers:log_history_title") })).toBeNull();
    expect(calls.serverConsoleHistory).toHaveBeenCalledTimes(1);
  });
});

describe("ServerConsole following the server", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  const advance = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));

  it("picks up a server woken elsewhere without a reload", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    calls.status.mockResolvedValue(status({ phase: "Stopped", desiredState: "Stopped" }));
    renderConsole();
    expect(await screen.findByRole("region", { name: i18next.t("servers:log_history_title") })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Wake" })).toBeTruthy();

    // Nothing is due, so it rereads at the slow pace.
    calls.status.mockResolvedValue(status({ phase: "Running", desiredState: "Running", ready: true }));
    await advance(STATUS_POLL_SLOW_MS - 1_000);
    expect(calls.status).toHaveBeenCalledTimes(1);
    await advance(1_000);
    expect(await screen.findByTestId("log-stream")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Stop" })).toBeTruthy();
    expect(screen.queryByRole("region", { name: i18next.t("servers:log_history_title") })).toBeNull();
  });

  it("shows a wake at once and rereads fast until the pod is up", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    calls.status.mockResolvedValue(status({ phase: "Stopped", desiredState: "Running" }));
    renderConsole();
    expect(await screen.findByText("Server is starting")).toBeTruthy();
    expect(screen.getByText("Starting")).toBeTruthy();
    expect(screen.queryByText("Stopped")).toBeNull();
    // Already asked to run: a second Wake would only be refused; Stop is the way out.
    expect(screen.queryByRole("button", { name: "Wake" })).toBeNull();
    expect(screen.getByRole("button", { name: "Stop" })).toBeTruthy();

    calls.status.mockResolvedValue(status({ phase: "Starting", desiredState: "Running" }));
    await advance(STATUS_POLL_FAST_MS);
    expect(calls.status).toHaveBeenCalledTimes(2);
    expect(await screen.findByTestId("log-stream")).toBeTruthy();
  });

  it("keeps the console when a reread fails, and says the status may be old", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    calls.status.mockResolvedValue(status({ phase: "Running", desiredState: "Running", ready: true }));
    renderConsole();
    expect(await screen.findByTestId("log-stream")).toBeTruthy();

    calls.status.mockRejectedValue({ status: 409, code: "test_failure", message: "status backend down" });
    await advance(STATUS_POLL_SLOW_MS);
    await waitFor(() => expect(screen.getByText(/Cannot confirm the current server state/)).toBeTruthy());
    expect(screen.getByRole("alert").textContent).toContain("status backend down");
    expect(screen.getByText(i18next.t("servers:diag_technical_details"))).toBeTruthy();
    expect(screen.getByTestId("log-stream")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Stop" })).toBeNull();
  });
});

describe("ServerConsole retirement", () => {
  const stopped = (over: Record<string, unknown> = {}) => status({ phase: "Stopped", desiredState: "Stopped", ...over });
  const mine = (owned: boolean) => [
    { name: "survival", subdomain: "survival", owned, claimable: false, playersOnline: 0, playersMax: 20 },
  ];
  const giveUp = () => screen.queryByRole("button", { name: "Give up" });
  const del = () => screen.queryByRole("button", { name: "Delete" });

  it("offers the owner a give-up and no deletion", async () => {
    tier.isAdmin = false;
    calls.myServers.mockResolvedValue(mine(true));
    calls.status.mockResolvedValue(stopped());
    renderConsole("/servers/survival/settings");

    expect(await screen.findByRole("button", { name: "Give up" })).toBeTruthy();
    expect(del()).toBeNull();
  });

  it("offers an admin both", async () => {
    calls.status.mockResolvedValue(stopped());
    renderConsole("/servers/survival/settings");

    expect(await screen.findByRole("button", { name: "Delete" })).toBeTruthy();
    expect(giveUp()).toBeTruthy();
  });

  it("offers someone who does not own it neither", async () => {
    tier.isAdmin = false;
    calls.myServers.mockResolvedValue(mine(false));
    calls.status.mockResolvedValue(stopped());
    renderConsole("/servers/survival/settings");

    await screen.findByRole("navigation", { name: "Server sections" });
    await waitFor(() => expect(calls.myServers).toHaveBeenCalled());
    expect(giveUp()).toBeNull();
  });

  it("offers nothing for a system server", async () => {
    calls.status.mockResolvedValue(stopped({ reaperExempt: true }));
    renderConsole("/servers/survival/settings");

    expect(await screen.findByRole("region", { name: i18next.t("servers:settings_section_general") })).toBeTruthy();
    expect(giveUp()).toBeNull();
    expect(del()).toBeNull();
  });

  it("shows a pending give-up and the way back in place of the card and the wake", async () => {
    tier.isAdmin = false;
    calls.myServers.mockResolvedValue(mine(true));
    calls.status.mockResolvedValue(stopped({ retiring: { requested_at: new Date().toISOString(), delete: false } }));
    renderConsole();

    expect(await screen.findByText("Server pending reclamation")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Cancel request" })).toBeTruthy();
    expect(screen.getByText("Given up")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Wake" })).toBeNull();
    await userEvent.click(screen.getByRole("link", { name: "Settings" }));
    await screen.findByRole("region", { name: i18next.t("servers:settings_section_general") });
    expect(giveUp()).toBeNull();
  });
});

describe("ServerConsole command line", () => {
  const HISTORY = commandHistoryKey("admin-1", "survival");

  beforeEach(() => {
    calls.status.mockResolvedValue(status({ phase: "Running", desiredState: "Running", ready: true }));
    calls.sendCommand.mockResolvedValue({ name: "survival", output: "", transport: "stdin" });
    sessionStorage.clear();
  });
  afterEach(() => vi.useRealTimers());

  async function commandLine() {
    renderConsole();
    return (await screen.findByRole("textbox", { name: "Server command" })) as HTMLInputElement;
  }

  const log = () => screen.getByTestId("log-stream");

  it("sends the typed command, trimmed, and echoes it into the log where the server's output follows", async () => {
    const user = userEvent.setup();
    const box = await commandLine();

    await user.type(box, "  list  {Enter}");

    expect(calls.sendCommand).toHaveBeenCalledExactlyOnceWith("survival", "list");
    expect(within(log()).getByText("> list")).toBeTruthy();
    await waitFor(() => expect(box.value).toBe(""));
    expect(screen.queryByText(i18next.t("servers:command_sent_stdin"))).toBeNull();
  });

  it("puts an RCON fallback reply into the log one line per command", async () => {
    calls.sendCommand.mockResolvedValue({ name: "survival", transport: "rcon", output: "/advancement (grant|revoke)/attribute <target>" });
    const box = await commandLine();
    await userEvent.type(box, "help{Enter}");
    expect(await within(log()).findByText("/attribute <target>")).toBeTruthy();
    expect(within(log()).getAllByText(/./).map((line) => line.textContent)).toEqual(["> help", "/advancement (grant|revoke)", "/attribute <target>"]);
  });

  it("renders Minecraft and ANSI formatting in a reply shown without a log, without interpreting markup", async () => {
    calls.status.mockResolvedValue(status({ phase: "Starting", desiredState: "Running", ready: false, startup: { stage: "booting", logsAvailable: false } }));
    calls.sendCommand.mockResolvedValue({ name: "survival", transport: "rcon", output: "§eHelp: §fIndex §lBold§r\n§x§1§2§3§4§5§6Hex\n\x1b[31m<b>unsafe</b>\x1b[0m" });
    const box = await commandLine();
    await userEvent.type(box, "help{Enter}");
    const help = await screen.findByText("Help:");
    expect(help.style.color).toBe("rgb(255, 255, 85)");
    expect(screen.getByText("Index").style.color).toBe("rgb(255, 255, 255)");
    expect(screen.getByText("Bold").style.fontWeight).toBe("700");
    expect(screen.getByText("Hex").style.color).toBe("rgb(18, 52, 86)");
    const unsafe = screen.getByText("<b>unsafe</b>");
    expect(unsafe.style.color).toBe("rgb(205, 49, 49)");
    expect(unsafe.closest("pre")?.querySelector("b")).toBeNull();
    expect(unsafe.closest("pre")?.textContent).not.toMatch(/§|\x1b/);
  });

  it("sends nothing for a blank line", async () => {
    const user = userEvent.setup();
    const box = await commandLine();

    await user.type(box, "   {Enter}");

    expect(calls.sendCommand).not.toHaveBeenCalled();
  });

  it("says why a command failed", async () => {
    const refusal = { status: 503, code: "rcon_unavailable", message: "rcon: connection refused" };
    calls.sendCommand.mockRejectedValue(refusal);
    const user = userEvent.setup();
    const box = await commandLine();

    await user.type(box, "list{Enter}");

    expect(await screen.findByText(humanizeError(refusal))).toBeTruthy();
    expect(box.value).toBe("list");
  });

  it.each([
    ["Starting", "Running", false, true],
    ["Running", "Running", false, true],
    ["Running", "Running", true, true],
    ["Running", "Stopped", true, false],
    ["Stopped", "Running", false, false],
    ["Stopped", "Stopped", false, false],
    ["Stopping", "Running", false, false],
    ["Failed", "Running", false, false],
  ])("gates input for phase %s, desired %s and readiness %s", async (phase, desiredState, ready, expected) => {
    calls.status.mockResolvedValue(status({ phase, desiredState, ready, startup: phase === "Starting" ? { stage: "scheduling", logsAvailable: false } : undefined }));
    renderConsole();
    await screen.findByRole("heading", { name: "survival" });
    if (expected) expect(await screen.findByRole("textbox", { name: "Server command" })).toBeTruthy();
    else expect(screen.queryByRole("textbox", { name: "Server command" })).toBeNull();
    expect(calls.sendCommand).not.toHaveBeenCalled();
  });

  it.each(["admin", "owner", "viewer"])("allows command input only for a managing %s", async (role) => {
    tier.isAdmin = role === "admin";
    calls.myServers.mockResolvedValue([{ name: "survival", owned: role === "owner" }]);
    renderConsole();
    await screen.findByRole("heading", { name: "survival" });
    if (role === "viewer") {
      await waitFor(() => expect(calls.myServers).toHaveBeenCalled());
      expect(screen.queryByRole("textbox", { name: "Server command" })).toBeNull();
      expect(calls.sendCommand).not.toHaveBeenCalled();
    } else expect(await screen.findByRole("textbox", { name: "Server command" })).toBeTruthy();
  });

  it("submits during startup before logs are available and reports stdin submission without claiming a reply", async () => {
    calls.status.mockResolvedValue(status({ phase: "Starting", desiredState: "Running", ready: false, startup: { stage: "booting", logsAvailable: false } }));
    calls.sendCommand.mockResolvedValue({ name: "survival", output: "", transport: "stdin" });
    const box = await commandLine();
    expect(screen.getByText(i18next.t("servers:console_waiting_logs"))).toBeTruthy();
    await userEvent.type(box, "say starting");
    await userEvent.click(screen.getByRole("button", { name: i18next.t("servers:command_send") }));
    expect(await screen.findByText(i18next.t("servers:command_sent_stdin"))).toBeTruthy();
    expect(box.value).toBe("");
    expect(calls.sendCommand).toHaveBeenCalledExactlyOnceWith("survival", "say starting");
  });

  it("keeps an uncertain command visible and never resends it during status polling", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    calls.sendCommand.mockRejectedValue({ status: 502, code: "command_outcome_unknown", message: "the command may have executed" });
    const box = await commandLine();
    fireEvent.change(box, { target: { value: "say uncertain" } });
    fireEvent.keyDown(box, { key: "Enter" });
    expect((await screen.findByRole("alert")).textContent).toBe(i18next.t("errors:command_outcome_unknown"));
    expect(box.value).toBe("say uncertain");
    expect(screen.getByText(/^> say uncertain/)).toBeTruthy();
    await act(() => vi.advanceTimersByTimeAsync(STATUS_POLL_SLOW_MS * 2));
    expect(calls.sendCommand).toHaveBeenCalledExactlyOnceWith("survival", "say uncertain");
    expect(screen.queryByText(i18next.t("servers:command_sent_stdin"))).toBeNull();
  });

  it("keeps the pending command visible and refuses simultaneous or auto-repeated submissions", async () => {
    let resolve!: (result: ConsoleCommandResult) => void;
    calls.sendCommand.mockImplementation(() => new Promise<ConsoleCommandResult>((done) => { resolve = done; }));
    const box = await commandLine();
    fireEvent.change(box, { target: { value: "list" } });
    fireEvent.keyDown(box, { key: "Enter", repeat: true });
    expect(calls.sendCommand).not.toHaveBeenCalled();
    fireEvent.keyDown(box, { key: "Enter" });
    fireEvent.keyDown(box, { key: "Enter" });
    fireEvent.click(screen.getByRole("button", { name: i18next.t("servers:command_send") }));
    expect(calls.sendCommand).toHaveBeenCalledTimes(1);
    expect(box.value).toBe("list");
    expect(box.disabled).toBe(true);
    expect(within(log()).getByText("> list")).toBeTruthy();
    await act(async () => { resolve({ name: "survival", output: "Reply", transport: "rcon" }); });
    expect(await within(log()).findByText("Reply")).toBeTruthy();
    expect(box.disabled).toBe(false);
    expect(box.value).toBe("");
  });

  it("removes input when status becomes stale and ignores a pending reply", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let resolve!: (result: ConsoleCommandResult) => void;
    calls.sendCommand.mockImplementation(() => new Promise<ConsoleCommandResult>((done) => { resolve = done; }));
    const box = await commandLine();
    fireEvent.change(box, { target: { value: "list" } });
    fireEvent.keyDown(box, { key: "Enter" });
    calls.status.mockRejectedValue({ code: "upstream_unavailable", status: 503 });
    await act(() => vi.advanceTimersByTimeAsync(STATUS_POLL_SLOW_MS));
    await screen.findByText(/Cannot confirm the current server state/);
    expect(screen.queryByRole("textbox", { name: "Server command" })).toBeNull();
    await act(async () => { resolve({ name: "survival", output: "Stale reply", transport: "rcon" }); });
    expect(screen.queryByText("Stale reply")).toBeNull();
    expect(calls.sendCommand).toHaveBeenCalledTimes(1);
  });

  it("keeps late command replies out of the saved-log mode after a stop", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let resolve!: (result: ConsoleCommandResult) => void;
    calls.sendCommand.mockImplementation(() => new Promise<ConsoleCommandResult>((done) => { resolve = done; }));
    const box = await commandLine();
    fireEvent.change(box, { target: { value: "list" } });
    fireEvent.keyDown(box, { key: "Enter" });
    calls.status.mockResolvedValue(status({ phase: "Stopped", desiredState: "Stopped", ready: false }));
    await act(() => vi.advanceTimersByTimeAsync(STATUS_POLL_SLOW_MS));
    expect(await screen.findByRole("region", { name: i18next.t("servers:log_history_title") })).toBeTruthy();
    expect(screen.queryByRole("textbox", { name: "Server command" })).toBeNull();
    await act(async () => { resolve({ name: "survival", output: "Late live reply", transport: "rcon" }); });
    expect(screen.queryByText("Late live reply")).toBeNull();
  });

  it("does not move an in-flight command or its result to another server", async () => {
    let resolve!: (result: ConsoleCommandResult) => void;
    calls.status.mockImplementation((name: string) => Promise.resolve(status({ name, phase: "Running", desiredState: "Running", ready: true })));
    calls.sendCommand.mockImplementation(() => new Promise<ConsoleCommandResult>((done) => { resolve = done; }));
    render(<MemoryRouter initialEntries={["/servers/survival"]}>
      <Link to="/servers/second">Switch server</Link>
      <Routes>{serverRoutes}</Routes>
    </MemoryRouter>);
    const first = await screen.findByRole("textbox", { name: "Server command" });
    fireEvent.change(first, { target: { value: "say old server" } });
    fireEvent.keyDown(first, { key: "Enter" });
    await userEvent.click(screen.getByRole("link", { name: "Switch server" }));
    await screen.findByRole("heading", { name: "second" });
    const second = await screen.findByRole("textbox", { name: "Server command" });
    expect(second).toHaveProperty("value", "");
    await act(async () => { resolve({ name: "survival", output: "First server reply", transport: "rcon" }); });
    expect(screen.queryByText("First server reply")).toBeNull();
    expect(calls.sendCommand).toHaveBeenCalledExactlyOnceWith("survival", "say old server");
  });

  it("sends nothing on the Enter that picks an input-method candidate", async () => {
    const box = await commandLine();

    fireEvent.compositionStart(box);
    fireEvent.change(box, { target: { value: "你好" } });
    fireEvent.keyDown(box, { key: "Enter" });
    expect(calls.sendCommand).not.toHaveBeenCalled();

    fireEvent.compositionEnd(box);
    fireEvent.keyDown(box, { key: "Enter" });
    await waitFor(() => expect(calls.sendCommand).toHaveBeenCalledExactlyOnceWith("survival", "你好"));
  });

  it("walks the history with Up and Down, and brings back the line being typed", async () => {
    sessionStorage.setItem(HISTORY, JSON.stringify(["say hi", "list"]));
    const user = userEvent.setup();
    const box = await commandLine();

    await user.type(box, "tim");
    const seen: string[] = [];
    for (const key of ["{ArrowUp}", "{ArrowUp}", "{ArrowUp}", "{ArrowDown}", "{ArrowDown}", "{ArrowDown}"]) {
      await user.keyboard(key);
      seen.push(box.value);
    }

    expect(seen).toEqual(["list", "say hi", "say hi", "list", "tim", "tim"]);
  });

  it("leaves a fresh line alone on Down", async () => {
    sessionStorage.setItem(HISTORY, JSON.stringify(["say hi", "list"]));
    const user = userEvent.setup();
    const box = await commandLine();

    await user.keyboard("{ArrowDown}");

    expect(box.value).toBe("");
  });

  it("keeps each server's last 50 commands across visits, without repeats in a row", async () => {
    sessionStorage.setItem(HISTORY, JSON.stringify(Array.from({ length: 50 }, (_, i) => `cmd ${i}`)));
    const user = userEvent.setup();
    const box = await commandLine();

    await user.type(box, "list{Enter}");
    await waitFor(() => expect(calls.sendCommand).toHaveBeenCalledTimes(1));
    await user.type(box, "list{Enter}");
    await waitFor(() => expect(calls.sendCommand).toHaveBeenCalledTimes(2));

    const kept = JSON.parse(sessionStorage.getItem(HISTORY) ?? "[]") as string[];
    expect(kept).toHaveLength(50);
    expect(kept[0]).toBe("cmd 1");
    expect(kept.slice(-2)).toEqual(["cmd 49", "list"]);
  });
});

describe("startup diagnostics and stale state", () => {
  it("shows a crashed container even while the operator phase still says Starting", async () => {
    calls.status.mockResolvedValue(status({ phase: "Starting", desiredState: "Running", startup: { stage: "failed", reason: "OOMKilled", message: "Container minecraft exited with code 137", logsAvailable: false } }));
    renderConsole();
    expect(await screen.findByText("Startup issue")).toBeTruthy();
    expect(screen.getByText(/OOMKilled.*137/)).toBeTruthy();
    expect(screen.queryByText("Starting", { exact: true })).toBeNull();
    expect(screen.getByText(i18next.t("servers:console_waiting_logs"))).toBeTruthy();
  });
  it("explains scheduling failure before logs exist", async () => {
    calls.status.mockResolvedValue(status({ phase: "Starting", desiredState: "Running", startup: { stage: "scheduling", reason: "Unschedulable", message: "0/1 nodes: Insufficient memory", startedAt: new Date().toISOString(), logsAvailable: false } }));
    renderConsole();
    expect(await screen.findByText("Waiting for resources and scheduling")).toBeTruthy();
    expect(screen.getByText(/Insufficient schedulable memory/)).toBeTruthy();
    expect(screen.queryByTestId("log-stream")).toBeNull();
  });
  it("does not claim a live startup state when the API is unavailable, and recovers automatically", async () => {
    calls.status.mockResolvedValue(status({ phase: "Starting", desiredState: "Running", startup: { stage: "booting", logsAvailable: true } }));
    vi.useFakeTimers({ shouldAdvanceTime: true });
    renderConsole();
    await screen.findByText("Starting Minecraft and checking readiness");
    try {
      calls.status.mockRejectedValue({ status: 0, code: "network_error", message: "backend unavailable" });
      await act(async () => vi.advanceTimersByTimeAsync(STATUS_POLL_FAST_MS));
      expect(screen.getByText("Status unavailable")).toBeTruthy();
      expect(screen.getByRole("alert").textContent).toContain("Last successful read");
      expect(screen.queryByText("Starting Minecraft and checking readiness")).toBeNull();
      expect(screen.getByTestId("log-stream")).toBeTruthy();
      expect(screen.queryByRole("button", { name: /^Stop/ })).toBeNull();
      calls.status.mockResolvedValue(status({ phase: "Running", ready: true, desiredState: "Running" }));
      await act(async () => vi.advanceTimersByTimeAsync(STATUS_POLL_FAST_MS));
      expect(screen.queryByText("Status unavailable")).toBeNull();
      expect(screen.getByTestId("log-stream")).toBeTruthy();
    } finally { vi.useRealTimers(); }
  });
});

describe("ServerConsole crashes and host restarts", () => {
  const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString();

  it("explains a server stopped for crashing too often, with the latest cause", async () => {
    calls.status.mockResolvedValue(status({
      phase: "Stopped", desiredState: "Stopped", maxCrashRestarts: 3, crashStopped: true,
      autoStop: { reason: "CrashLimit", at: ago(5) },
      lastCrash: { at: ago(5), reason: "OOMKilled", exitCode: 137 },
    }));
    renderConsole();

    const notice = await screen.findByRole("status", { name: "The server kept crashing and is no longer restarted" });
    expect(within(notice).getByText(/limit of 3 restarts/)).toBeTruthy();
    expect(within(notice).getByText(/Out of memory; the process was killed/)).toBeTruthy();
    expect(within(notice).getByText(/Players joining do not wake this server/)).toBeTruthy();
  });

  it("explains a server held back after a host restart", async () => {
    calls.status.mockResolvedValue(status({
      phase: "Stopped", desiredState: "Stopped", autoStop: { reason: "HostRestarted", at: ago(60) },
    }));
    renderConsole();

    const notice = await screen.findByRole("status", { name: "The server did not resume after a host restart" });
    expect(within(notice).getByText(/resuming after a host restart turned off/)).toBeTruthy();
  });

  it("says nothing about an idle stop or a stop that was started again", async () => {
    calls.status.mockResolvedValue(status({ phase: "Stopped", desiredState: "Stopped", autoStop: { reason: "Idle", at: ago(3) } }));
    renderConsole();
    await screen.findByRole("link", { name: "Console" });
    expect(screen.queryByRole("status", { name: /crash|host restart/ })).toBeNull();
  });

  it("counts recent crashes of a server that is running again", async () => {
    calls.status.mockResolvedValue(status({
      phase: "Running", desiredState: "Running", ready: true, restartOnCrash: true, maxCrashRestarts: 3,
      recentCrashes: 2, lastCrash: { at: ago(2), reason: "Error", exitCode: 1 },
    }));
    renderConsole();

    expect(await screen.findByText(/Crashed 2 times in a row within the last hour and was restarted each time \(limit 3\)/)).toBeTruthy();
    expect(screen.getByText(/exit code 1/)).toBeTruthy();
  });

  it("lists the latest events, newest first", async () => {
    calls.status.mockResolvedValue(status({
      phase: "Running", desiredState: "Running", ready: true,
      events: [
        { seq: 1, type: "HostRestarted", at: ago(90) },
        { seq: 2, type: "Started", at: ago(88) },
        { seq: 3, type: "Crashed", at: ago(10), reason: "Error", exitCode: 1, crashes: 1, limit: 3 },
      ],
    }));
    renderConsole("/servers/survival/monitor");

    const list = within(await screen.findByRole("region", { name: "Activity" })).getAllByRole("listitem");
    expect(list.map((li) => li.textContent)).toEqual([
      expect.stringContaining("The process exited unexpectedly (exit code 1); restarted (crash 1 in a row, limit 3)"),
      expect.stringContaining("Server started"),
      expect.stringContaining("The host restarted; the server resumed"),
    ]);
  });

  it("renders status-only view without log stream or command input for readonly access on a protected server", async () => {
    calls.status.mockResolvedValue(status({
      phase: "Running",
      desiredState: "Running",
      ready: true,
      protected: true,
      accessRole: "readonly",
      cpu: "2",
      cpuMilli: 500,
      memory: "4Gi",
      memoryBytes: 2 * 1024 ** 3,
      disk: { usedBytes: 512 * 1024 ** 2, limitBytes: 10 * 1024 ** 3, sampledAt: ago(1), stale: false },
      playersOnline: 4,
      playersMax: 20,
    }));
    renderConsole();

    expect(await screen.findByText(i18next.t("servers:protected_readonly_title"))).toBeTruthy();
    expect(screen.getByText(i18next.t("servers:readonly_console_title"))).toBeTruthy();
    const strip = screen.getByRole("region", { name: i18next.t("servers:telemetry_label") });
    expect(within(strip).getByText("4 / 20")).toBeTruthy();
    expect(within(strip).queryAllByRole("link")).toHaveLength(0);
    expect(screen.queryByTestId("log-stream")).toBeNull();
    expect(screen.queryByRole("textbox", { name: i18next.t("servers:command_label") })).toBeNull();
  });

  it("links telemetry strip cells to monitor and players for operable accounts", async () => {
    calls.status.mockResolvedValue(status({
      phase: "Running",
      desiredState: "Running",
      ready: true,
      cpu: "2",
      cpuMilli: 500,
      memory: "4Gi",
      memoryBytes: 2 * 1024 ** 3,
      disk: { usedBytes: 512 * 1024 ** 2, limitBytes: 10 * 1024 ** 3, sampledAt: ago(1), stale: false },
      playersOnline: 5,
      playersMax: 20,
    }));
    renderConsole();

    const strip = await screen.findByRole("region", { name: i18next.t("servers:telemetry_label") });
    const cpuLink = within(strip).getByRole("link", { name: new RegExp(i18next.t("servers:usage_cpu")) });
    expect(cpuLink.getAttribute("href")).toBe("/servers/survival/monitor");
    const playersLink = within(strip).getByRole("link", { name: new RegExp(i18next.t("servers:tab_players")) });
    expect(playersLink.getAttribute("href")).toBe("/servers/survival/players");
  });

  it.each(["manager", "operator"] as const)("gates two-layer startup action and owner-only kubectl recovery for %s", async (collabRole) => {
    tier.isAdmin = false;
    tier.isOwner = false;
    calls.myServers.mockResolvedValue([{ name: "survival", owned: false, accessRole: collabRole }]);
    calls.status.mockResolvedValue(status({
      phase: "Failed",
      desiredState: "Running",
      startup: { stage: "failed", reason: "ImagePullBackOff", message: "manifest for custom:1.0 not found", logsAvailable: false },
    }));
    renderConsole();

    expect(await screen.findByText(i18next.t("servers:diag_image_pull"))).toBeTruthy();
    expect(screen.getByText("manifest for custom:1.0 not found")).toBeTruthy();
    expect(screen.queryByText(/kubectl patch minecraftserver/)).toBeNull();
    if (collabRole === "manager") {
      expect(screen.getByRole("link", { name: i18next.t("servers:diag_open_settings") }).getAttribute("href")).toBe("/servers/survival/settings");
    } else {
      expect(screen.queryByRole("link", { name: i18next.t("servers:diag_open_settings") })).toBeNull();
    }
  });

  it("shows kubectl commands inside failed startup details only for Platform Owner", async () => {
    tier.isAdmin = true;
    tier.isOwner = true;
    calls.status.mockResolvedValue(status({
      phase: "Failed",
      desiredState: "Running",
      startup: { stage: "failed", reason: "CrashLoopBackOff", message: "back-off 10s restarting failed container", logsAvailable: false },
    }));
    renderConsole();

    expect(await screen.findByText(i18next.t("servers:diag_crash_loop"))).toBeTruthy();
    expect(screen.getByText(/kubectl patch minecraftserver survival/)).toBeTruthy();
  });

  it("offers a Files shortcut on DiskFull stops only for managing roles", async () => {
    tier.isAdmin = false;
    calls.myServers.mockResolvedValue([{ name: "survival", owned: false, accessRole: "manager" }]);
    calls.status.mockResolvedValue(status({
      phase: "Stopped",
      desiredState: "Stopped",
      diskFull: true,
      autoStop: { reason: "DiskFull", at: ago(15) },
    }));
    renderConsole();

    expect((await screen.findByRole("link", { name: i18next.t("servers:diag_open_files") })).getAttribute("href")).toBe("/servers/survival/files");
    expect(screen.getByText(i18next.t("servers:diag_technical_details"))).toBeTruthy();
  });
});
