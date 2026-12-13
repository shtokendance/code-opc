// @vitest-environment jsdom

import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { setCurrentWorkspace } from "../../platform/workspace-storage";
import { DEFAULT_CARD_PROPERTIES } from "./view-store";
import {
  myIssuesRelationFromScope,
  myIssuesScopeFor,
  myIssuesViewStore,
  type MyIssuesScope,
} from "./my-issues-view-store";

const flush = async () => {
  await new Promise((resolve) => queueMicrotask(() => resolve(null)));
  await new Promise((resolve) => queueMicrotask(() => resolve(null)));
};

describe("myIssuesRelationFromScope", () => {
  it.each([
    ["all", "all"],
    ["assigned", "assigned"],
    ["created", "created"],
    ["agents", "involved"],
  ] satisfies Array<[MyIssuesScope, string]>)(
    "maps %s to the surface relation %s",
    (scope, relation) => {
      expect(myIssuesRelationFromScope(scope)).toBe(relation);
    },
  );
});

describe("myIssuesScopeFor", () => {
  it("opens My agents' work only from the URL", () => {
    expect(myIssuesScopeFor(new URLSearchParams("scope=agents"), "created")).toBe("agents");
    expect(myIssuesScopeFor(new URLSearchParams(), "created")).toBe("created");
  });

  it("reads a stored agents scope as the My issues default", () => {
    expect(myIssuesScopeFor(new URLSearchParams(), "agents")).toBe("assigned");
  });
});

describe("myIssuesViewStore card labels", () => {
  beforeEach(async () => {
    localStorage.clear();
    setCurrentWorkspace(null, null);
    myIssuesViewStore.setState({ cardProperties: { ...DEFAULT_CARD_PROPERTIES } });
    await flush();
  });

  afterEach(async () => {
    localStorage.clear();
    setCurrentWorkspace(null, null);
    myIssuesViewStore.setState({ cardProperties: { ...DEFAULT_CARD_PROPERTIES } });
    await flush();
  });

  it("defaults cardProperties.labels to true, migrates v0 labels: false, and preserves v1 overrides", async () => {
    expect(myIssuesViewStore.getState().cardProperties.labels).toBe(true);

    localStorage.setItem(
      "multica_my_issues_view:acme",
      JSON.stringify({
        version: 0,
        state: {
          cardProperties: {
            description: true,
            labels: false,
          },
        },
      }),
    );
    setCurrentWorkspace("acme", "ws_a");
    await flush();

    expect(myIssuesViewStore.getState().cardProperties.labels).toBe(true);
    expect(myIssuesViewStore.getState().cardProperties.description).toBe(true);

    localStorage.setItem(
      "multica_my_issues_view:beta",
      JSON.stringify({
        version: 1,
        state: {
          cardProperties: {
            labels: false,
          },
        },
      }),
    );
    setCurrentWorkspace("beta", "ws_b");
    await flush();

    expect(myIssuesViewStore.getState().cardProperties.labels).toBe(false);
  });
});
