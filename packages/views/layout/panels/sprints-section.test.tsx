import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { SprintsSection } from "./sprints-section";

const apiMock = vi.hoisted(() => ({
  request: vi.fn(),
}));

vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: apiMock,
}));
vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useWorkspacePaths: () => actual.paths.workspace("acme"),
  };
});

function renderSection(binding: { bound: boolean; bidirectional?: boolean }) {
  apiMock.request.mockImplementation((url: string) => {
    if (url.includes("/binding")) {
      return Promise.resolve({
        bound: binding.bound,
        provider: binding.bound ? "feishu_project" : "",
        sync_direction: binding.bound ? "inbound_only" : "",
        bidirectional: binding.bidirectional ?? false,
      });
    }
    if (url.includes("/user-binding")) {
      return Promise.resolve({
        bound: true,
        binding: {
          id: "ub-1",
          user_id: "u1",
          provider: "feishu_project",
          external_user_id: "ou_1",
          bind_source: "oauth",
          updated_at: "2026-12-01T00:00:00Z",
        },
      });
    }
    return Promise.resolve([]);
  });

  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const adapter: NavigationAdapter = {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/issues",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path) => path,
  };
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <NavigationProvider value={adapter}>
        <SprintsSection wsId="ws-1" />
      </NavigationProvider>
    </QueryClientProvider>,
    { locale: "zh-Hans" },
  );
}

describe("SprintsSection", () => {
  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("shows the create sprint button without muted styling even when sync is inbound-only", async () => {
    renderSection({ bound: true, bidirectional: false });

    const button = await screen.findByRole("button", { name: "新建迭代" });
    expect(button).not.toHaveClass("text-muted-foreground");

    fireEvent.click(button);
    expect(await screen.findByRole("dialog")).toHaveTextContent("新建迭代");
  });

  it("stays hidden when the workspace has no PM binding and no sprints", async () => {
    const { container } = renderSection({ bound: false });

    await waitFor(() => expect(apiMock.request).toHaveBeenCalled());
    expect(container).toBeEmptyDOMElement();
  });
});
