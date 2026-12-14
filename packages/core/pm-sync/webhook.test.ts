// @vitest-environment node
import { describe, expect, it } from "vitest";
import { resolvePMWebhookUrl } from "./webhook";

const RELATIVE_PATH = "/api/webhooks/pm/feishu_project/01a26477-30ad-70f3-85da-4ae67eceec94";

describe("resolvePMWebhookUrl", () => {
  it("returns undefined for empty, nullish, or whitespace inputs", () => {
    expect(resolvePMWebhookUrl({})).toBeUndefined();
    expect(resolvePMWebhookUrl({ webhookUrl: undefined })).toBeUndefined();
    expect(resolvePMWebhookUrl({ webhookUrl: null })).toBeUndefined();
    expect(resolvePMWebhookUrl({ webhookUrl: "   " })).toBeUndefined();
  });

  it("returns absolute http and https webhook URLs verbatim", () => {
    const httpsUrl = `https://public.example.com${RELATIVE_PATH}`;
    const httpUrl = `http://10.101.102.116:3080${RELATIVE_PATH}`;
    expect(
      resolvePMWebhookUrl({
        webhookUrl: `  ${httpsUrl}  `,
        apiBaseUrl: "https://other.example.com",
        currentOrigin: "http://localhost:3000",
      }),
    ).toBe(httpsUrl);
    expect(resolvePMWebhookUrl({ webhookUrl: httpUrl })).toBe(httpUrl);
  });

  it("composes relative path using apiBaseUrl and strips trailing slashes", () => {
    expect(
      resolvePMWebhookUrl({
        webhookUrl: RELATIVE_PATH,
        apiBaseUrl: "https://api.example.com",
      }),
    ).toBe(`https://api.example.com${RELATIVE_PATH}`);

    expect(
      resolvePMWebhookUrl({
        webhookUrl: RELATIVE_PATH,
        apiBaseUrl: "  http://10.101.102.116:3088/// ",
        currentOrigin: "http://10.101.102.116:3080",
      }),
    ).toBe(`http://10.101.102.116:3088${RELATIVE_PATH}`);
  });

  it("falls back to currentOrigin when apiBaseUrl is empty or non-http", () => {
    expect(
      resolvePMWebhookUrl({
        webhookUrl: RELATIVE_PATH,
        apiBaseUrl: "",
        currentOrigin: "http://10.101.102.116:3080/",
      }),
    ).toBe(`http://10.101.102.116:3080${RELATIVE_PATH}`);

    expect(
      resolvePMWebhookUrl({
        webhookUrl: RELATIVE_PATH,
        apiBaseUrl: "/api",
        currentOrigin: "https://app.example.com",
      }),
    ).toBe(`https://app.example.com${RELATIVE_PATH}`);
  });

  it("ignores non-http origins (file://, app://) and falls back to raw relative path", () => {
    expect(
      resolvePMWebhookUrl({
        webhookUrl: RELATIVE_PATH,
        apiBaseUrl: "",
        currentOrigin: "file://",
      }),
    ).toBe(RELATIVE_PATH);

    expect(
      resolvePMWebhookUrl({
        webhookUrl: RELATIVE_PATH,
        currentOrigin: "app://-",
      }),
    ).toBe(RELATIVE_PATH);

    expect(
      resolvePMWebhookUrl({
        webhookUrl: "api/webhooks/pm/feishu_project/conn-1",
        apiBaseUrl: "https://api.example.com/",
      }),
    ).toBe("https://api.example.com/api/webhooks/pm/feishu_project/conn-1");
  });
});
