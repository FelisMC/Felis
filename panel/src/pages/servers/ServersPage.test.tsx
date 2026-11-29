// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach, beforeAll, afterEach } from "vitest";
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import i18next from "i18next";
import { MemoryRouter } from "react-router-dom";
import { ToastProvider } from "@/components/Toaster";
import type { FleetServer, MyServerView } from "@/lib/types";
import { ServersPage } from "./ServersPage";

const tier = vi.hoisted(() => ({ isAdmin: true, identity: { email: "admin@example.test" } }));
const calls = vi.hoisted(() => ({
  fleet: vi.fn(),
  myServers: vi.fn(),
  nodes: vi.fn(),
  wake: vi.fn(),
  stop: vi.fn(),
  restart: vi.fn(),
}));
const runtime = vi.hoisted(() => ({ distributed: false }));

vi.mock("@/lib/tier", () => ({ useTier: () => tier }));
vi.mock("@/lib/config", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/config")>();
  return {
    ...actual,
    loadConfig: () => Promise.resolve({ apiBase: "/api/v1", rootDomain: "example.test", gamePort: 25570, distributed: runtime.distributed }),
  };
});
vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { ...actual.api, ...calls } };
});

function row(name: string, over: Partial<FleetServer>): FleetServer {
  return {
    name,
    subdomain: name,
    phase: "Stopped",
    ready: false,
    playersOnline: 0,
    playersMax: 20,
    owned: false,
    claimable: false,
    ...over,
  } as FleetServer;
}

// The desktop table row of one server (the phone cards render the same data).
async function tableRow(name: string) {
  const table = await screen.findByRole("table");
  const cell = within(table).getByText(name);
  const tr = cell.closest("tr");
  if (!tr) throw new Error(`no row for ${name}`);
  return within(tr);
}

// Radix Select opens with pointer capture and scrolls the picked item into view,
// neither of which jsdom implements.
beforeAll(() => {
  Element.prototype.hasPointerCapture ??= () => false;
  Element.prototype.releasePointerCapture ??= () => {};
  Element.prototype.scrollIntoView ??= () => {};
});

// The labels of the desktop table's rows, top to bottom.
async function tableOrder() {
  const table = await screen.findByRole("table");
  return within(table)
    .getAllByRole("row")
    .slice(1)
    .map((tr) => tr.querySelector("td span.font-medium")?.textContent);
}

function renderPage() {
  render(
    <ToastProvider>
      <MemoryRouter>
        <ServersPage />
      </MemoryRouter>
    </ToastProvider>,
  );
  return userEvent.setup();
}

const t = (key: string, options: Record<string, string | number> = {}) => i18next.t(key, options);

async function sortBy(user: ReturnType<typeof userEvent.setup>, option: string) {
  await user.click(screen.getByRole("combobox", { name: "Sort order" }));
  await user.click(await screen.findByRole("option", { name: option }));
}

beforeEach(() => {
  localStorage.removeItem("felis-servers-page-size");
  tier.isAdmin = true;
  runtime.distributed = false;
  calls.nodes.mockReset();
  calls.fleet.mockReset();
  calls.myServers.mockReset();
  calls.wake.mockReset();
  calls.stop.mockReset();
  calls.restart.mockReset();
});

describe("ServersPage fleet ownership", () => {
  it.each([true, false])("uses the public disk restriction to disable waking from the list (admin=%s)", async (isAdmin) => {
    tier.isAdmin = isAdmin;
    calls.fleet.mockResolvedValue([row("survival", { owned: true, diskFull: true })]);
    calls.myServers.mockResolvedValue([
      { name: "survival", subdomain: "survival", owned: true, claimable: false, phase: "Stopped", playersOnline: 0, playersMax: 20, diskFull: true },
    ] satisfies MyServerView[]);
    renderPage();
    const server = await tableRow("survival");
    expect(server.getByRole("button", { name: "Wake" })).toHaveProperty("disabled", true);
  });
  it("shows CPU against its limit and memory usage in desktop columns", async () => {
    calls.fleet.mockResolvedValue([row("survival", { phase: "Running", owned: true, cpu: "2", memory: "2Gi", cpuMilli: 500, memoryBytes: 512 * 1024 ** 2 })]);
    renderPage();
    const server = await tableRow("survival");
    expect(server.getByText("25.0%")).toBeTruthy();
    expect(server.getByText("512 MiB / 2.0 GiB")).toBeTruthy();
  });
  it("trusts the server's ownership and claim flags over the owner text", async () => {
    calls.fleet.mockResolvedValue([
      // The caller has no email: its own server shows the username, which never
      // equals identity.email, yet the row is still marked as the caller's.
      row("survival", { owner: "steve-mc", owned: true }),
      row("creative", { owner: "alice@example.test" }),
      row("skyblock", { claimable: true }),
    ]);
    render(
      <MemoryRouter>
        <ServersPage />
      </MemoryRouter>,
    );

    const survival = await tableRow("survival");
    expect(survival.getByText("You")).toBeTruthy();
    expect(survival.getByText("steve-mc")).toBeTruthy();
    expect(survival.queryByRole("button", { name: /Claim/ })).toBeNull();

    const creative = await tableRow("creative");
    expect(creative.queryByText("You")).toBeNull();
    expect(creative.queryByRole("button", { name: /Claim/ })).toBeNull();

    const skyblock = await tableRow("skyblock");
    expect(skyblock.getByText("Unclaimed")).toBeTruthy();
    expect(skyblock.getByRole("button", { name: /Claim/ })).toBeTruthy();
  });

  it("offers a player only the claim on a server nobody owns, and an admin its wake and console too", async () => {
    tier.isAdmin = false;
    calls.myServers.mockResolvedValue([
      { name: "skyblock", subdomain: "skyblock", owned: false, claimable: true, phase: "Stopped", playersOnline: 0, playersMax: 20 },
    ] satisfies MyServerView[]);
    const { unmount } = render(
      <MemoryRouter>
        <ServersPage />
      </MemoryRouter>,
    );
    let skyblock = await tableRow("skyblock");
    const names = skyblock.getAllByRole("button").map((b) => b.getAttribute("aria-label") ?? b.textContent?.trim());
    expect(names).toEqual(["Copy address skyblock.example.test:25570", "Claim"]);
    expect(skyblock.queryByRole("link")).toBeNull();
    unmount();

    tier.isAdmin = true;
    calls.fleet.mockResolvedValue([row("skyblock", { claimable: true })]);
    render(
      <MemoryRouter>
        <ServersPage />
      </MemoryRouter>,
    );
    skyblock = await tableRow("skyblock");
    expect(skyblock.getByRole("button", { name: /Claim/ })).toBeTruthy();
    expect(skyblock.getByRole("button", { name: /Wake/ })).toHaveProperty("disabled", false);
    expect(skyblock.getByRole("link").getAttribute("href")).toBe("/servers/skyblock");
    expect(within(skyblock.getByRole("link")).getByRole("button", { name: /Console/ })).toHaveProperty("disabled", false);
  });

  it("says the owner is unknown and offers no claim when the lookup failed", async () => {
    calls.fleet.mockResolvedValue([row("survival", { ownerUnknown: true })]);
    render(
      <MemoryRouter>
        <ServersPage />
      </MemoryRouter>,
    );

    const survival = await tableRow("survival");
    expect(survival.getByText("Unknown")).toBeTruthy();
    expect(survival.queryByText("Unclaimed")).toBeNull();
    expect(survival.queryByRole("button", { name: /Claim/ })).toBeNull();
  });
});

describe("ServersPage addresses", () => {
  it("offers a player the join address to copy and no internal address", async () => {
    tier.isAdmin = false;
    const mine: MyServerView = {
      name: "survival",
      subdomain: "survival",
      owned: true,
      claimable: false,
      phase: "Running",
      playersOnline: 3,
      playersMax: 20,
    };
    calls.myServers.mockResolvedValue([mine]);
    render(
      <MemoryRouter>
        <ServersPage />
      </MemoryRouter>,
    );

    const table = await screen.findByRole("table");
    expect(within(table).queryByText("Internal address")).toBeNull();
    // The player's view has no endpoint, so a column for it could only say "Not running".
    expect(within(table).queryByText("Not running")).toBeNull();
    const survival = await tableRow("survival");
    expect(survival.getByRole("button", { name: "Copy address survival.example.test:25570" })).toBeTruthy();
    expect(survival.queryByRole("link", { name: /survival\.example\.test/ })).toBeNull();
  });

  it("keeps the proxy's internal address for admins", async () => {
    calls.fleet.mockResolvedValue([
      row("survival", { phase: "Running", ready: true, endpointAddress: "10.43.0.10:25565" }),
    ]);
    render(
      <MemoryRouter>
        <ServersPage />
      </MemoryRouter>,
    );

    const table = await screen.findByRole("table");
    expect(within(table).getByText("Internal address")).toBeTruthy();
    const survival = await tableRow("survival");
    expect(survival.getByText("10.43.0.10:25565")).toBeTruthy();
    expect(survival.getByRole("button", { name: "Copy address survival.example.test:25570" })).toBeTruthy();
  });
});

describe("ServersPage failed starts", () => {
  it("offers a failed start a retry and a stop, and tells retrying from given up", async () => {
    calls.fleet.mockResolvedValue([
      row("broken", { phase: "Failed", desiredState: "Running", startGaveUp: true, autoRestarts: 3, owned: true }),
      row("flaky", { phase: "Failed", desiredState: "Running", autoRestarts: 1, owned: true }),
    ]);
    render(
      <MemoryRouter>
        <ServersPage />
      </MemoryRouter>,
    );

    const broken = await tableRow("broken");
    expect(broken.getByText("Failed to start")).toBeTruthy();
    expect(broken.getByRole("button", { name: /Retry start/ })).toBeTruthy();
    expect(broken.getByRole("button", { name: /Stop/ })).toBeTruthy();
    expect(broken.queryByRole("button", { name: /Wake/ })).toBeNull();

    const flaky = await tableRow("flaky");
    expect(flaky.getByText("Timed out · retrying")).toBeTruthy();
    expect(flaky.getByRole("button", { name: /Retry start/ })).toBeTruthy();
  });
});

describe("ServersPage servers asked to move", () => {
  it("shows a wake or stop at once, in the badge, the button and the counts", async () => {
    calls.fleet.mockResolvedValue([
      row("survival", { phase: "Stopped", desiredState: "Running", owned: true }),
      row("creative", { phase: "Running", desiredState: "Stopped", ready: true, owned: true }),
    ]);
    render(
      <MemoryRouter>
        <ServersPage />
      </MemoryRouter>,
    );

    const survival = await tableRow("survival");
    expect(survival.getByText("Starting")).toBeTruthy();
    expect(survival.queryByText("Stopped")).toBeNull();
    // Stop stays offered: the way out of a start that never comes up.
    expect(survival.getByRole("button", { name: "Stop" })).toHaveProperty("disabled", false);

    const creative = await tableRow("creative");
    expect(creative.getByText("Stopping")).toBeTruthy();
    expect(creative.getByRole("button", { name: "Stopping…" })).toHaveProperty("disabled", true);
    expect(creative.queryByRole("button", { name: "Stop" })).toBeNull();

    // The Running card counts neither: one is not up yet, the other is going down.
    const runningCard = screen.getByText("Running", { selector: "div.mt-1" });
    expect(runningCard.previousElementSibling?.textContent).toBe("0");
  });
});

describe("ServersPage retiring servers", () => {
  it("shows a server given up or being deleted with its badge and no start", async () => {
    const requested_at = new Date().toISOString();
    calls.fleet.mockResolvedValue([
      row("survival", { owner: "steve-mc", retiring: { requested_at, delete: false } }),
      row("creative", { owner: "alice@example.test", retiring: { requested_at, delete: true } }),
      row("skyblock", { owner: "bob@example.test" }),
    ]);
    render(
      <MemoryRouter>
        <ServersPage />
      </MemoryRouter>,
    );

    const survival = await tableRow("survival");
    expect(survival.getByText("Given up")).toBeTruthy();
    expect(survival.queryByRole("button", { name: /Wake/ })).toBeNull();
    const creative = await tableRow("creative");
    expect(creative.getByText("Deleting")).toBeTruthy();
    expect(creative.queryByRole("button", { name: /Wake/ })).toBeNull();
    const skyblock = await tableRow("skyblock");
    expect(skyblock.getByRole("button", { name: /Wake/ })).toBeTruthy();
  });

  it("marks the owner's own server given up in their list", async () => {
    tier.isAdmin = false;
    calls.myServers.mockResolvedValue([
      {
        name: "survival",
        subdomain: "survival",
        owned: true,
        claimable: false,
        phase: "Stopped",
        desiredState: "Stopped",
        playersOnline: 0,
        playersMax: 20,
        retiring: { requested_at: new Date().toISOString(), delete: false },
      } satisfies MyServerView,
    ]);
    render(
      <MemoryRouter>
        <ServersPage />
      </MemoryRouter>,
    );

    const survival = await tableRow("survival");
    expect(survival.getByText("Given up")).toBeTruthy();
    expect(survival.queryByRole("button", { name: /Wake/ })).toBeNull();
  });
});

describe("ServersPage order and paging", () => {
  it("lists by name, and on request by status or by players online", async () => {
    calls.fleet.mockResolvedValue([
      row("survival", { phase: "Running", ready: true, playersOnline: 3 }),
      row("creative", { phase: "Stopped" }),
      row("skyblock", { phase: "Running", ready: true, playersOnline: 7 }),
      // Ordered by the label it shows, and counted as starting once asked to wake.
      row("lobby", { displayName: "Arcade", phase: "Stopped", desiredState: "Running" }),
      row("node-10", { phase: "Failed" }),
      row("node-2", { phase: "Failed" }),
    ]);
    const user = renderPage();

    expect(await tableOrder()).toEqual(["Arcade", "creative", "node-2", "node-10", "skyblock", "survival"]);

    await sortBy(user, "Sort by status");
    expect(await tableOrder()).toEqual(["skyblock", "survival", "Arcade", "node-2", "node-10", "creative"]);

    await sortBy(user, "Online players, descending");
    expect(await tableOrder()).toEqual(["skyblock", "survival", "Arcade", "creative", "node-2", "node-10"]);
  });

  it("leads a search with the best match and ranks equal matches by the picked order", async () => {
    calls.fleet.mockResolvedValue([
      row("my-surv", { phase: "Running", ready: true, playersOnline: 9 }),
      row("survival-b", { phase: "Running", ready: true, playersOnline: 5 }),
      row("survival-a", { phase: "Running", ready: true, playersOnline: 2 }),
    ]);
    const user = renderPage();
    await tableOrder();
    await user.type(screen.getByPlaceholderText(/Search/), "surv");

    // "surv" opens both survival names and sits inside my-surv, which ranks it below.
    expect(await tableOrder()).toEqual(["survival-a", "survival-b", "my-surv"]);
    await sortBy(user, "Online players, descending");
    expect(await tableOrder()).toEqual(["survival-b", "survival-a", "my-surv"]);
    await user.clear(screen.getByPlaceholderText(/Search/));
    expect(await tableOrder()).toEqual(["my-surv", "survival-b", "survival-a"]);
  });

  it("keeps servers that show the same label in name order", async () => {
    // The fleet comes off an informer cache, which lists in no fixed order.
    calls.fleet.mockResolvedValue([
      row("zeta", { displayName: "Survival" }),
      row("alpha", { displayName: "Survival" }),
    ]);
    renderPage();
    const table = await screen.findByRole("table");
    expect(within(table).getAllByText(/^(alpha|zeta)$/).map((e) => e.textContent)).toEqual(["alpha", "zeta"]);
  });

  it("shows ten servers to a page", async () => {
    const names = Array.from({ length: 11 }, (_, i) => `srv-${String(i + 1).padStart(2, "0")}`);
    calls.fleet.mockResolvedValue(names.map((n) => row(n, {})));
    const user = renderPage();

    expect(await tableOrder()).toEqual(names.slice(0, 10));
    expect(screen.getByText("Page 1 of 2")).toBeTruthy();
    await user.click(screen.getByRole("button", { name: /Next/ }));
    expect(await tableOrder()).toEqual(["srv-11"]);
    // A new order starts again from its first page.
    await sortBy(user, "Sort by status");
    expect(await tableOrder()).toEqual(names.slice(0, 10));
  });
});

describe("ServersPage with nothing matching", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  it("clears the search and the phase filter from the empty state", async () => {
    tier.isAdmin = false;
    const mine = (name: string): MyServerView => ({
      name,
      subdomain: name,
      owned: true,
      claimable: false,
      phase: "Running",
      playersOnline: 0,
      playersMax: 20,
    });
    calls.myServers.mockResolvedValue([mine("survival"), mine("creative")]);
    const user = renderPage();
    await tableOrder();

    const search = screen.getByPlaceholderText(/Search/) as HTMLInputElement;
    await user.type(search, "zzz");
    await user.click(screen.getByRole("combobox", { name: "Filter by phase" }));
    await user.click(await screen.findByRole("option", { name: "Stopping" }));
    expect(screen.getByText("No matching servers found.")).toBeTruthy();
    expect(screen.getByText("No server matches the current search or filter.")).toBeTruthy();

    await user.click(screen.getByRole("button", { name: "Clear filters" }));
    expect(await tableOrder()).toEqual(["creative", "survival"]);
    expect(search.value).toBe("");
    expect(screen.getByRole("combobox", { name: "Filter by phase" }).textContent).toBe("All phases");
  });

  it("starts the cleared list from its first page", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const names = Array.from({ length: 11 }, (_, i) => `srv-${String(i + 1).padStart(2, "0")}`);
    calls.fleet.mockResolvedValue(names.map((n) => row(n, { phase: "Running", ready: true })));
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    render(
      <MemoryRouter>
        <ServersPage />
      </MemoryRouter>,
    );
    await tableOrder();
    await user.click(screen.getByRole("combobox", { name: "Filter by phase" }));
    await user.click(await screen.findByRole("option", { name: "Running" }));
    await user.click(screen.getByRole("button", { name: /Next/ }));
    expect(await tableOrder()).toEqual(["srv-11"]);

    // The next reread finds every server stopped, so the filtered page empties.
    calls.fleet.mockResolvedValue(names.map((n) => row(n, {})));
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    await user.click(await screen.findByRole("button", { name: "Clear filters" }));
    expect(await tableOrder()).toEqual(names.slice(0, 10));
  });
});

describe("ServersPage refresh button", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  it("stays still and clickable through the background reread, and spins for its own click", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    calls.fleet.mockResolvedValue([row("survival", {})]);
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    render(
      <MemoryRouter>
        <ServersPage />
      </MemoryRouter>,
    );
    await tableOrder();
    const button = screen.getByRole("button", { name: "Refresh now" }) as HTMLButtonElement;
    const spinning = () => button.querySelector("svg")?.classList.contains("animate-spin");

    // The background reread hangs; the button does not show it.
    let finish: (v: FleetServer[]) => void = () => {};
    calls.fleet.mockReturnValueOnce(new Promise<FleetServer[]>((r) => (finish = r)));
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(calls.fleet).toHaveBeenCalledTimes(2);
    expect(button.disabled).toBe(false);
    expect(spinning()).toBe(false);

    calls.fleet.mockReturnValueOnce(new Promise<FleetServer[]>((r) => (finish = r)));
    await user.click(button);
    expect(calls.fleet).toHaveBeenCalledTimes(3);
    expect(button.disabled).toBe(true);
    expect(spinning()).toBe(true);

    await act(async () => finish([row("survival", {})]));
    expect(button.disabled).toBe(false);
    expect(spinning()).toBe(false);
  });
});

describe("ServersPage refresh", () => {
  it("rereads the execution nodes with the fleet from the one refresh button", async () => {
    runtime.distributed = true;
    calls.fleet.mockResolvedValue([]);
    calls.nodes.mockResolvedValue([{ name: "ctl-a", role: "controller", ready: true, approved: true, architecture: "amd64", addresses: ["192.0.2.10"] }]);
    const user = renderPage();
    expect(await screen.findByText("ctl-a")).toBeTruthy();
    expect(calls.nodes).toHaveBeenCalledTimes(1);
    await user.click(screen.getByRole("button", { name: "Refresh now" }));
    await waitFor(() => expect(calls.nodes).toHaveBeenCalledTimes(2));
  });
});

describe("ServersPage page size", () => {
  const key = "felis-servers-page-size";
  const names = Array.from({ length: 21 }, (_, i) => `srv-${String(i + 1).padStart(2, "0")}`);

  it("shows the chosen number to a page and keeps the choice for the next visit", async () => {
    calls.fleet.mockResolvedValue(names.map((n) => row(n, {})));
    const user = renderPage();
    expect(await tableOrder()).toEqual(names.slice(0, 10));
    expect(screen.getByText("Page 1 of 3")).toBeTruthy();

    await user.click(screen.getByRole("combobox", { name: t("servers:page_size_label") }));
    await user.click(await screen.findByRole("option", { name: t("servers:page_size_option", { size: 20 }) }));
    expect(await tableOrder()).toEqual(names.slice(0, 20));
    expect(screen.getByText("Page 1 of 2")).toBeTruthy();
    expect(localStorage.getItem(key)).toBe("20");

    await user.click(screen.getByRole("combobox", { name: t("servers:page_size_label") }));
    await user.click(await screen.findByRole("option", { name: t("servers:page_size_option", { size: 50 }) }));
    expect(await tableOrder()).toEqual(names);
    expect(screen.queryByText("Page 1 of 2")).toBeNull();
    expect(localStorage.getItem(key)).toBe("50");

    cleanup();
    renderPage();
    expect(await tableOrder()).toEqual(names);
  });

  it("starts at ten when the stored size is not one on offer", async () => {
    localStorage.setItem(key, "7");
    calls.fleet.mockResolvedValue(names.map((n) => row(n, {})));
    renderPage();
    expect(await tableOrder()).toEqual(names.slice(0, 10));
  });
});

describe("ServersPage tags", () => {
  const openFilter = async (user: ReturnType<typeof userEvent.setup>) => {
    await user.click(screen.getByRole("button", { name: t("servers:tags_filter_label") }));
    return screen.getByRole("group", { name: t("servers:tags_label") });
  };

  it("shows a server's tags under its name and truncates extra inline tags", async () => {
    calls.fleet.mockResolvedValue([
      row("alpha", { tags: ["PvP", "Survival", "Modded", "Skyblock"] }),
      row("bravo", {}),
    ]);
    renderPage();

    const alpha = await tableRow("alpha");
    const items = alpha.getAllByRole("listitem");
    expect(items.map((li) => li.textContent)).toEqual(["PvP", "Survival", "+2"]);
    expect(items[2]?.getAttribute("title")).toBe("Modded, Skyblock");
    expect((await tableRow("bravo")).queryByRole("listitem")).toBeNull();
  });

  it("shows only the servers that carry every selected tag, whatever the letter case", async () => {
    calls.fleet.mockResolvedValue([
      row("alpha", { tags: ["PvP", "Survival"] }),
      row("bravo", { tags: ["pvp"] }),
      row("charlie", { tags: ["Survival"] }),
      row("delta", {}),
    ]);
    const user = renderPage();
    expect(await tableOrder()).toEqual(["alpha", "bravo", "charlie", "delta"]);

    const group = await openFilter(user);
    await user.click(within(group).getByRole("button", { name: "PvP" }));
    expect(within(group).getByRole("button", { name: "PvP" }).getAttribute("aria-pressed")).toBe("true");
    expect(await tableOrder()).toEqual(["alpha", "bravo"]);

    await user.click(within(group).getByRole("button", { name: "Survival" }));
    expect(await tableOrder()).toEqual(["alpha"]);

    await user.click(screen.getByRole("button", { name: t("servers:tags_remove", { tag: "PvP" }) }));
    expect(await tableOrder()).toEqual(["alpha", "charlie"]);
  });

  it("searches tags inside the popover when many tags exist and clears the selection", async () => {
    const many = Array.from({ length: 9 }, (_, i) => `tag-${String(i + 1).padStart(2, "0")}`);
    calls.fleet.mockResolvedValue([
      row("alpha", { tags: many }),
      row("bravo", { tags: ["tag-10"] }),
    ]);
    const user = renderPage();
    expect(await tableOrder()).toEqual(["alpha", "bravo"]);

    const group = await openFilter(user);
    const search = screen.getByPlaceholderText(t("servers:tags_search_placeholder"));
    await user.type(search, "10");
    expect(within(group).getAllByRole("button")).toHaveLength(1);
    expect(within(group).getByRole("button", { name: "tag-10" })).toBeTruthy();

    await user.click(within(group).getByRole("button", { name: "tag-10" }));
    expect(await tableOrder()).toEqual(["bravo"]);

    await user.click(screen.getByRole("button", { name: t("servers:tags_clear") }));
    expect(await tableOrder()).toEqual(["alpha", "bravo"]);
  });

  it("starts again from the first page when the tag filter changes", async () => {
    const names = Array.from({ length: 15 }, (_, i) => `srv-${String(i + 1).padStart(2, "0")}`);
    calls.fleet.mockResolvedValue(names.map((n) => row(n, { tags: ["all"] })));
    const user = renderPage();
    await tableOrder();
    await user.click(screen.getByRole("button", { name: /Next/ }));
    expect(await tableOrder()).toEqual(names.slice(10));

    const group = await openFilter(user);
    await user.click(within(group).getByRole("button", { name: "all" }));
    expect(await tableOrder()).toEqual(names.slice(0, 10));
  });
});

describe("ServersPage batch actions", () => {
  const running = (name: string, over: Partial<FleetServer> = {}) =>
    row(name, { phase: "Running", ready: true, desiredState: "Running", ...over });
  const bar = () => screen.getByRole("region", { name: t("servers:batch_label") });
  const selectPage = async (user: ReturnType<typeof userEvent.setup>) => {
    const table = await screen.findByRole("table");
    await user.click(within(table).getByRole("checkbox", { name: t("servers:select_page") }));
  };
  const isChecked = async (name: string) =>
    (await tableRow(name)).getByRole<HTMLInputElement>("checkbox", { name: t("servers:select_server", { name }) }).checked;
  const confirmStop = async (user: ReturnType<typeof userEvent.setup>) => {
    await user.click(within(bar()).getByRole("button", { name: t("servers:stop") }));
    return await screen.findByRole("dialog");
  };

  it("asks once for the whole batch, then stops the servers one after another", async () => {
    calls.fleet.mockResolvedValue([running("alpha", { playersOnline: 3 }), running("bravo"), running("charlie", { playersOnline: 1 })]);
    const finish: (() => void)[] = [];
    calls.stop.mockImplementation(() => new Promise((resolve) => finish.push(() => resolve({}))));
    const user = renderPage();
    await selectPage(user);
    expect(within(bar()).getByText(t("servers:batch_selected", { count: 3 }))).toBeTruthy();

    const dialog = await confirmStop(user);
    expect(within(dialog).getByText(t("servers:batch_stop_summary", { count: 3 }))).toBeTruthy();
    expect(within(dialog).getByText(t("servers:batch_player_item", { name: "alpha", count: 3 }))).toBeTruthy();
    expect(within(dialog).getByText(t("servers:batch_player_item", { name: "charlie", count: 1 }))).toBeTruthy();
    expect(within(dialog).queryByText(/bravo/)).toBeNull();
    expect(calls.stop).not.toHaveBeenCalled();

    await user.click(within(dialog).getByRole("button", { name: t("servers:stop") }));
    await waitFor(() => expect(calls.stop).toHaveBeenCalledTimes(1));
    expect(calls.stop).toHaveBeenLastCalledWith("alpha");
    expect(screen.getByText(t("servers:batch_progress", { current: 1, total: 3, name: "alpha" }))).toBeTruthy();
    for (const [i, name] of ["bravo", "charlie"].entries()) {
      await act(async () => finish[i]());
      await waitFor(() => expect(calls.stop).toHaveBeenCalledTimes(i + 2));
      expect(calls.stop).toHaveBeenLastCalledWith(name);
    }
    await act(async () => finish[2]());

    expect(await screen.findByText(t("servers:batch_summary", { done: 3, failed: 0 }))).toBeTruthy();
    expect(within(bar()).getAllByText(t("servers:batch_result_ok"))).toHaveLength(3);
    expect(await isChecked("alpha")).toBe(false);
  });

  it("lists why a server failed and keeps it selected", async () => {
    calls.fleet.mockResolvedValue([running("alpha"), running("bravo"), running("charlie")]);
    calls.stop.mockImplementation(async (name: string) => {
      if (name === "bravo") throw { status: 429, code: "quota_exceeded", message: "raw" };
      return {};
    });
    const user = renderPage();
    await selectPage(user);
    const dialog = await confirmStop(user);
    expect(within(dialog).getByText(t("servers:batch_stop_summary", { count: 3 }))).toBeTruthy();
    expect(within(dialog).queryByText(t("servers:batch_players_intro"))).toBeNull();
    await user.click(within(dialog).getByRole("button", { name: t("servers:stop") }));

    expect(await screen.findByText(t("servers:batch_summary", { done: 2, failed: 1 }))).toBeTruthy();
    const ok = t("servers:batch_result_ok");
    expect(within(bar()).getAllByRole("listitem").map((li) => li.textContent)).toEqual([
      `alpha${ok}`,
      `bravo${t("errors:quota_exceeded")}`,
      `charlie${ok}`,
    ]);
    expect(within(bar()).getByText(t("servers:batch_selected", { count: 1 }))).toBeTruthy();
    expect([await isChecked("alpha"), await isChecked("bravo"), await isChecked("charlie")]).toEqual([false, true, false]);
  });

  it("lets a player select only their own servers", async () => {
    tier.isAdmin = false;
    calls.myServers.mockResolvedValue([
      { name: "mine", subdomain: "mine", owned: true, claimable: false, phase: "Stopped", playersOnline: 0, playersMax: 20 },
      { name: "free", subdomain: "free", owned: false, claimable: true, phase: "Stopped", playersOnline: 0, playersMax: 20 },
    ] satisfies MyServerView[]);
    const user = renderPage();
    expect(await isChecked("mine")).toBe(false);
    expect((await tableRow("free")).queryByRole("checkbox")).toBeNull();

    await selectPage(user);
    expect(await isChecked("mine")).toBe(true);
    expect(within(bar()).getByText(t("servers:batch_selected", { count: 1 }))).toBeTruthy();
  });
});
