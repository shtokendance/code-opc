// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  customRuntimeDocsHref,
  daemonRuntimesDocsHref,
} from "./runtime-docs";

describe("runtime docs links", () => {
  it.each([
    ["en", "https://codeopc.ai/docs/daemon-runtimes"],
    ["zh-Hans", "https://codeopc.ai/docs/zh/daemon-runtimes"],
    ["zh-Hant", "https://codeopc.ai/docs/zh-Hant/daemon-runtimes"],
    ["ja", "https://codeopc.ai/docs/ja/daemon-runtimes"],
    ["ko", "https://codeopc.ai/docs/ko/daemon-runtimes"],
    ["fr", "https://codeopc.ai/docs/fr/daemon-runtimes"],
  ])("localizes the daemon guide for %s", (language, expected) => {
    expect(daemonRuntimesDocsHref(language)).toBe(expected);
  });

  it("adds the localized custom runtime section", () => {
    expect(customRuntimeDocsHref("zh-Hans")).toBe(
      `https://codeopc.ai/docs/zh/daemon-runtimes#${encodeURIComponent("自定义运行时配置")}`,
    );
    expect(customRuntimeDocsHref("zh-Hant")).toBe(
      `https://codeopc.ai/docs/zh-Hant/daemon-runtimes#${encodeURIComponent("自定義執行時配置")}`,
    );
    expect(customRuntimeDocsHref("fr")).toBe(
      `https://codeopc.ai/docs/fr/daemon-runtimes#${encodeURIComponent("profils-de-runtime-personnalisés")}`,
    );
  });
});
