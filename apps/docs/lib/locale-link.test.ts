import { describe, expect, it } from "vitest";
import { prefixLocale } from "./locale-link";

describe("prefixLocale", () => {
  it("leaves the default Chinese language prefix-less", () => {
    expect(prefixLocale("/workspaces", "zh")).toBe("/workspaces");
    expect(prefixLocale("/providers#claude-code", "zh")).toBe(
      "/providers#claude-code",
    );
    expect(prefixLocale("/agents?from=docs", "zh")).toBe("/agents?from=docs");
    expect(prefixLocale("/", "zh")).toBe("/");
  });

  it("does not double-prefix paths that already carry the zh locale", () => {
    expect(prefixLocale("/zh/workspaces", "zh")).toBe("/zh/workspaces");
  });

  it("leaves external URLs alone", () => {
    expect(prefixLocale("https://codeopc.ai/download", "zh")).toBe(
      "https://codeopc.ai/download",
    );
    expect(prefixLocale("mailto:hello@codeopc.ai", "zh")).toBe(
      "mailto:hello@codeopc.ai",
    );
    expect(prefixLocale("tel:+1234567890", "zh")).toBe("tel:+1234567890");
  });

  it("leaves in-page anchors and relative paths alone", () => {
    expect(prefixLocale("#section", "zh")).toBe("#section");
    expect(prefixLocale("./sibling", "zh")).toBe("./sibling");
    expect(prefixLocale("../sibling", "zh")).toBe("../sibling");
  });

  it("returns empty/undefined hrefs unchanged", () => {
    expect(prefixLocale("", "zh")).toBe("");
  });
});
