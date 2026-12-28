import { describe, expect, it } from "vitest";
import { rebaseStored, type EditServerForm } from "./config.utils";
import { adoptTags, changedElsewhere } from "./conflict.utils";

const opened: EditServerForm = {
  displayName: "",
  tags: ["survival"],
  autostartPolicy: "ownerOnly",
  image: "",
  memory: "4",
  storage: "10",
  cpu: "",
  idleStop: "600",
  idleAction: "hibernate",
  resume: true,
  crashRestart: true,
  maxCrash: "3",
  notify: { started: false, stopped: false, problems: true },
  startTimeout: "5",
};

describe("saving again after another user changed the tags", () => {
  const edited: EditServerForm = { ...opened, tags: ["survival", "season-2"] };
  const storedByOther = ["survival", "public"];

  it("keeps the edit and starts it from the tags stored now, also after the next refresh", () => {
    const next = adoptTags(edited, opened, storedByOther);
    expect(next.form.tags).toEqual(["survival", "season-2"]);
    expect(next.stored.tags).toEqual(storedByOther);

    const refreshed = rebaseStored(next.form, next.stored, { ...opened, tags: storedByOther });
    expect(refreshed.tags).toEqual(storedByOther);
  });

  it("takes over the other user's tags when they were not edited here", () => {
    const form: EditServerForm = { ...opened, memory: "6" };
    const next = adoptTags(form, opened, storedByOther);
    expect(next.form).toEqual({ ...form, tags: storedByOther });
  });

  it("names only the edited settings that somebody else changed", () => {
    const base = { tags: opened.tags, args: ["nogui"], java_flags: ["-Xss1M"] };
    const changes = { tags: edited.tags, args: ["nogui", "--safeMode"] };
    const latest = { tags: storedByOther, args: ["nogui"], java_flags: ["-Xss2M"], extraPorts: [] };
    expect(changedElsewhere(base, changes, latest)).toEqual(["tags"]);
  });
});
