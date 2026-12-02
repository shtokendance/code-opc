import { useEffect, useRef, useState } from "react";
import {
  ArrowLeft,
  ArrowRight,
  ExternalLink,
  Globe,
  RotateCw,
  Square,
  X,
} from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";

export interface BrowserStateEvent {
  session_key: string;
  open: boolean;
  url: string;
  title: string;
  active_action?: string;
  is_agent_controlling: boolean;
  user_taken_over?: boolean;
}

export interface BrowserFrameEvent {
  session_key: string;
  data_url: string;
  width: number;
  height: number;
}

type DesktopBrowserBridge = {
  onBrowserFrame?: (cb: (ev: BrowserFrameEvent) => void) => () => void;
  onBrowserState?: (cb: (ev: BrowserStateEvent) => void) => () => void;
  browserNavigate?: (sessionKey: string, url: string) => Promise<unknown>;
  browserHistory?: (sessionKey: string, op: "back" | "forward" | "reload") => Promise<unknown>;
  browserMouse?: (
    sessionKey: string,
    typ: string,
    button: string,
    x: number,
    y: number,
    deltaX?: number,
    deltaY?: number,
    clickCount?: number,
  ) => Promise<unknown>;
  browserKey?: (
    sessionKey: string,
    typ: string,
    key: string,
    code: string,
    text?: string,
    modifiers?: number,
  ) => Promise<unknown>;
  browserInsertText?: (sessionKey: string, text: string) => Promise<unknown>;
  browserCloseSession?: (sessionKey: string) => Promise<unknown>;
  browserStopControl?: (sessionKey: string) => Promise<unknown>;
  browserResumeControl?: (sessionKey: string) => Promise<unknown>;
  openExternal?: (url: string) => void;
};

interface SessionView {
  sessionKey: string;
  url: string;
  title: string;
  activeAction: string;
  isAgentControlling: boolean;
  userTakenOver: boolean;
  frameDataUrl: string;
  frameWidth: number;
  frameHeight: number;
}

function getBridge(): DesktopBrowserBridge | undefined {
  return (window as unknown as { desktopAPI?: DesktopBrowserBridge }).desktopAPI;
}

function mouseButtonName(btn: number): string {
  if (btn === 1) return "middle";
  if (btn === 2) return "right";
  return "left";
}

function keyModifiers(e: React.KeyboardEvent): number {
  let m = 0;
  if (e.altKey) m |= 1;
  if (e.ctrlKey) m |= 2;
  if (e.metaKey) m |= 4;
  if (e.shiftKey) m |= 8;
  return m;
}

export function BrowserSidePane() {
  const [sessions, setSessions] = useState<Record<string, SessionView>>({});
  const [activeKey, setActiveKey] = useState<string>("");
  const [urlInput, setUrlInput] = useState<string>("");
  const [pausedByUser, setPausedByUser] = useState<boolean>(false);

  const imgRef = useRef<HTMLImageElement | null>(null);
  const lastMoveAtRef = useRef<number>(0);

  useEffect(() => {
    const bridge = getBridge();
    if (!bridge?.onBrowserState && !bridge?.onBrowserFrame) return;

    const unsubState = bridge.onBrowserState?.((ev) => {
      if (!ev?.session_key) return;
      if (!ev.open) {
        setSessions((prev) => {
          const next = { ...prev };
          delete next[ev.session_key];
          return next;
        });
        setActiveKey((cur) => (cur === ev.session_key ? "" : cur));
        return;
      }
      setSessions((prev) => {
        const cur = prev[ev.session_key];
        return {
          ...prev,
          [ev.session_key]: {
            sessionKey: ev.session_key,
            url: ev.url || cur?.url || "",
            title: ev.title || cur?.title || "",
            activeAction: ev.active_action || "",
            isAgentControlling: Boolean(ev.is_agent_controlling),
            userTakenOver: Boolean(ev.user_taken_over),
            frameDataUrl: cur?.frameDataUrl || "",
            frameWidth: cur?.frameWidth || 1280,
            frameHeight: cur?.frameHeight || 860,
          },
        };
      });
      setActiveKey((cur) => cur || ev.session_key);
      if (ev.is_agent_controlling) {
        setPausedByUser(false);
      }
    });

    const unsubFrame = bridge.onBrowserFrame?.((ev) => {
      if (!ev?.session_key || !ev.data_url) return;
      setSessions((prev) => {
        const cur = prev[ev.session_key];
        return {
          ...prev,
          [ev.session_key]: {
            sessionKey: ev.session_key,
            url: cur?.url || "",
            title: cur?.title || "",
            activeAction: cur?.activeAction || "",
            isAgentControlling: cur?.isAgentControlling || false,
            userTakenOver: cur?.userTakenOver || false,
            frameDataUrl: ev.data_url,
            frameWidth: ev.width > 0 ? ev.width : cur?.frameWidth || 1280,
            frameHeight: ev.height > 0 ? ev.height : cur?.frameHeight || 860,
          },
        };
      });
      setActiveKey((cur) => cur || ev.session_key);
    });

    return () => {
      unsubState?.();
      unsubFrame?.();
    };
  }, []);

  const keys = Object.keys(sessions);
  const currentKey = activeKey && sessions[activeKey] ? activeKey : keys[0] ?? "";
  const current = currentKey ? sessions[currentKey] : null;

  useEffect(() => {
    if (current?.url !== undefined) {
      setUrlInput(current.url);
    }
  }, [current?.url]);

  if (!current) {
    return null;
  }

  const mapPoint = (e: React.MouseEvent<HTMLImageElement>) => {
    const el = imgRef.current;
    if (!el) return null;
    const rect = el.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return null;
    const x = ((e.clientX - rect.left) / rect.width) * current.frameWidth;
    const y = ((e.clientY - rect.top) / rect.height) * current.frameHeight;
    return { x, y };
  };

  const handleNavigate = (e: React.FormEvent) => {
    e.preventDefault();
    const target = urlInput.trim();
    if (!target) return;
    void getBridge()?.browserNavigate?.(current.sessionKey, target);
  };

  return (
    <aside
      aria-label="内置浏览器"
      className="flex h-full w-[440px] shrink-0 flex-col border-l bg-background lg:w-[520px]"
    >
      {/* Top tab / title strip */}
      <div className="flex h-10 shrink-0 items-center justify-between gap-2 border-b px-3">
        <div className="flex min-w-0 items-center gap-1.5 text-caption font-medium">
          <Globe className="size-3.5 shrink-0 text-muted-foreground" />
          <span className="truncate">{current.title || current.url || "浏览器"}</span>
        </div>
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          aria-label="关闭浏览器"
          onClick={() => void getBridge()?.browserCloseSession?.(current.sessionKey)}
        >
          <X className="size-3.5" />
        </Button>
      </div>

      {/* Navigation bar */}
      <div className="flex shrink-0 items-center gap-1 border-b px-2 py-1.5">
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          aria-label="后退"
          onClick={() => void getBridge()?.browserHistory?.(current.sessionKey, "back")}
        >
          <ArrowLeft className="size-3.5" />
        </Button>
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          aria-label="前进"
          onClick={() => void getBridge()?.browserHistory?.(current.sessionKey, "forward")}
        >
          <ArrowRight className="size-3.5" />
        </Button>
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          aria-label="刷新"
          onClick={() => void getBridge()?.browserHistory?.(current.sessionKey, "reload")}
        >
          <RotateCw className="size-3.5" />
        </Button>
        <form onSubmit={handleNavigate} className="min-w-0 flex-1">
          <input
            type="text"
            value={urlInput}
            onChange={(e) => setUrlInput(e.target.value)}
            placeholder="输入网址..."
            className="h-7 w-full rounded-md border bg-muted/40 px-2.5 text-caption text-foreground outline-none focus:border-ring"
          />
        </form>
        {current.url && (
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label="在系统浏览器中打开"
            onClick={() => {
              const bridge = getBridge();
              if (bridge?.openExternal) {
                bridge.openExternal(current.url);
              } else {
                window.open(current.url, "_blank", "noopener,noreferrer");
              }
            }}
          >
            <ExternalLink className="size-3.5" />
          </Button>
        )}
      </div>

      {/* Screencast viewport */}
      <div className="relative flex min-h-0 flex-1 items-center justify-center overflow-auto bg-muted/20 p-2">
        {current.isAgentControlling && current.activeAction && !pausedByUser && (
          <div className="pointer-events-none absolute top-3 left-1/2 z-10 flex max-w-[90%] -translate-x-1/2 items-center gap-2 rounded-full border bg-background/95 px-3 py-1 text-caption shadow-sm backdrop-blur">
            <span className="size-2 shrink-0 animate-pulse rounded-full bg-emerald-500" />
            <span className="truncate">{current.activeAction}</span>
          </div>
        )}

        {current.frameDataUrl ? (
          <img
            ref={imgRef}
            src={current.frameDataUrl}
            alt={current.title || "Browser viewport"}
            tabIndex={0}
            draggable={false}
            className="max-h-full max-w-full cursor-pointer select-none rounded border bg-white object-contain shadow-xs outline-none focus:ring-2 focus:ring-ring/40"
            onMouseDown={(e) => {
              e.currentTarget.focus();
              const pt = mapPoint(e);
              if (!pt) return;
              void getBridge()?.browserMouse?.(
                current.sessionKey,
                "mousePressed",
                mouseButtonName(e.button),
                pt.x,
                pt.y,
                0,
                0,
                1,
              );
            }}
            onMouseUp={(e) => {
              const pt = mapPoint(e);
              if (!pt) return;
              void getBridge()?.browserMouse?.(
                current.sessionKey,
                "mouseReleased",
                mouseButtonName(e.button),
                pt.x,
                pt.y,
                0,
                0,
                1,
              );
            }}
            onMouseMove={(e) => {
              const now = Date.now();
              if (now - lastMoveAtRef.current < 33) return;
              lastMoveAtRef.current = now;
              const pt = mapPoint(e);
              if (!pt) return;
              void getBridge()?.browserMouse?.(
                current.sessionKey,
                "mouseMoved",
                "none",
                pt.x,
                pt.y,
              );
            }}
            onWheel={(e) => {
              const pt = mapPoint(e);
              if (!pt) return;
              void getBridge()?.browserMouse?.(
                current.sessionKey,
                "mouseWheel",
                "none",
                pt.x,
                pt.y,
                e.deltaX,
                e.deltaY,
              );
            }}
            onKeyDown={(e) => {
              if (e.nativeEvent.isComposing) return;
              e.preventDefault();
              const text = e.key.length === 1 && !e.ctrlKey && !e.metaKey ? e.key : "";
              void getBridge()?.browserKey?.(
                current.sessionKey,
                "keyDown",
                e.key,
                e.code,
                text,
                keyModifiers(e),
              );
            }}
            onKeyUp={(e) => {
              if (e.nativeEvent.isComposing) return;
              void getBridge()?.browserKey?.(
                current.sessionKey,
                "keyUp",
                e.key,
                e.code,
                "",
                keyModifiers(e),
              );
            }}
            onCompositionEnd={(e) => {
              if (e.data) {
                void getBridge()?.browserInsertText?.(current.sessionKey, e.data);
              }
            }}
          />
        ) : (
          <div className="flex flex-col items-center gap-2 text-caption text-muted-foreground">
            <Globe className="size-6 opacity-40" />
            <span>正在加载网页画面...</span>
          </div>
        )}

        <div className="pointer-events-none-wrapper absolute bottom-3 left-1/2 z-10 -translate-x-1/2">
          {current.userTakenOver ? (
            <Button
              type="button"
              size="sm"
              variant="secondary"
              className="rounded-full border shadow-md"
              onClick={() => {
                setPausedByUser(false);
                void getBridge()?.browserResumeControl?.(current.sessionKey);
              }}
            >
              已接管 · 点击恢复 Agent 控制
            </Button>
          ) : (
            <Button
              type="button"
              size="sm"
              variant="destructive"
              className="rounded-full shadow-md"
              onClick={() => {
                setPausedByUser(true);
                void getBridge()?.browserStopControl?.(current.sessionKey);
              }}
            >
              <Square className="size-3 fill-current" />
              停止
            </Button>
          )}
        </div>
      </div>
    </aside>
  );
}
