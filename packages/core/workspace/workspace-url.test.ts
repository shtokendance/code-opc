import { describe, expect, it } from "vitest";
import { workspaceUrlHost } from "./workspace-url";

describe("workspaceUrlHost", () => {
  it("returns the host of a full app URL", () => {
    expect(workspaceUrlHost("https://codeopc.example.com")).toBe(
      "codeopc.example.com",
    );
  });

  it("ignores scheme, path, and trailing slash", () => {
    expect(workspaceUrlHost("https://codeopc.example.com/")).toBe(
      "codeopc.example.com",
    );
    expect(workspaceUrlHost("http://codeopc.example.com/app/onboarding")).toBe(
      "codeopc.example.com",
    );
  });

  it("preserves a non-default port", () => {
    expect(workspaceUrlHost("https://my.host:3000")).toBe("my.host:3000");
  });

  it("accepts a bare host without a scheme", () => {
    expect(workspaceUrlHost("codeopc.example.com")).toBe("codeopc.example.com");
    expect(workspaceUrlHost("codeopc.example.com/path")).toBe(
      "codeopc.example.com",
    );
  });

  it("falls back to the brand host when no app URL is configured", () => {
    expect(workspaceUrlHost("")).toBe("codeopc.ai");
    expect(workspaceUrlHost("   ")).toBe("codeopc.ai");
    expect(workspaceUrlHost(null)).toBe("codeopc.ai");
    expect(workspaceUrlHost(undefined)).toBe("codeopc.ai");
  });
});
