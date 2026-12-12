import { useLayoutEffect, useState } from "react";
import { Bot, FolderOpen, Gauge, LoaderCircle, Minus, Plus, RefreshCw, Route, Search, SquareTerminal, X, Zap } from "lucide-react";
import { api } from "../lib/api";
import { cn } from "../lib/format";
import { useOpsAgent } from "../lib/agent";
import { SortOverlay, useSortable } from "../lib/sortable";
import { toast, useApp, type TermTab } from "../lib/store";
import { openFilesWindow, useTermUI } from "../lib/term";
import { Button, Empty, IconButton, Kbd, StatusDot } from "../components/ui";
import { ServerAddr, ServerAvatar } from "../components/widgets";
import { XTermView } from "../components/XTermView";
import { QuickPanel } from "../components/QuickCommands";
import { OPS_MIN_W, OpsPanel } from "../components/OpsPanel";
import { INFO_W, InfoPanel } from "../components/InfoPanel";

// 侧边面板和终端并排时，终端至少保留这么宽（约 60 列）。放不下就让面板盖在终端上面，而不是把终端挤窄：
// 终端太窄时命令和提示符会折成好几行，之后再变宽，Shell 重画命令行时很容易错位。
const MIN_TERM_W = 520;
const QUICK_W = 272;

/**
 * 元素的宽度；元素被隐藏（宽度为 0）时保留上一次的值。
 * 返回的第一项挂在元素的 ref 上：元素是后来才渲染出来的（打开第一个终端之后），所以用回调而不是 useRef。
 */
function useWidth<T extends HTMLElement>(): [(el: T | null) => void, number] {
  const [el, setEl] = useState<T | null>(null);
  const [w, setW] = useState(0);
  useLayoutEffect(() => {
    if (!el) return;
    const read = () => el.offsetWidth > 0 && setW(el.offsetWidth);
    read();
    const ro = new ResizeObserver(read);
    ro.observe(el);
    return () => ro.disconnect();
  }, [el]);
  return [setEl, w];
}

function QuickConnect({ onPick }: { onPick: (id: string) => void }) {
  const { servers, status } = useApp();
  const [q, setQ] = useState("");
  const list = servers.filter((s) => (s.name + s.host + s.group).toLowerCase().includes(q.toLowerCase()));
  return (
    <div className="w-[300px] max-w-[calc(100vw-32px)]">
      <div className="flex items-center gap-2 border-b border-line px-3 py-2">
        <Search size={14} className="text-muted" />
        <input autoFocus value={q} onChange={(e) => setQ(e.target.value)} placeholder="搜索服务器" className="h-6 min-w-0 flex-1 bg-transparent text-[13px] outline-none placeholder:text-muted" />
      </div>
      <div className="max-h-[min(320px,60vh)] overflow-y-auto p-1">
        {list.length === 0 && <div className="py-6 text-center text-[12.5px] text-muted">没有服务器</div>}
        {list.map((s) => (
          <button key={s.id} type="button" onClick={() => onPick(s.id)} className="flex h-10 w-full items-center gap-2.5 rounded-lg px-2 text-left hover:bg-panel3">
            <StatusDot status={status[s.id]?.status} />
            <span className="truncate text-[13px]">{s.name}</span>
            <ServerAddr server={s} user={false} port={false} className="ml-auto truncate font-mono text-[11.5px] text-muted" />
          </button>
        ))}
      </div>
    </div>
  );
}

export default function Terminals() {
  const { terms, activeTerm, setActiveTerm, closeTab, openTerminal, reconnectTab, servers, status, settings, loadSettings } = useApp();
  const { side, toggleSide, setSide } = useTermUI();
  const [picker, setPicker] = useState(false);
  const [rowRef, rowW] = useWidth<HTMLDivElement>();
  // 放得下「面板 + 最小宽度的终端」时并排显示，否则面板盖在终端上面
  const docked = rowW >= (side === "quick" ? QUICK_W : side === "info" ? INFO_W : OPS_MIN_W) + MIN_TERM_W;
  const active = terms.find((t) => t.key === activeTerm) ?? terms[0];
  // 每台服务器上「AI 运维」对话的状态，显示在终端标签上
  const aiState = useOpsAgent((s) => {
    const out: Record<string, "running" | "waiting"> = {};
    for (const x of s.sessions) {
      if (!x.serverId || !s.running[x.id]) continue;
      out[x.serverId] = (s.waiting[x.id] ?? 0) > 0 ? "waiting" : (out[x.serverId] ?? "running");
    }
    return JSON.stringify(out);
  });
  const ai = JSON.parse(aiState) as Record<string, "running" | "waiting">;
  // 按住标签拖动，调整标签的先后顺序
  const sortTabs = useSortable({
    ids: terms.map((t) => t.key),
    axis: "x",
    onReorder: (keys) => useApp.setState({ terms: keys.map((k) => terms.find((t) => t.key === k)).filter((t): t is TermTab => !!t) }),
  });

  const changeFont = async (delta: number) => {
    if (!settings) return;
    const next = { ...settings, terminal: { ...settings.terminal, fontSize: Math.min(28, Math.max(10, settings.terminal.fontSize + delta)) } };
    try {
      await api.SaveSettings(next, "", false);
      await loadSettings();
    } catch (e) {
      toast.error("保存失败", e);
    }
  };

  if (terms.length === 0) {
    return (
      <div className="h-full overflow-y-auto">
        <div className="mx-auto max-w-[920px] px-4 pt-8 pb-6 @2xl:px-7 @2xl:pt-14">
          <Empty
            icon={SquareTerminal}
            title="打开一个终端"
            description={
              <span>
                选择下面的服务器开始会话，或在任意页面按 <Kbd>Ctrl</Kbd> <Kbd>K</Kbd> 搜索并连接。支持多标签、右键菜单、查找，旁边可以直接让 AI 帮你操作这台服务器。
              </span>
            }
          />
          <div className="grid grid-cols-[repeat(auto-fill,minmax(min(260px,100%),1fr))] gap-3">
            {servers.map((s) => (
              <button
                key={s.id}
                type="button"
                onClick={() => openTerminal(s.id)}
                className="card flex items-center gap-3 p-3.5 text-left transition-colors hover:border-accent/40"
              >
                <ServerAvatar name={s.name} avatar={s.avatar} size={36} />
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-2">
                    <span className="truncate text-[13.5px] font-medium">{s.name}</span>
                    <StatusDot status={status[s.id]?.status} />
                  </div>
                  <ServerAddr server={s} className="block truncate font-mono text-[11.5px] text-muted" />
                </div>
                <SquareTerminal size={16} className="shrink-0 text-muted" />
              </button>
            ))}
          </div>
        </div>
      </div>
    );
  }

  // 一个终端标签。slot：正在被拖动，原地只留一个空位；ghost：跟着指针走的那一份
  const tabView = (t: TermTab, mode: "normal" | "slot" | "ghost") => {
    const isActive = t.key === active?.key;
    const aiMark = ai[t.serverId];
    return (
      <div
        key={t.key}
        {...(mode === "ghost" ? {} : sortTabs.itemProps(t.key))}
        onClick={() => setActiveTerm(t.key)}
        onMouseDown={(e) => {
          // 和浏览器的标签一样，按下就切换过去（拖动之后松手不再算一次点击）；
          // 同时不让这次按下把输入焦点从终端里带走，拖完标签可以接着打字
          if (e.button === 0 && !(e.target as HTMLElement).closest("button")) {
            e.preventDefault();
            setActiveTerm(t.key);
          }
          if (e.button === 1) {
            e.preventDefault();
            closeTab(t.key);
          }
        }}
        className={cn(
          "group flex h-[30px] max-w-[220px] shrink-0 items-center gap-2 rounded-lg border pr-1 pl-2.5 text-[12.5px] transition-colors",
          isActive || mode === "ghost" ? "border-line2 bg-panel text-fg shadow-sm" : "border-transparent text-muted hover:bg-panel2 hover:text-fg2",
          mode === "slot" && "border-dashed border-accent/50 bg-transparent shadow-none [&>*]:invisible",
          mode === "ghost" && "h-full w-full max-w-none",
        )}
      >
        {t.state === "connecting" ? (
          <LoaderCircle size={12} className="shrink-0 animate-spin text-accent" />
        ) : (
          <span className={cn("h-2 w-2 shrink-0 rounded-full", t.state === "open" ? "bg-ok" : "bg-muted/60")} />
        )}
        <span className="truncate">{t.title}</span>
        {aiMark && (
          <span title={aiMark === "waiting" ? "AI 在等你批准一个操作" : "AI 正在这台服务器上处理"} className={cn("flex shrink-0 items-center", aiMark === "waiting" ? "text-warn" : "animate-pulse text-accent")}>
            <Bot size={12} />
          </span>
        )}
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation();
            closeTab(t.key);
          }}
          className="flex h-5 w-5 shrink-0 items-center justify-center rounded-md text-muted opacity-60 hover:bg-panel3 hover:text-fg group-hover:opacity-100"
        >
          <X size={12} />
        </button>
      </div>
    );
  };

  // 工具栏按钮：窗口较窄时只显示图标
  const label = (text: string) => <span className="hidden @[840px]/term:inline">{text}</span>;

  return (
    <div className="@container/term flex h-full flex-col">
      <div className="flex h-[42px] shrink-0 items-center gap-1 border-b border-line bg-bg2 px-2">
        <div className="relative flex min-w-0 items-center gap-1 overflow-x-auto" data-term-tabs>
          {sortTabs.order.map((key) => {
            const t = terms.find((x) => x.key === key);
            return t ? tabView(t, sortTabs.draggingId === key ? "slot" : "normal") : null;
          })}
          <SortOverlay sortable={sortTabs} className="sort-flat">
            {(key) => {
              const t = terms.find((x) => x.key === key);
              return t ? tabView(t, "ghost") : null;
            }}
          </SortOverlay>
        </div>
        {/* 新建按钮放在滚动容器之外：容器的 overflow 会把下拉列表裁掉 */}
        <div className="flex min-w-[28px] flex-1 items-center">
          <div className="relative">
            <IconButton icon={Plus} size="sm" tip="新建终端" tipPos="bottom" onClick={() => setPicker((v) => !v)} />
            {picker && (
              <>
                <div className="fixed inset-0 z-20" onClick={() => setPicker(false)} />
                <div className="absolute top-full left-0 z-30 mt-1 animate-pop rounded-xl border border-line2 bg-panel2 shadow-2xl">
                  <QuickConnect
                    onPick={(id) => {
                      setPicker(false);
                      openTerminal(id);
                    }}
                  />
                </div>
              </>
            )}
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-0.5 pl-1">
          {active?.state === "closed" && (
            <>
              <Button size="sm" variant="soft" icon={RefreshCw} onClick={() => reconnectTab(active.key)} title="重新连接">
                {label("重新连接")}
              </Button>
              <Button size="sm" variant="ghost" icon={Route} onClick={() => useApp.getState().openRoute(active.serverId)} title="直连不通时，换一条线路连接：经跳板机，或经本地 / HTTP / SOCKS5 代理">
                {label("换线路")}
              </Button>
            </>
          )}
          <Button size="sm" variant="ghost" icon={FolderOpen} onClick={() => active && void openFilesWindow(active.serverId)} title="在独立窗口里打开这台服务器的文件管理（上传、下载、在线编辑，支持拖拽上传）">
            {label("文件")}
          </Button>
          <Button size="sm" variant={side === "info" ? "soft" : "ghost"} icon={Gauge} onClick={() => toggleSide("info")} title="显示 / 收起这台服务器的运行情况：负载、CPU、内存、进程、网络、磁盘" data-info-button>
            {label("服务器信息")}
          </Button>
          <Button size="sm" variant={side === "ai" ? "soft" : "ghost"} icon={Bot} onClick={() => toggleSide("ai")} title="和 AI 对话，让它帮你操作当前这台服务器">
            {label("AI 运维")}
          </Button>
          <Button size="sm" variant={side === "quick" ? "soft" : "ghost"} icon={Zap} onClick={() => toggleSide("quick")} title="显示 / 收起快捷命令面板">
            {label("快捷命令")}
          </Button>
          <div className="hidden items-center @[560px]/term:flex">
            <span className="mx-1 h-4 w-px bg-line2" />
            <IconButton icon={Minus} size="sm" tip="缩小字号" tipPos="bottom" onClick={() => changeFont(-1)} />
            <span className="w-7 text-center text-[11.5px] text-muted">{settings?.terminal.fontSize ?? 14}</span>
            <IconButton icon={Plus} size="sm" tip="放大字号" tipPos="bottom" onClick={() => changeFont(1)} />
          </div>
        </div>
      </div>
      <div ref={rowRef} className="relative flex min-h-0 flex-1">
        <div className="relative min-h-0 min-w-0 flex-1">
          {[...terms]
            .sort((a, b) => Number(a.key.slice(4)) - Number(b.key.slice(4)))
            .map((t) => (
              <div key={t.key} className={cn("absolute inset-0", t.key === active?.key ? "visible" : "invisible")}>
                <XTermView tab={t} active={t.key === active?.key} />
              </div>
            ))}
        </div>
        {/* 右侧面板：窗口够宽时并排显示，窗口较窄时盖在终端上面 */}
        {side && (
          <div className={cn("flex max-w-full justify-end", !docked && "absolute inset-y-0 right-0 z-10 shadow-2xl @max-[560px]/term:left-0")} data-side-docked={docked}>
            {side === "quick" ? (
              <QuickPanel onClose={() => setSide(null)} />
            ) : side === "info" ? (
              <InfoPanel tab={active} onClose={() => setSide(null)} />
            ) : (
              <OpsPanel tab={active} onClose={() => setSide(null)} maxWidth={docked ? rowW - MIN_TERM_W : undefined} />
            )}
          </div>
        )}
      </div>
    </div>
  );
}
