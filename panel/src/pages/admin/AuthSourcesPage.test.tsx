// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { AuthSourcesPage } from "./AuthSourcesPage";
import type { AuthSourceConfig, AuthSourcesSettings, MojangAuthSourceConfig } from "@/lib/types";

const calls = vi.hoisted(() => ({ getAuthSources: vi.fn(), setAuthSources: vi.fn(), testAuthSource: vi.fn() }));
vi.mock("@/lib/api", async (original) => ({ ...await original<typeof import("@/lib/api")>(), api: calls }));

const defaultMojang: MojangAuthSourceConfig = { enabled: true, position: 0 };
const source = (tag = "guild-auth", prefix = "GD"): AuthSourceConfig => ({
  tag,
  prefix,
  url: "https://example.org/sessionserver/session/minecraft/hasJoined",
  api_url: "",
  enabled: true,
});
const settings = (
  sources = [source()],
  retired: AuthSourcesSettings["retired"] = [],
  mojang = defaultMojang,
): AuthSourcesSettings => ({ mojang, sources, retired, revision: "original", managed: false });

function page() {
  render(
    <MemoryRouter>
      <AuthSourcesPage />
    </MemoryRouter>,
  );
}
const button = (name: string) => screen.getByRole("button", { name });
const field = (label: string, index = 0) => screen.getAllByLabelText(label)[index] as HTMLInputElement;
async function ready() {
  await userEvent.click(await screen.findByRole("button", { name: "Expand guild-auth" }));
}

beforeEach(() => {
  vi.clearAllMocks();
  calls.getAuthSources.mockResolvedValue(settings());
  calls.setAuthSources.mockImplementation(async (mojang, sources) => ({
    mojang,
    sources,
    retired: [],
    revision: "saved",
    managed: true,
  }));
  calls.testAuthSource.mockResolvedValue({ ok: true, status: 204, elapsed_ms: 18 });
});

describe("AuthSourcesPage", () => {
  it("collapses saved sources and retains unsaved edits through keyboard folding", async () => {
    page();
    const toggle = await screen.findByRole("button", { name: "Expand guild-auth" });
    expect(screen.queryByRole("textbox")).toBeNull();
    toggle.focus();
    await userEvent.keyboard("{Enter}");
    fireEvent.change(field("Name collision prefix"), { target: { value: "NEW" } });
    await userEvent.keyboard("{Enter}");
    expect(screen.queryByRole("textbox")).toBeNull();
    await userEvent.keyboard(" ");
    expect(screen.getByRole("textbox", { name: "Name collision prefix" })).toHaveProperty("value", "NEW");
    expect(calls.setAuthSources).not.toHaveBeenCalled();
  });

  it("toggles a closed source with the keyboard without expanding its fields", async () => {
    page();
    await screen.findByRole("button", { name: "Expand guild-auth" });
    expect((button("Reload") as HTMLButtonElement).disabled).toBe(false);
    const enabled = screen.getByRole("switch", { name: "Enable guild-auth" });
    enabled.focus();
    await userEvent.keyboard(" ");
    expect(enabled.getAttribute("aria-checked")).toBe("false");
    expect(screen.queryByRole("textbox")).toBeNull();
    await userEvent.click(button("Save & apply"));
    await waitFor(() =>
      expect(calls.setAuthSources).toHaveBeenCalledWith(defaultMojang, [{ ...source(), enabled: false }], "original"),
    );
    expect(screen.getByRole("button", { name: "Expand guild-auth" })).toBeTruthy();
  });

  it("toggles Mojang and reorders Mojang alongside third-party sources", async () => {
    page();
    await screen.findByRole("button", { name: "Expand guild-auth" });
    const mojangDown = button("Move Mojang down");
    const guildUp = button("Move guild-auth up");
    expect((button("Move Mojang up") as HTMLButtonElement).disabled).toBe(true);
    expect((guildUp as HTMLButtonElement).disabled).toBe(false);

    await userEvent.click(mojangDown);
    expect((button("Move Mojang up") as HTMLButtonElement).disabled).toBe(false);
    expect((button("Move Mojang down") as HTMLButtonElement).disabled).toBe(true);

    await userEvent.click(screen.getByRole("switch", { name: "Enable Mojang" }));
    await userEvent.click(button("Save & apply"));
    await waitFor(() =>
      expect(calls.setAuthSources).toHaveBeenCalledWith({ enabled: false, position: 1 }, [source()], "original"),
    );
  });

  it("warns and asks for confirmation before saving zero enabled sources", async () => {
    page();
    await screen.findByRole("button", { name: "Expand guild-auth" });
    await userEvent.click(screen.getByRole("switch", { name: "Enable Mojang" }));
    await userEvent.click(screen.getByRole("switch", { name: "Enable guild-auth" }));

    expect(screen.getByRole("alert").textContent).toContain("All authentication sources are disabled");
    await userEvent.click(button("Save & apply"));
    const dialog = await screen.findByRole("dialog", { name: "Disable all authentication sources?" });
    expect(calls.setAuthSources).not.toHaveBeenCalled();

    await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(calls.setAuthSources).not.toHaveBeenCalled();

    await userEvent.click(button("Save & apply"));
    const dialog2 = await screen.findByRole("dialog", { name: "Disable all authentication sources?" });
    await userEvent.click(within(dialog2).getByRole("button", { name: "Disable & save" }));
    await waitFor(() =>
      expect(calls.setAuthSources).toHaveBeenCalledWith(
        { enabled: false, position: 0 },
        [{ ...source(), enabled: false }],
        "original",
      ),
    );
  });

  it("shows disabled fields while loading, then protects saved IDs", async () => {
    let resolve!: (settings: AuthSourcesSettings) => void;
    calls.getAuthSources.mockReturnValue(new Promise((r) => { resolve = r; }));
    page();
    expect(field("Permanent source ID").disabled).toBe(true);
    expect(field("Authentication endpoint (hasJoined)").value).toBe("");
    expect((button("Save & apply") as HTMLButtonElement).disabled).toBe(true);
    expect(screen.getByRole("status").textContent).toContain("Loading authentication sources");
    await act(async () => resolve(settings()));
    await ready();
    expect(field("Permanent source ID").readOnly).toBe(true);
    expect(screen.queryByRole("button", { name: "Remove unsaved source" })).toBeNull();
  });

  it("deletes a saved source only after confirmation, and only when saved", async () => {
    calls.getAuthSources.mockResolvedValue(settings([source(), source("custom", "CS")]));
    page();
    await ready();
    await userEvent.click(button("Delete source guild-auth"));
    const dialog = await screen.findByRole("dialog");
    expect(dialog.textContent).toContain("Delete the source \"guild-auth\"");
    expect(dialog.textContent).toContain("can no longer sign in");
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(field("Permanent source ID").value).toBe("guild-auth");
    expect((button("Save & apply") as HTMLButtonElement).disabled).toBe(true);
    await userEvent.click(button("Delete source guild-auth"));
    await userEvent.click(await screen.findByRole("button", { name: "Delete" }));
    expect(screen.queryByRole("button", { name: "Expand guild-auth" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Collapse guild-auth" })).toBeNull();
    expect(calls.setAuthSources).not.toHaveBeenCalled();
    await userEvent.click(button("Save & apply"));
    await waitFor(() =>
      expect(calls.setAuthSources).toHaveBeenCalledWith(defaultMojang, [source("custom", "CS")], "original"),
    );
  });

  it("keeps a deleted source's ID to its endpoint", async () => {
    calls.getAuthSources.mockResolvedValue(settings([], [{ tag: "guild-auth", url: source().url }]));
    page();
    await screen.findByText(/No third-party authentication sources are configured/);
    await userEvent.click(button("Add source"));
    fireEvent.change(field("Permanent source ID"), { target: { value: "guild-auth" } });
    fireEvent.change(field("Name collision prefix"), { target: { value: "GD" } });
    fireEvent.change(field("Authentication endpoint (hasJoined)"), { target: { value: "https://other.example/check" } });
    expect(
      screen.getByText(
        `This ID belongs to a deleted source (${source().url}) and works only with that endpoint. Choose another ID.`,
      ),
    ).toBeTruthy();
    expect((button("Save & apply") as HTMLButtonElement).disabled).toBe(true);
    fireEvent.change(field("Authentication endpoint (hasJoined)"), { target: { value: source().url } });
    expect(screen.getByText("This ID belongs to a deleted source. Saving restores its players' identities.")).toBeTruthy();
    await userEvent.click(button("Save & apply"));
    await waitFor(() => expect(calls.setAuthSources).toHaveBeenCalledWith(defaultMojang, [source()], "original"));
  });

  it("adds a source, fixes a duplicate ID, saves and locks it without sending UI state", async () => {
    page();
    await screen.findByRole("button", { name: "Expand guild-auth" });
    await userEvent.click(button("Add source"));
    expect(screen.getByRole("button", { name: "Expand guild-auth" }).getAttribute("aria-expanded")).toBe("false");
    expect(screen.getByRole("button", { name: "Collapse New source" }).getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByRole("textbox", { name: "Permanent source ID" })).toBe(field("Permanent source ID", 1));
    fireEvent.change(field("Permanent source ID", 1), { target: { value: "MOJANG" } });
    fireEvent.change(field("Name collision prefix", 1), { target: { value: "MJ" } });
    fireEvent.change(field("Authentication endpoint (hasJoined)", 1), { target: { value: "https://custom.example/check" } });
    expect((button("Save & apply") as HTMLButtonElement).disabled).toBe(true);
    expect(button("Remove unsaved source")).toBeTruthy();
    fireEvent.change(field("Permanent source ID", 1), { target: { value: "custom" } });
    fireEvent.change(field("Name collision prefix", 1), { target: { value: "CS" } });
    fireEvent.change(field("Role lookup API root (optional)", 1), { target: { value: "https://custom.example" } });
    await userEvent.click(button("Save & apply"));
    await screen.findByText(
      "Saved and active. New logins and role lookups use this configuration; online players stay connected.",
    );
    expect(calls.setAuthSources).toHaveBeenCalledWith(
      defaultMojang,
      [source(), { tag: "custom", prefix: "CS", url: "https://custom.example/check", api_url: "https://custom.example", enabled: true }],
      "original",
    );
    expect(field("Permanent source ID", 1).readOnly).toBe(true);
    expect(screen.queryByRole("button", { name: "Remove unsaved source" })).toBeNull();
    expect((button("Save & apply") as HTMLButtonElement).disabled).toBe(true);
  });

  it("reorders and disables a saved source, while discard restores its original fields and lock", async () => {
    calls.getAuthSources.mockResolvedValue(settings([source(), source("custom", "CS")]));
    page();
    await ready();
    await userEvent.click(button("Move custom up"));
    expect(screen.getByRole("button", { name: "Collapse guild-auth" }).getAttribute("aria-controls")).toBe("source-fields-1");
    expect(screen.getByRole("button", { name: "Expand custom" }).getAttribute("aria-expanded")).toBe("false");
    expect(field("Permanent source ID").value).toBe("custom");
    await userEvent.click(screen.getByRole("switch", { name: "Enable custom" }));
    await userEvent.click(button("Save & apply"));
    await waitFor(() =>
      expect(calls.setAuthSources).toHaveBeenCalledWith(
        defaultMojang,
        [{ ...source("custom", "CS"), enabled: false }, source()],
        "original",
      ),
    );
    await waitFor(() => expect((button("Save & apply") as HTMLButtonElement).disabled).toBe(true));
    await userEvent.click(button("Expand custom"));
    fireEvent.change(field("Name collision prefix"), { target: { value: "NEW" } });
    await userEvent.click(button("Discard changes"));
    expect(field("Name collision prefix").value).toBe("CS");
    expect(field("Permanent source ID").readOnly).toBe(true);
  });

  it("preserves a draft on conflict and lets the Owner discard then reload", async () => {
    calls.setAuthSources.mockRejectedValue({ status: 409, code: "auth_sources_changed" });
    page();
    await ready();
    fireEvent.change(field("Name collision prefix"), { target: { value: "NEW" } });
    await userEvent.click(button("Save & apply"));
    await screen.findByRole("alert");
    expect(field("Name collision prefix").value).toBe("NEW");
    expect((button("Reload") as HTMLButtonElement).disabled).toBe(true);
    calls.getAuthSources.mockResolvedValue({
      ...settings(),
      sources: [source("guild-auth", "UP")],
      revision: "newest",
      managed: true,
    });
    await userEvent.click(button("Discard changes"));
    await userEvent.click(button("Reload"));
    await waitFor(() => expect(field("Name collision prefix").value).toBe("UP"));
  });

  it("tests unsaved endpoints without saving, reports unexpected status and clears stale results on edit", async () => {
    page();
    await ready();
    fireEvent.change(field("Authentication endpoint (hasJoined)"), { target: { value: "https://new.example/check" } });
    calls.testAuthSource.mockResolvedValueOnce({ ok: false, status: 200, elapsed_ms: 10 });
    await userEvent.click(button("Test connection"));
    await screen.findByText("Endpoint returned HTTP 200; expected 204 for an unused session.");
    expect(calls.testAuthSource).toHaveBeenLastCalledWith({ ...source(), url: "https://new.example/check" });
    expect(calls.setAuthSources).not.toHaveBeenCalled();
    fireEvent.change(field("Authentication endpoint (hasJoined)"), { target: { value: "https://valid.example/check" } });
    expect(screen.queryByRole("alert")).toBeNull();
    await userEvent.click(button("Test connection"));
    await screen.findByText("Authentication endpoint passed (18 ms).");
  });

  it("retries a failed initial load with the fields still visible and disabled", async () => {
    calls.getAuthSources.mockRejectedValueOnce({ status: 503, code: "auth_sources_unavailable" });
    page();
    await screen.findByRole("alert");
    expect(field("Permanent source ID").disabled).toBe(true);
    await userEvent.click(button("Retry"));
    await ready();
    expect(field("Permanent source ID").value).toBe("guild-auth");
  });

  it("supports installations with only the built-in Mojang source", async () => {
    calls.getAuthSources.mockResolvedValue(settings([]));
    page();
    await screen.findByText(/No third-party authentication sources are configured/);
    expect(screen.queryByLabelText("Permanent source ID")).toBeNull();
    await userEvent.click(button("Add source"));
    expect(field("Permanent source ID").readOnly).toBe(false);
    expect((button("Save & apply") as HTMLButtonElement).disabled).toBe(true);
    await userEvent.click(button("Remove unsaved source"));
    expect((button("Save & apply") as HTMLButtonElement).disabled).toBe(true);
  });
});
