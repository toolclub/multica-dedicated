// @vitest-environment node

import { describe, expect, it } from "vitest";
import en from "../../locales/en/agents.json";
import zh from "../../locales/zh-Hans/agents.json";
import fr from "../../locales/fr/agents.json";
import ja from "../../locales/ja/agents.json";
import ko from "../../locales/ko/agents.json";

describe("agent application locales", () => {
  it.each([zh, fr, ja, ko])("provides all messages and interpolation parameters", (locale) => {
    expect(Object.keys(locale.agent_apps).sort()).toEqual(Object.keys(en.agent_apps).sort());
    for (const key of Object.keys(en.agent_apps) as Array<keyof typeof en.agent_apps>) {
      expect(locale.agent_apps[key].trim().length).toBeGreaterThan(0);
      expect([...locale.agent_apps[key].matchAll(/\{\{(\w+)\}\}/g)].map((match) => match[1]).sort()).toEqual([...en.agent_apps[key].matchAll(/\{\{(\w+)\}\}/g)].map((match) => match[1]).sort());
    }
    expect(locale.tabs.apps).toBeTruthy();
  });
});
