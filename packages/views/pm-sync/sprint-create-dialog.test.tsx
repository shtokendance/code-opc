import { QueryClient, QueryClientProvider, queryOptions } from "@tanstack/react-query";
import { cleanup, fireEvent, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../test/i18n";
import { SprintCreateDialog } from "./sprint-create-dialog";

const mockBinding = vi.hoisted(() => ({ bound: true as boolean }));
const mockMutate = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/pm-sync", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/pm-sync")>();
  return {
    ...actual,
    pmUserBindingOptions: (wsId: string) =>
      queryOptions({
        queryKey: ["pm-sync", wsId, "user-binding", "feishu_project"],
        queryFn: async () => ({ bound: mockBinding.bound }),
      }),
    useCreatePMSprint: () => ({
      isPending: false,
      mutate: mockMutate,
    }),
  };
});

function renderDialog() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <SprintCreateDialog wsId="ws-1" open onOpenChange={vi.fn()} />
    </QueryClientProvider>,
    { locale: "zh-Hans" },
  );
}

describe("SprintCreateDialog", () => {
  afterEach(() => {
    cleanup();
    mockBinding.bound = true;
    mockMutate.mockReset();
  });

  it("prefills today and +14d dates so typing a name immediately enables submit", async () => {
    renderDialog();

    const startInput = screen.getByLabelText("开始日期") as HTMLInputElement;
    const endInput = screen.getByLabelText("结束日期") as HTMLInputElement;
    const submitBtn = screen.getByRole("button", { name: "创建并同步" });

    expect(startInput.value).toMatch(/^\d{4}-\d{2}-\d{2}$/);
    expect(endInput.value).toMatch(/^\d{4}-\d{2}-\d{2}$/);

    const startDate = new Date(`${startInput.value}T00:00:00`);
    const endDate = new Date(`${endInput.value}T00:00:00`);
    const diffDays = Math.round((endDate.getTime() - startDate.getTime()) / 86_400_000);
    expect(diffDays).toBe(14);
    expect(submitBtn).toBeDisabled();

    fireEvent.change(screen.getByLabelText("迭代名称"), {
      target: { value: "测试迭代" },
    });
    expect(submitBtn).toBeEnabled();
  });

  it("disables submit when end date is earlier than start date", () => {
    renderDialog();

    fireEvent.change(screen.getByLabelText("迭代名称"), {
      target: { value: "测试迭代" },
    });
    const submitBtn = screen.getByRole("button", { name: "创建并同步" });
    expect(submitBtn).toBeEnabled();

    fireEvent.change(screen.getByLabelText("开始日期"), {
      target: { value: "2026-12-15" },
    });
    fireEvent.change(screen.getByLabelText("结束日期"), {
      target: { value: "2026-12-13" },
    });
    expect(submitBtn).toBeDisabled();
  });

  it("disables submit and shows unbound hint when user is not bound to Feishu Project", async () => {
    mockBinding.bound = false;
    renderDialog();

    expect(
      await screen.findByText(/请先绑定你的飞书项目账号/),
    ).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("迭代名称"), {
      target: { value: "测试迭代" },
    });
    expect(screen.getByRole("button", { name: "创建并同步" })).toBeDisabled();
  });
});
