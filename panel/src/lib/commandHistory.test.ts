// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { loadCommandHistory, persistCommandHistory } from "./commandHistory";

vi.mock("./config", () => ({
  loadConfig: async () => ({ apiBase: "", rootDomain: "example.test" }),
}));

const { api } = await import("./api");

describe("console command history", () => {
  beforeEach(() => {
    sessionStorage.clear();
    localStorage.clear();
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("keeps each account's history to itself on the same server", () => {
    persistCommandHistory("u-alice", "survival", ["op alice"]);

    expect(loadCommandHistory("u-bob", "survival")).toEqual([]);
    expect(loadCommandHistory("u-alice", "survival")).toEqual(["op alice"]);
  });

  it("drops history an older panel left in localStorage once the panel loads", async () => {
    localStorage.setItem("felis:cmd:history:survival", JSON.stringify(["op alice"]));
    localStorage.setItem("unrelated:key", "keep");

    vi.resetModules();
    await import("./commandHistory");

    expect(localStorage.getItem("felis:cmd:history:survival")).toBeNull();
    expect(localStorage.getItem("unrelated:key")).toBe("keep");
  });

  it("persists history in sessionStorage only and clears all servers on logout", async () => {
    persistCommandHistory("u-alice", "survival", ["list", "say hi"]);
    sessionStorage.setItem("unrelated:key", "keep");

    expect(loadCommandHistory("u-alice", "survival")).toEqual(["list", "say hi"]);
    expect(Object.keys(localStorage)).toEqual([]);

    vi.stubGlobal("fetch", vi.fn(async () => ({
      ok: true,
      status: 200,
      headers: { get: () => null },
      text: async () => JSON.stringify({ ok: true }),
      json: async () => ({ ok: true }),
    })));
    await api.logout();

    expect(loadCommandHistory("u-alice", "survival")).toEqual([]);
    expect(sessionStorage.getItem("unrelated:key")).toBe("keep");
  });
});
