import { useEffect, useMemo, useState, type ReactNode } from "react";
import { ArrowDown, ArrowUp, Gauge, RefreshCw, TableProperties, X } from "lucide-react";
import { api, errText, type Sample, type Server, type ServerInfo } from "../lib/api";
import { cn, formatBytes, formatDuration, formatRate, loadTone, timeAgo } from "../lib/format";
import { chartWindow, liveState, useMonitorError, useMonitorWatch, useNow, useSeries } from "../lib/monitor";
import { useApp, type TermTab } from "../lib/store";
import { LiveChart, niceMax, SERIES_COLORS } from "./charts";
import { Button, Callout, IconButton, Meter, Modal, Spinner, StatusDot } from "./ui";
import { ServerAddr, useMask } from "./widgets";

// 终端旁边的「服务器信息」面板：当前这台服务器的运行时长、负载、CPU、内存、进程、网络和磁盘，每隔几秒刷新；
// 「详细信息」里是完整的一份（系统与内核、CPU 型号和占用细分、各网卡流量、全部挂载点）。

export const INFO_W = 300;
/** 面板开着时多久刷新一次（毫秒）；出错后放慢，免得对着连不上的服务器反复重试 */
const REFRESH_MS = 5000;
const RETRY_MS = 15000;

/** 百分比：10 以下保留一位小数（整数不带 .0） */
const pct = (v: number) => `${v >= 10 ? Math.round(v) : Number(v.toFixed(1))}%`;

type Proc = ServerInfo["topProcs"][number];
/** 进程占用的内存：能读到字节数时显示字节数（内核线程不占内存，显示 0），否则显示占物理内存的百分比 */
function procMem(p: Proc, list: Proc[]) {
  if (list.some((x) => x.rss > 0)) return p.rss ? formatBytes(p.rss) : "0";
  return `${p.mem.toFixed(1)}%`;
}
const toneText = { accent: "text-fg2", warn: "text-warn", bad: "text-bad" };

/** 页面是否可见（窗口最小化时不必刷新） */
function useVisible() {
  const [visible, setVisible] = useState(!document.hidden);
  useEffect(() => {
    const h = () => setVisible(!document.hidden);
    document.addEventListener("visibilitychange", h);
    return () => document.removeEventListener("visibilitychange", h);
  }, []);
  return visible;
}

/** 每隔几秒取一次服务器的系统信息；active 为 false 时暂停（保留上一次的结果） */
function useLiveInfo(serverId: string | undefined, active: boolean) {
  const [info, setInfo] = useState<ServerInfo | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [round, setRound] = useState(0);
  useEffect(() => {
    setInfo(null);
    setError("");
  }, [serverId]);
  useEffect(() => {
    if (!serverId || !active) return;
    let stopped = false;
    let timer = 0;
    const run = async () => {
      setLoading(true);
      let failed = false;
      try {
        const v = await api.GetServerLive(serverId);
        if (stopped) return;
        setInfo(v);
        setError("");
      } catch (e) {
        if (stopped) return;
        failed = true;
        setError(errText(e));
      }
      setLoading(false);
      timer = window.setTimeout(run, failed ? RETRY_MS : REFRESH_MS);
    };
    void run();
    return () => {
      stopped = true;
      window.clearTimeout(timer);
      setLoading(false);
    };
  }, [serverId, active, round]);
  return { info, error, loading, refresh: () => setRound((n) => n + 1) };
}

function Section({ title, right, children }: { title: string; right?: ReactNode; children: ReactNode }) {
  return (
    <section className="border-t border-line px-3 py-2.5">
      <div className="mb-1.5 flex h-5 items-center justify-between gap-2">
        <span className="text-[11.5px] font-semibold tracking-wide text-muted">{title}</span>
        {right}
      </div>
      {children}
    </section>
  );
}

function Usage({ label, value, text }: { label: string; value: number; text: string }) {
  return (
    <div data-usage={label}>
      <div className="mb-1 flex items-baseline justify-between gap-2 text-[12px]">
        <span className="text-fg2">{label}</span>
        <span className="truncate text-muted tabular-nums">{text}</span>
      </div>
      <Meter value={value} height={5} />
    </div>
  );
}

/** 把实时采样和几秒一次的系统信息合成界面上要显示的几个数：有实时采样时用它（更新得更勤） */
function summarize(info: ServerInfo | null, live: Sample | undefined) {
  const memTotal = live?.memTotal || info?.memTotal || 0;
  const memUsed = live ? live.memUsed : info ? info.memTotal - info.memAvailable : 0;
  const swapTotal = live?.swapTotal ?? info?.swapTotal ?? 0;
  const swapUsed = live ? live.swapUsed : info ? info.swapTotal - info.swapFree : 0;
  const real = (info?.nets ?? []).filter((n) => !n.virtual);
  return {
    cpu: live?.cpu ?? info?.cpuUsage ?? 0,
    load: live?.load ?? info?.load ?? [0, 0, 0],
    cpus: live?.cpus || info?.cpus || 1,
    memTotal,
    memUsed,
    memPct: memTotal ? (memUsed * 100) / memTotal : 0,
    swapTotal,
    swapUsed,
    swapPct: swapTotal ? (swapUsed * 100) / swapTotal : 0,
    hasNet: live ? live.hasNet : real.length > 0,
    rx: live?.hasNet ? live.netRx : real.reduce((n, x) => n + x.rxRate, 0),
    tx: live?.hasNet ? live.netTx : real.reduce((n, x) => n + x.txRate, 0),
  };
}

export function InfoPanel({ tab, onClose }: { tab: TermTab | undefined; onClose: () => void }) {
  const { servers, status, settings, page } = useApp();
  const server = servers.find((s) => s.id === tab?.serverId);
  const visible = useVisible();
  // 终端页被切走后仍然留在页面里（保持连接），这时不刷新
  const active = !!server && tab?.state === "open" && page === "terminal" && visible;
  const { info, error, loading, refresh } = useLiveInfo(server?.id, active);
  const [sort, setSort] = useState<"cpu" | "mem">("cpu");
  const [detail, setDetail] = useState(false);

  // 实时监控开着时，CPU、内存、网络用它的采样（每隔一两秒一次），并画流量曲线
  const monitorOn = !(settings?.general.monitorOff ?? true);
  const interval = settings?.general.monitorInterval ?? 3;
  useMonitorWatch("terminfo", server && active ? [server.id] : [], monitorOn);
  const series = useSeries(server?.id);
  const liveErr = useMonitorError(server?.id);
  const now = useNow(1000);
  const last = series[series.length - 1];
  const live = monitorOn && active && liveState(last, liveErr, now, interval) === "live" ? last : undefined;
  const chart = useMemo(() => ({ times: series.map((s) => s.time), rx: series.map((s) => s.netRx), tx: series.map((s) => s.netTx), hasNet: series.some((s) => s.hasNet) }), [series]);

  const showChart = monitorOn && chart.hasNet;
  const sum = summarize(info, live);
  const procs = (sort === "cpu" ? info?.topProcs : info?.topMem) ?? [];
  const st = server ? status[server.id] : undefined;

  return (
    <aside className="flex h-full max-w-full shrink-0 flex-col border-l border-line bg-bg2" style={{ width: INFO_W }} data-info-panel>
      <div className="flex h-10 shrink-0 items-center gap-1 border-b border-line pr-1.5 pl-3">
        <Gauge size={14} className="shrink-0 text-accent" />
        <span className="flex-1 truncate text-[12.5px] font-semibold">服务器信息</span>
        <IconButton icon={RefreshCw} size="sm" title="立即刷新" loading={loading && !info} disabled={!active} onClick={refresh} />
        <IconButton icon={TableProperties} size="sm" title="详细信息：系统、CPU、内存、各网卡、全部挂载点" disabled={!info} onClick={() => setDetail(true)} data-info-detail />
        <IconButton icon={X} size="sm" title="收起面板" onClick={onClose} />
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto">
        {!server ? (
          <div className="px-4 py-10 text-center text-[12.5px] leading-relaxed text-muted">打开一个终端后，这里显示那台服务器的运行情况。</div>
        ) : (
          <>
            <div className="space-y-1 px-3 py-2.5">
              <div className="flex items-center gap-2">
                <span className="truncate text-[13px] font-semibold">{server.name}</span>
                <StatusDot status={st?.status} />
                {st?.status === "online" && <span className="shrink-0 text-[11.5px] text-muted tabular-nums">{st.latency} ms</span>}
              </div>
              <div className="flex">
                <ServerAddr server={server} user={false} port={false} copy className="font-mono text-[12px] text-muted" />
              </div>
              {info?.os && (
                <div className="truncate text-[11.5px] text-muted" title={`${info.os} · ${info.kernel} · ${info.arch}`}>
                  {info.os} · {info.arch}
                </div>
              )}
            </div>
            {tab?.state !== "open" && <div className="border-t border-line px-3 py-2 text-[12px] text-muted">{tab?.state === "connecting" ? "正在连接，连上之后开始显示…" : "终端已经断开，信息不再刷新。重新连接后继续。"}</div>}
            {error && !info ? (
              <div className="px-3 pb-3">
                <Callout tone="bad" title="读取不到服务器信息" action={<Button size="sm" onClick={refresh}>重试</Button>}>
                  {error}
                </Callout>
              </div>
            ) : !info ? (
              active && (
                <div className="flex items-center justify-center gap-2 py-10 text-[12.5px] text-muted">
                  <Spinner /> 正在读取…
                </div>
              )
            ) : (
              <>
                <Section
                  title="运行"
                  right={
                    <span className="text-[12px] text-fg2 tabular-nums" title="开机以来的时间">
                      {formatDuration(info.uptime)}
                    </span>
                  }
                >
                  <div className="mb-2 flex items-baseline justify-between text-[12px]" title={`1 分钟、5 分钟、15 分钟的平均负载；这台服务器有 ${sum.cpus} 个核心，负载超过这个数说明忙不过来`}>
                    <span className="text-fg2">负载</span>
                    <span className={cn("tabular-nums", toneText[loadTone(sum.load[0] ?? 0, sum.cpus)])}>{sum.load.map((l) => l.toFixed(2)).join("  ")}</span>
                  </div>
                  <div className="space-y-2">
                    <Usage label="CPU" value={sum.cpu} text={`${pct(sum.cpu)} · ${sum.cpus} 核`} />
                    <Usage label="内存" value={sum.memPct} text={`${pct(sum.memPct)} · ${formatBytes(sum.memUsed)} / ${formatBytes(sum.memTotal)}`} />
                    <Usage label="交换" value={sum.swapPct} text={sum.swapTotal ? `${pct(sum.swapPct)} · ${formatBytes(sum.swapUsed)} / ${formatBytes(sum.swapTotal)}` : "未启用"} />
                  </div>
                </Section>

                <Section
                  title="进程"
                  right={
                    <div className="flex items-center gap-0.5 text-[11.5px]" data-proc-sort>
                      {(["cpu", "mem"] as const).map((k) => (
                        <button key={k} type="button" onClick={() => setSort(k)} title={k === "cpu" ? "按当前占用的 CPU 排序" : "按占用的内存排序"} className={cn("h-5 rounded px-1.5 transition-colors", sort === k ? "bg-accent/15 text-accent" : "text-muted hover:text-fg2")}>
                          {k === "cpu" ? "CPU" : "内存"}
                        </button>
                      ))}
                    </div>
                  }
                >
                  {procs.length === 0 ? (
                    <div className="py-1 text-[12px] text-muted">读取不到进程列表</div>
                  ) : (
                    <table className="w-full table-fixed text-[12px]" data-proc-table>
                      <tbody>
                        {procs.slice(0, 6).map((p) => (
                          <tr key={p.pid} title={`${p.command}（进程号 ${p.pid}）`}>
                            <td className="truncate py-[3px] pr-2 text-fg2">{p.command}</td>
                            <td className={cn("w-[52px] py-[3px] text-right tabular-nums", sort === "cpu" ? "text-fg2" : "text-muted")}>{p.cpu.toFixed(1)}%</td>
                            <td className={cn("w-[68px] py-[3px] text-right tabular-nums", sort === "mem" ? "text-fg2" : "text-muted")}>{procMem(p, procs)}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  )}
                </Section>

                {sum.hasNet && (
                  <Section
                    title="网络"
                    right={
                      // 有流量曲线时，它的图例上已经标着当前的上下行速度
                      !showChart && (
                      <span className="flex items-center gap-2 text-[12px] tabular-nums">
                        <span className="inline-flex items-center gap-0.5" style={{ color: SERIES_COLORS[1] }} title="上行（发送）">
                          <ArrowUp size={11} />
                          <span className="text-fg2">{formatRate(sum.tx)}</span>
                        </span>
                        <span className="inline-flex items-center gap-0.5" style={{ color: SERIES_COLORS[0] }} title="下行（接收）">
                          <ArrowDown size={11} />
                          <span className="text-fg2">{formatRate(sum.rx)}</span>
                        </span>
                      </span>
                      )
                    }
                  >
                    {showChart ? (
                      <LiveChart
                        times={chart.times}
                        series={[
                          { label: "下行", color: SERIES_COLORS[0], values: chart.rx },
                          { label: "上行", color: SERIES_COLORS[1], values: chart.tx },
                        ]}
                        max={niceMax(Math.max(...chart.rx.slice(-60), ...chart.tx.slice(-60), 0), 1024, 10 * 1024)}
                        format={formatRate}
                        height={72}
                        {...chartWindow(interval)}
                      />
                    ) : (
                      !monitorOn && <div className="text-[11.5px] leading-relaxed text-muted">实时监控关着，这里每 5 秒刷新一次；在「实时监控」页打开后显示流量曲线。</div>
                    )}
                  </Section>
                )}

                <Section title="磁盘" right={<span className="text-[11.5px] text-muted">可用 / 大小</span>}>
                  {info.disks.length === 0 ? (
                    <div className="py-1 text-[12px] text-muted">读取不到磁盘信息</div>
                  ) : (
                    <div className="space-y-2" data-disk-list>
                      {info.disks.map((d) => (
                        <div key={d.mount} title={`${d.device} · 已用 ${formatBytes(d.used)}（${pct(d.usePct)}）`}>
                          <div className="mb-1 flex items-baseline justify-between gap-2 text-[12px]">
                            <span className="truncate font-mono text-fg2">{d.mount}</span>
                            <span className="shrink-0 text-muted tabular-nums">
                              {formatBytes(Math.max(d.size - d.used, 0))} / {formatBytes(d.size)}
                            </span>
                          </div>
                          <Meter value={d.usePct} height={5} />
                        </div>
                      ))}
                    </div>
                  )}
                </Section>

                <div className="border-t border-line px-3 py-2 text-[11.5px] text-muted">
                  {error ? <span className="text-warn">刷新失败，稍后自动重试：{error}</span> : active ? `每 5 秒刷新 · 更新于 ${timeAgo(info.collectedAt)}` : `已暂停刷新 · 更新于 ${timeAgo(info.collectedAt)}`}
                </div>
              </>
            )}
          </>
        )}
      </div>
      {server && info && <SystemInfoModal open={detail} onClose={() => setDetail(false)} server={server} info={info} />}
    </aside>
  );
}

// ---- 详细信息 ----

function Grid({ rows }: { rows: [string, ReactNode][] }) {
  return (
    <div className="grid grid-cols-1 gap-x-8 sm:grid-cols-2">
      {rows.map(([k, v]) => (
        <div key={k} className="flex items-baseline justify-between gap-4 border-b border-line py-1.5 text-[12.5px]">
          <span className="shrink-0 text-muted">{k}</span>
          <span className="selectable min-w-0 text-right break-words text-fg2">{v}</span>
        </div>
      ))}
    </div>
  );
}

/** 一张表：第一列靠左，其余各列靠右（数字） */
function Table({ head, rows, empty, leftCols = 1 }: { head: string[]; rows: ReactNode[][]; empty: string; leftCols?: number }) {
  if (rows.length === 0) return <div className="py-2 text-[12.5px] text-muted">{empty}</div>;
  return (
    <div className="overflow-x-auto">
      <table className="w-full text-[12.5px]">
        <thead>
          <tr className="border-b border-line text-[12px] text-muted">
            {head.map((h, i) => (
              <th key={h} className={cn("px-2 py-1.5 font-medium whitespace-nowrap first:pl-0 last:pr-0", i < leftCols ? "text-left" : "text-right")}>
                {h}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((r, i) => (
            <tr key={i} className="border-b border-line last:border-0">
              {r.map((c, j) => (
                <td key={j} className={cn("px-2 py-1.5 whitespace-nowrap text-fg2 first:pl-0 last:pr-0", j < leftCols ? "text-left" : "text-right tabular-nums")}>
                  {c}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function Block({ title, right, children }: { title: string; right?: ReactNode; children: ReactNode }) {
  return (
    <section data-info-block={title}>
      <div className="mb-1 flex items-center justify-between gap-2">
        <h3 className="text-[13px] font-semibold">{title}</h3>
        {right}
      </div>
      {children}
    </section>
  );
}

export function SystemInfoModal({ open, onClose, server, info }: { open: boolean; onClose: () => void; server: Server; info: ServerInfo }) {
  const mask = useMask();
  // 默认只列真实的磁盘分区：tmpfs、容器的 overlay 这些数量多，又和磁盘用量没有关系
  const [allMounts, setAllMounts] = useState(false);
  const mounts = info.mounts.length ? info.mounts : info.disks;
  const real = mounts.filter((m) => m.mount === "/" || (m.device.startsWith("/dev/") && !m.device.includes("loop")));
  const shown = allMounts ? mounts : real;
  const t = info.cpuTimes;
  const memUsed = info.memTotal - info.memAvailable;
  const procRows = (list: Proc[]) => list.map((p) => [p.command, p.pid, `${p.cpu.toFixed(1)}%`, procMem(p, list)]);
  return (
    <Modal open={open} onClose={onClose} title={`系统信息 · ${server.name}`} description={`更新于 ${timeAgo(info.collectedAt)}，面板开着时每 5 秒刷新一次`} icon={Gauge} size="xl">
      <div className="space-y-5" data-system-info>
        <Block title="系统">
          <Grid
            rows={[
              ["发行版", info.os || "-"],
              ["内核", info.kernel || "-"],
              ["架构", info.arch || "-"],
              ["主机名", mask(info.hostname) || "-"],
              ["运行时长", formatDuration(info.uptime)],
              ["IP 地址", mask(info.ips.join("  ")) || "-"],
              ["进程 / 登录用户", `${info.procs} / ${info.users}`],
              ["负载（1 / 5 / 15 分钟）", info.load.map((l) => l.toFixed(2)).join("  ")],
            ]}
          />
        </Block>

        <Block title="CPU">
          <Table
            head={["型号", "核心数", "主频", "缓存", "BogoMIPS"]}
            empty=""
            rows={[[info.cpuModel || "-", info.cpus, info.cpuMhz ? `${(info.cpuMhz / 1000).toFixed(2)} GHz` : "-", info.cpuCache || "-", info.bogoMips ? info.bogoMips.toFixed(2) : "-"]]}
          />
          <div className="mt-2 grid grid-cols-4 gap-x-4 gap-y-2 sm:grid-cols-8" data-cpu-times>
            {(
              [
                ["用户", t.user, "程序自己的计算"],
                ["系统", t.system, "内核替程序做的事（读写文件、网络等）"],
                ["Nice", t.nice, "调低了优先级的程序"],
                ["空闲", t.idle, "没有事做"],
                ["IO 等待", t.ioWait, "在等磁盘读写：这一项高说明磁盘是瓶颈"],
                ["硬中断", t.irq, "处理硬件发来的中断"],
                ["软中断", t.softIrq, "处理网络收发等延后的中断工作"],
                ["被占用", t.steal, "被同一台宿主机上的其他虚拟机占去的时间：这一项高说明宿主机超卖"],
              ] as [string, number, string][]
            ).map(([k, v, tip]) => (
              <div key={k} title={tip}>
                <div className="text-[11.5px] text-muted">{k}</div>
                <div className="text-[13px] text-fg2 tabular-nums">{v.toFixed(1)}%</div>
              </div>
            ))}
          </div>
        </Block>

        <Block title="内存">
          <Table
            head={["", "总量", "已使用", "使用率", "可用", "缓冲与缓存"]}
            empty=""
            rows={[
              ["内存", formatBytes(info.memTotal), formatBytes(memUsed), pct(info.memTotal ? (memUsed * 100) / info.memTotal : 0), formatBytes(info.memAvailable), formatBytes(info.memCache)],
              info.swapTotal
                ? ["交换", formatBytes(info.swapTotal), formatBytes(info.swapTotal - info.swapFree), pct(((info.swapTotal - info.swapFree) * 100) / info.swapTotal), formatBytes(info.swapFree), "-"]
                : ["交换", "未启用", "-", "-", "-", "-"],
            ]}
          />
        </Block>

        <Block title="网络接口">
          <Table
            head={["名称", "累计发送", "累计接收", "发送速度", "接收速度"]}
            empty="读取不到网卡信息"
            rows={info.nets.map((n) => [
              <span key="n" className={cn("font-mono", n.virtual && "text-muted")} title={n.virtual ? "回环、容器或虚拟网桥的接口，不计入面板上的流量" : undefined}>
                {n.name}
              </span>,
              formatBytes(n.tx),
              formatBytes(n.rx),
              formatRate(n.txRate),
              formatRate(n.rxRate),
            ])}
          />
        </Block>

        <Block
          title="磁盘与挂载点"
          right={
            mounts.length > real.length && (
              <button type="button" className="text-[12px] text-accent hover:underline" onClick={() => setAllMounts((v) => !v)} data-all-mounts>
                {allMounts ? "只看磁盘分区" : `显示全部 ${mounts.length} 个挂载点`}
              </button>
            )
          }
        >
          <Table
            head={["挂载点", "设备", "类型", "大小", "已用", "使用率", "可用"]}
            leftCols={3}
            empty="读取不到磁盘信息"
            rows={shown.map((m) => [
              <span key="m" className="font-mono">
                {m.mount}
              </span>,
              <span key="d" className="font-mono text-muted">
                {m.device}
              </span>,
              m.fsType || "-",
              formatBytes(m.size),
              formatBytes(m.used),
              <span key="p" className="inline-flex items-center justify-end gap-2">
                <Meter value={m.usePct} height={5} className="w-14" />
                <span className="w-9">{pct(m.usePct)}</span>
              </span>,
              formatBytes(m.avail || Math.max(m.size - m.used, 0)),
            ])}
          />
        </Block>

        <div className="grid grid-cols-1 gap-x-8 gap-y-5 lg:grid-cols-2">
          <Block title="占用 CPU 最多的进程">
            <Table head={["命令", "进程号", "CPU", "内存"]} empty="读取不到进程列表" rows={procRows(info.topProcs)} />
          </Block>
          <Block title="占用内存最多的进程">
            <Table head={["命令", "进程号", "CPU", "内存"]} empty="读取不到进程列表" rows={procRows(info.topMem)} />
          </Block>
        </div>
        <p className="text-[12px] leading-relaxed text-muted">进程的 CPU 是采集的那半秒里占一个核心的百分比（和 top 一样，多线程的进程可以超过 100%）；网卡的速度也是那半秒里的平均值。</p>
      </div>
    </Modal>
  );
}
