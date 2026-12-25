import { describe, expect, it } from "vitest";
import { profilePatch, rebaseProfile, type ProfileForm } from "./profile.utils";

describe("saving a profile that changed after the page was opened", () => {
  it("sends the edited name and leaves the newer email and role alone", () => {
    const opened: ProfileForm = { username: "alex", email: "old@example.net", role: "user" };
    const edited: ProfileForm = { ...opened, username: "alexandra" };
    const savedByOther: ProfileForm = { username: "alex", email: "new@example.net", role: "admin" };

    const form = rebaseProfile(edited, opened, savedByOther);
    expect(form).toEqual({ username: "alexandra", email: "new@example.net", role: "admin" });
    expect(profilePatch(form, savedByOther)).toEqual({ username: "alexandra" });
  });
});
