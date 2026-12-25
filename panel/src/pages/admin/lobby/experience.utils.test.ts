import { describe, expect, it } from "vitest";
import { rebaseExperience } from "./experience.utils";

describe("overwriting a settings file that changed after it was opened", () => {
  it("keeps the settings saved by another administrator and applies the edits made in the form", () => {
    const opened = { welcomeZh: "欢迎", pvp: false, time: 6000 };
    const edited = { ...opened, welcomeZh: "你好", showWelcome: false };
    const savedByOther = { ...opened, pvp: true, keepInventory: false };

    expect(rebaseExperience(edited, opened, savedByOther)).toEqual({
      welcomeZh: "你好",
      showWelcome: false,
      pvp: true,
      keepInventory: false,
      time: 6000,
    });
  });
});
