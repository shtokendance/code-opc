import type {
  IssueProperty,
  IssuePropertyOption,
  IssuePropertyValue,
} from "../types";

export const WORK_ITEM_TYPE_PROPERTY_NAME = "任务类型";

/**
 * Returns true when the property definition is the workspace's active
 * "任务类型" single-select property used to classify issues (需求 / 缺陷 / 任务).
 */
export function isWorkItemTypeProperty(
  property: Pick<IssueProperty, "name" | "type" | "archived">,
): boolean {
  return (
    !property.archived &&
    property.type === "select" &&
    property.name.trim() === WORK_ITEM_TYPE_PROPERTY_NAME
  );
}

/**
 * Resolves the selected option for the "任务类型" select property from an issue's
 * property value map.
 */
export function resolveWorkItemTypeOption(
  property: IssueProperty,
  value: IssuePropertyValue | undefined,
): IssuePropertyOption | null {
  if (property.type !== "select" || typeof value !== "string") return null;
  const options = property.config.options ?? [];
  return options.find((opt) => opt.id === value) ?? null;
}

/**
 * Determines whether a custom property is toggled ON for issue cards/rows.
 * "任务类型" defaults to ON unless explicitly hidden in hiddenCardPropertyIds;
 * all other custom properties default to OFF until added to cardPropertyIds.
 */
export function isCardPropertyVisible(
  property: Pick<IssueProperty, "id" | "name" | "type" | "archived">,
  cardPropertyIds: readonly string[],
  hiddenCardPropertyIds: readonly string[] = [],
): boolean {
  if (isWorkItemTypeProperty(property)) {
    return !hiddenCardPropertyIds.includes(property.id);
  }
  return cardPropertyIds.includes(property.id);
}
