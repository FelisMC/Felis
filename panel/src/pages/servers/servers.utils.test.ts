import { describe, expect, it } from "vitest";
import { AccessRoles, ServerPhase } from "@/lib/domain";
import { byName, compareBy, isLive, policyLabelKey, rowAccessRole, selectable, type UnifiedServer } from "./servers.utils";

const mk = (patch: Partial<UnifiedServer>): UnifiedServer => ({
  name: "srv-a",
  subdomain: "srv-a",
  phase: ServerPhase.Stopped,
  ready: false,
  playersOnline: 0,
  playersMax: 20,
  ...patch,
});

describe("servers.utils", () => {
  it("resolves live phases and team-mode policy labels", () => {
    expect(isLive(ServerPhase.Running)).toBe(true);
    expect(isLive(ServerPhase.Starting)).toBe(true);
    expect(isLive(ServerPhase.Stopping)).toBe(true);
    expect(isLive(ServerPhase.Stopped)).toBe(false);

    expect(policyLabelKey("ownerOnly", true)).toBe("policy_manual");
    expect(policyLabelKey("ownerOnly", false)).toBe("policy_owneronly");
    expect(policyLabelKey("public", true)).toBe("policy_public");
  });

  it("sorts stably by status, players, and name", () => {
    const running = mk({ name: "b", phase: ServerPhase.Running, playersOnline: 5 });
    const stopped = mk({ name: "a", phase: ServerPhase.Stopped, playersOnline: 0 });
    expect([stopped, running].sort(compareBy("status")).map((s) => s.name)).toEqual(["b", "a"]);
    expect([stopped, running].sort(compareBy("players")).map((s) => s.name)).toEqual(["b", "a"]);
    expect([running, stopped].sort(byName).map((s) => s.name)).toEqual(["a", "b"]);
  });

  it("resolves row access role and selection eligibility", () => {
    expect(rowAccessRole(mk({ owned: true }), false)).toBe(AccessRoles.Owner);
    expect(rowAccessRole(mk({}), true)).toBe(AccessRoles.Admin);
    expect(rowAccessRole(mk({ accessRole: "readonly" }), true)).toBe(AccessRoles.Readonly);

    expect(selectable(mk({ system: true }), true)).toBe(false);
    expect(selectable(mk({ accessRole: "readonly" }), false)).toBe(false);
    expect(selectable(mk({ accessRole: "operator" }), false)).toBe(true);
  });
});
