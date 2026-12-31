// Pages that servers and programs share take their texts from this instance while they show a program.
import { createInstance, type Resource } from "i18next";
import i18next, { i18nOptions, resources } from "./index";
import type { SUPPORTED_LANGUAGES } from "./language";
import enProgramPages from "./resources/en-US/programPages.json";
import zhProgramPages from "./resources/zh-CN/programPages.json";

type Language = (typeof SUPPORTED_LANGUAGES)[number];
type Texts = Record<string, string>;

const SHARED = ["servers", "schedules", "backups", "files"] as const;

const REWORDED: Record<Language, (text: string) => string> = {
  "zh-CN": (text) => text.replaceAll("台服务器", "个程序").replaceAll("服务器", "程序").replaceAll("世界", "数据"),
  "en-US": (text) =>
    text
      .replace(/(?<![-{])\b(s)erver(?!\.\w)/gi, (_, initial: string) => (initial === "S" ? "Program" : "program"))
      .replace(/\b(w)orlds?\b/gi, (_, initial: string) => (initial === "W" ? "Data" : "data"))
      .replace(/\bWake\b(?! list)/g, "Start"),
};

const OVERRIDES: Record<Language, Partial<Record<(typeof SHARED)[number], Texts>>> = {
  "zh-CN": zhProgramPages,
  "en-US": enProgramPages,
};

function programTexts(language: Language): Resource[string] {
  const reworded = SHARED.map((namespace) => {
    const texts: Texts = resources[language][namespace];
    const entries = Object.entries(texts).map(([key, text]) => [key, REWORDED[language](text)]);
    return [namespace, { ...Object.fromEntries(entries), ...OVERRIDES[language][namespace] }];
  });
  return { ...resources[language], ...Object.fromEntries(reworded) };
}

const programI18n = createInstance();
void programI18n.init({
  ...i18nOptions,
  lng: i18next.language,
  resources: { "zh-CN": programTexts("zh-CN"), "en-US": programTexts("en-US") },
});
i18next.on("languageChanged", (language) => void programI18n.changeLanguage(language));

export default programI18n;
