import { useEffect, useState } from "react";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";

export interface GuestApprovalRequest {
  id: string;
  task_id?: string;
  agent_name?: string;
  initiator_id?: string;
  initiator_name?: string;
  tool: string;
  summary: string;
  detail?: string;
  timeout_sec: number;
}

type DesktopApprovalBridge = {
  onApprovalRequest?: (cb: (req: GuestApprovalRequest) => void) => () => void;
  respondApproval?: (id: string, allowed: boolean, rememberForTask: boolean) => Promise<boolean>;
};

export function GuestApprovalDialog() {
  const [queue, setQueue] = useState<GuestApprovalRequest[]>([]);
  const [remainingSec, setRemainingSec] = useState<number>(60);

  const current = queue[0] ?? null;

  useEffect(() => {
    const bridge = (window as unknown as { desktopAPI?: DesktopApprovalBridge }).desktopAPI;
    if (!bridge?.onApprovalRequest) return;
    return bridge.onApprovalRequest((req) => {
      if (!req?.id) return;
      setQueue((prev) => (prev.some((item) => item.id === req.id) ? prev : [...prev, req]));
    });
  }, []);

  useEffect(() => {
    if (!current) return;
    const initial = current.timeout_sec > 0 ? current.timeout_sec : 60;
    setRemainingSec(initial);
    const timer = window.setInterval(() => {
      setRemainingSec((sec) => {
        if (sec <= 1) {
          window.clearInterval(timer);
          setQueue((prev) => prev.filter((item) => item.id !== current.id));
          return 0;
        }
        return sec - 1;
      });
    }, 1000);
    return () => window.clearInterval(timer);
  }, [current?.id, current?.timeout_sec]);

  const handleRespond = (allowed: boolean, rememberForTask: boolean) => {
    if (!current) return;
    const bridge = (window as unknown as { desktopAPI?: DesktopApprovalBridge }).desktopAPI;
    void bridge?.respondApproval?.(current.id, allowed, rememberForTask);
    setQueue((prev) => prev.filter((item) => item.id !== current.id));
  };

  const isMcpApproval = Boolean(current?.tool?.startsWith("mcp:"));

  return (
    <Dialog open={Boolean(current)}>
      <DialogContent className="grid-cols-1 overflow-hidden sm:max-w-lg" showCloseButton={false}>
        <DialogHeader className="min-w-0">
          <DialogTitle>
            {isMcpApproval ? "企业 MCP 调用确认" : "非本机用户调用 · 危险操作确认"}
          </DialogTitle>
          <DialogDescription className="break-words">
            {isMcpApproval ? (
              <>智能体请求调用企业 MCP 服务，请确认是否放行（{remainingSec}s 后自动拒绝）。</>
            ) : (
              <>
                {current?.initiator_name || current?.initiator_id || "其他用户"} 正在通过{" "}
                <span className="font-medium text-foreground">{current?.agent_name || "智能体"}</span>{" "}
                请求在本机执行高风险操作（{remainingSec}s 后自动拒绝）。
              </>
            )}
          </DialogDescription>
        </DialogHeader>

        {current && (
          <div className="min-w-0 space-y-3 text-sm">
            <div className="max-h-32 min-w-0 overflow-y-auto rounded-md border bg-muted/40 p-3">
              <div className="mb-1 text-xs font-medium text-muted-foreground">
                {isMcpApproval ? "服务 / 工具" : `工具：${current.tool}`}
              </div>
              <div className="break-all font-mono text-xs text-foreground">
                {current.summary}
              </div>
            </div>

            {current.detail && (
              <pre className="max-h-48 w-full min-w-0 overflow-auto whitespace-pre-wrap break-all rounded-md border bg-muted/30 p-2.5 font-mono text-xs text-muted-foreground">
                {current.detail}
              </pre>
            )}
          </div>
        )}

        <DialogFooter className="min-w-0 flex-wrap gap-2 sm:justify-end">
          <Button variant="outline" onClick={() => handleRespond(false, false)}>
            拒绝
          </Button>
          <Button variant="secondary" onClick={() => handleRespond(true, true)}>
            {isMcpApproval ? "本次任务允许该服务" : "本会话内允许同类操作"}
          </Button>
          <Button onClick={() => handleRespond(true, false)}>允许本次</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
