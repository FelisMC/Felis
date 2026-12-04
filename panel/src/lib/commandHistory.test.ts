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

  it("persists history in sessionStorage only and clears all servers on logout", async () => {
    persistCommandHistory("survival", ["list", "say hi"]);
    localStorage.setItem("felis:cmd:history:legacy", JSON.stringify(["help"]));
    sessionStorage.setItem("unrelated:key", "keep");

    expect(loadCommandHistory("survival")).toEqual(["list", "say hi"]);
    expect(localStorage.getItem("felis:cmd:history:survival")).toBeNull();

    vi.stubGlobal("fetch", vi.fn(async () => ({
      ok: true,
      status: 200,
      headers: { get: () => null },
      text: async () => JSON.stringify({ ok: true }),
      json: async () => ({ ok: true }),
    })));
    await api.logout();

    expect(sessionStorage.getItem("felis:cmd:history:survival")).toBeNull();
    expect(localStorage.getItem("felis:cmd:history:legacy")).toBeNull();
    expect(sessionStorage.getItem("unrelated:key")).toBe("keep");
  });
});
