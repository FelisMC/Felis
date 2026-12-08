// @vitest-environment jsdom
import { act, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleMoved } from "./ConsoleMoved";

const calls = vi.hoisted(() => ({ nodeTask: vi.fn() }));
vi.mock("@/lib/api", async (original) => ({ ...await original<typeof import("@/lib/api")>(), api: calls }));

const served = { adminHostname: "" };
const running = { id: "t1", request: { action: "domain-set", confirmMaintenance: true }, actor: "owner", state: "running", stage: "update_domain", startedAt: "2026-12-08T00:00:00Z" };

function open(search: string) {
  render(<MemoryRouter initialEntries={[`/console-moved?${search}`]}><ConsoleMoved /></MemoryRouter>);
}

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  served.adminHostname = "";
  vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ apiBase: "/api/v1", rootDomain: "", ...served }))));
  calls.nodeTask.mockResolvedValue(running);
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("console moved", () => {
  it("links the new admin console only once the server serves it", async () => {
    open("host=op.console.asd.example&mode=reverse-proxy&from=setup&task=t1");
    expect(await screen.findByText("Moving the admin console")).toBeTruthy();
    expect(screen.queryByRole("link", { name: /Open the new address/ })).toBeNull();
    served.adminHostname = "op.console.asd.example";
    await act(() => vi.advanceTimersByTimeAsync(2000));
    const link = await screen.findByRole("link", { name: /Open the new address/ });
    expect(link.getAttribute("href")).toBe("https://op.console.asd.example/");
  });

  it("reports the task error and offers the way back when the change fails", async () => {
    calls.nodeTask.mockResolvedValue({ ...running, state: "failed", error: "the new hostname did not resolve" });
    open("host=op.console.asd.example&mode=local&from=setup&task=t1");
    expect(await screen.findByRole("alert")).toHaveProperty("textContent", "the new hostname did not resolve");
    expect(screen.getByRole("link", { name: "Back" }).getAttribute("href")).toBe("/setup");
  });
});
