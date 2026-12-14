// @vitest-environment node
import { describe, expect, it } from "vitest";
import { createStore } from "zustand/vanilla";
import type { IssueProperty } from "../types";
import {
  WORK_ITEM_TYPE_PROPERTY_NAME,
  isCardPropertyVisible,
  isWorkItemTypeProperty,
  resolveWorkItemTypeOption,
} from "./work-item-type";
import {
  mergeViewStatePersisted,
  viewStoreSlice,
  type IssueViewState,
} from "../issues/stores/view-store";
import { issueViewDefinitionFromState } from "../issue-views/definition";

const makeProperty = (overrides: Partial<IssueProperty> = {}): IssueProperty => ({
  id: "prop-type-1",
  workspace_id: "ws-1",
  name: WORK_ITEM_TYPE_PROPERTY_NAME,
  type: "select",
  config: {
    options: [
      { id: "opt-story", name: "需求", color: "#2563eb" },
      { id: "opt-issue", name: "缺陷", color: "#ea580c" },
    ],
  },
  position: 0,
  archived: false,
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
  ...overrides,
});

describe("work-item-type helpers", () => {
  it("matches only active select properties named 任务类型", () => {
    expect(isWorkItemTypeProperty(makeProperty())).toBe(true);
    expect(isWorkItemTypeProperty(makeProperty({ name: " 任务类型 " }))).toBe(true);
    expect(isWorkItemTypeProperty(makeProperty({ archived: true }))).toBe(false);
    expect(isWorkItemTypeProperty(makeProperty({ type: "multi_select" }))).toBe(false);
    expect(isWorkItemTypeProperty(makeProperty({ name: "Priority" }))).toBe(false);
  });

  it("resolves select option values safely", () => {
    const prop = makeProperty();
    expect(resolveWorkItemTypeOption(prop, "opt-story")?.name).toBe("需求");
    expect(resolveWorkItemTypeOption(prop, "missing")).toBeNull();
    expect(resolveWorkItemTypeOption(prop, undefined)).toBeNull();
    expect(resolveWorkItemTypeOption(prop, ["opt-story"])).toBeNull();
    expect(
      resolveWorkItemTypeOption(makeProperty({ type: "multi_select" }), "opt-story"),
    ).toBeNull();
  });

  it("defaults 任务类型 cards/rows ON unless hidden, and other properties OFF unless added", () => {
    const workItemProp = makeProperty({ id: "prop-type" });
    const otherProp = makeProperty({ id: "prop-other", name: "模块" });

    expect(isCardPropertyVisible(workItemProp, [], [])).toBe(true);
    expect(isCardPropertyVisible(workItemProp, [], ["prop-type"])).toBe(false);
    expect(isCardPropertyVisible(otherProp, [], [])).toBe(false);
    expect(isCardPropertyVisible(otherProp, ["prop-other"], [])).toBe(true);
  });
});

describe("view-store hiddenCardPropertyIds", () => {
  it("toggles default-on properties via hiddenCardPropertyIds without adding to cardPropertyIds", () => {
    const store = createStore<IssueViewState>()(viewStoreSlice);
    expect(store.getState().hiddenCardPropertyIds).toEqual([]);

    store.getState().toggleCardPropertyId("prop-type", true);
    expect(store.getState().hiddenCardPropertyIds).toEqual(["prop-type"]);
    expect(store.getState().cardPropertyIds).toEqual([]);

    store.getState().toggleCardPropertyId("prop-type", true);
    expect(store.getState().hiddenCardPropertyIds).toEqual([]);
    expect(store.getState().cardPropertyIds).toEqual([]);
  });

  it("toggles opt-in properties via cardPropertyIds as before", () => {
    const store = createStore<IssueViewState>()(viewStoreSlice);

    store.getState().toggleCardPropertyId("prop-other");
    expect(store.getState().cardPropertyIds).toEqual(["prop-other"]);
    expect(store.getState().hiddenCardPropertyIds).toEqual([]);

    store.getState().toggleCardPropertyId("prop-other", false);
    expect(store.getState().cardPropertyIds).toEqual([]);
  });

  it("persists and serializes hiddenCardPropertyIds cleanly across legacy snapshots", () => {
    const store = createStore<IssueViewState>()(viewStoreSlice);
    store.getState().toggleCardPropertyId("prop-type", true);

    const serialized = issueViewDefinitionFromState(store.getState());
    expect(serialized.display?.hiddenCardPropertyIds).toEqual(["prop-type"]);

    const legacyMerged = mergeViewStatePersisted({ cardPropertyIds: ["p1"] }, store.getState());
    expect(legacyMerged.hiddenCardPropertyIds).toEqual(["prop-type"]);

    const updatedMerged = mergeViewStatePersisted(
      { hiddenCardPropertyIds: ["prop-2"] },
      store.getState(),
    );
    expect(updatedMerged.hiddenCardPropertyIds).toEqual(["prop-2"]);
  });
});
