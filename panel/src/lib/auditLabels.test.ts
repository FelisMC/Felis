import { describe, it, expect } from "vitest";
import i18next from "i18next";
import { auditActionLabel } from "./auditLabels";

const label = (action: string) => auditActionLabel(i18next.t.bind(i18next), action);

describe("auditActionLabel", () => {
  it("names actions whose code carries a variable part", () => {
    expect(label("access.ban.add")).toBe("Change bans");
    expect(label("auth.password.failed")).toBe("Failed sign-in");
    expect(label("platform.node.join")).toBe(i18next.t("admin:node_control_join"));
    expect(label("platform.node.failover")).toBe("Node failover");
  });

  it("keeps an unknown action as recorded", () => {
    expect(label("reactor.meltdown")).toBe("reactor.meltdown");
  });
});
