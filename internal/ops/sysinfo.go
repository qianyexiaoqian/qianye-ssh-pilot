package ops

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"sshpilot/internal/sshx"
)

type DiskInfo struct {
	Mount  string  `json:"mount"`
	Device string  `json:"device"`
	Size   int64   `json:"size"`
	Used   int64   `json:"used"`
	UsePct float64 `json:"usePct"`
	// 下面两项只有系统信息里的挂载点列表（Mounts）才有
	Avail  int64  `json:"avail"`
	FSType string `json:"fsType"`
}

type ProcInfo struct {
	PID     int     `json:"pid"`
	Command string  `json:"command"`
	CPU     float64 `json:"cpu"` // 占一个核心的百分比（和 top 一样，多线程的进程可以超过 100）
	Mem     float64 `json:"mem"` // 占物理内存的百分比
	RSS     int64   `json:"rss"` // 占用的物理内存（字节）；用 ps 兜底采集时为 0
}

// NetInfo 是一块网卡的流量：累计值来自 /proc/net/dev，速率由采集时相隔约半秒的两次读数算出。
type NetInfo struct {
	Name    string  `json:"name"`
	Rx      int64   `json:"rx"` // 累计接收（字节）
	Tx      int64   `json:"tx"`
	RxRate  float64 `json:"rxRate"` // 字节/秒
	TxRate  float64 `json:"txRate"`
	Virtual bool    `json:"virtual"` // 回环、容器和虚拟网桥这类不是真实出入口的接口
}

// CPUTimes 是采集的那一小段时间里 CPU 时间的去向（百分比，加起来是 100）。
type CPUTimes struct {
	User    float64 `json:"user"`
	Nice    float64 `json:"nice"`
	System  float64 `json:"system"`
	Idle    float64 `json:"idle"`
	IOWait  float64 `json:"ioWait"`
	IRQ     float64 `json:"irq"`
	SoftIRQ float64 `json:"softIrq"`
	Steal   float64 `json:"steal"` // 被宿主机上其他虚拟机占用
}

type ServerInfo struct {
	Hostname     string     `json:"hostname"`
	OS           string     `json:"os"`
	Kernel       string     `json:"kernel"`
	Arch         string     `json:"arch"`
	CPUModel     string     `json:"cpuModel"`
	CPUMHz       float64    `json:"cpuMhz"`   // 主频（MHz）；ARM 等平台读不到时为 0
	CPUCache     string     `json:"cpuCache"` // 缓存大小，例如 "28160 KB"
	BogoMIPS     float64    `json:"bogoMips"`
	CPUs         int        `json:"cpus"`
	CPUUsage     float64    `json:"cpuUsage"`
	CPUTimes     CPUTimes   `json:"cpuTimes"`
	Uptime       int64      `json:"uptime"`
	Load         []float64  `json:"load"`
	MemTotal     int64      `json:"memTotal"`
	MemAvailable int64      `json:"memAvailable"`
	MemFree      int64      `json:"memFree"`
	MemCache     int64      `json:"memCache"` // 缓冲与缓存（需要时可以回收）
	SwapTotal    int64      `json:"swapTotal"`
	SwapFree     int64      `json:"swapFree"`
	Disks        []DiskInfo `json:"disks"`  // 真实的磁盘分区和根分区（巡检按它判断磁盘用量）
	Mounts       []DiskInfo `json:"mounts"` // df 列出的全部挂载点，带文件系统类型
	Nets         []NetInfo  `json:"nets"`
	IPs          []string   `json:"ips"`
	FailedUnits  []string   `json:"failedUnits"`
	Procs        int        `json:"procs"`
	Users        int        `json:"users"`
	TopProcs     []ProcInfo `json:"topProcs"` // 当前占用 CPU 最多的进程
	TopMem       []ProcInfo `json:"topMem"`   // 占用内存最多的进程
	CollectedAt  int64      `json:"collectedAt"`
}

func (s *ServerInfo) MemUsedPct() float64 {
	if s.MemTotal <= 0 {
		return 0
	}
	return float64(s.MemTotal-s.MemAvailable) * 100 / float64(s.MemTotal)
}

func (s *ServerInfo) SwapUsedPct() float64 {
	if s.SwapTotal <= 0 {
		return 0
	}
	return float64(s.SwapTotal-s.SwapFree) * 100 / float64(s.SwapTotal)
}

// procAwk 从两次 /proc/<pid>/stat 的快照（中间用一行 @@ 隔开）里算出每个进程在这段时间用掉的 CPU 时间。
// 每行输出：进程号|用掉的 CPU 时间（内核的时钟滴答数）|占用的物理内存（字节）|进程名。
// 进程名可以带空格和括号，所以按最后一个右括号来切分；括号后面第 12、13 个字段是用户态和内核态的时间，第 22 个是驻留内存的页数。
const procAwk = `function last(s,   i, j) { i = 0; while ((j = index(substr(s, i + 1), ")")) > 0) i += j; return i }
$0 == "@@" { second = 1; next }
{
  e = last($0); b = index($0, "(")
  if (e == 0 || b < 2) next
  pid = substr($0, 1, b - 2)
  n = split(substr($0, e + 2), f, " ")
  if (n < 22) next
  t = f[12] + f[13]
  if (!second) { t1[pid] = t; next }
  d = (pid in t1) ? t - t1[pid] : 0
  if (d < 0) d = 0
  name = substr($0, b + 1, e - b - 1)
  gsub(/[|=]/, " ", name)
  printf "%s|%d|%.0f|%s\n", pid, d, f[22] * page, name
}`

// collectScript 收集系统信息。设置了环境变量 SSHPILOT_LITE 时只采集经常变化的部分（负载、内存、CPU、网卡、磁盘、进程），
// 跳过主机名、系统版本、失败的服务这些很少变化或采集较慢的内容：终端旁边的「服务器信息」面板每隔几秒刷新一次，用的是这个精简模式。
// 脚本通过标准输入交给 sh 执行，里面可以放心使用单引号。
const collectScript = `export LC_ALL=C
dfx() { if command -v timeout >/dev/null 2>&1; then timeout 5 df "$@" 2>/dev/null; else df "$@" 2>/dev/null; fi; }
if [ -z "$SSHPILOT_LITE" ]; then
echo "hostname=$(hostname 2>/dev/null)"
if [ -r /etc/os-release ]; then . /etc/os-release; echo "os=${PRETTY_NAME:-$NAME}"; else echo "os=$(uname -s)"; fi
echo "kernel=$(uname -r)"
echo "arch=$(uname -m)"
echo "cpu_model=$(grep -m1 'model name' /proc/cpuinfo 2>/dev/null | cut -d: -f2- | sed 's/^ *//')"
echo "cpu_mhz=$(grep -m1 -i 'cpu MHz' /proc/cpuinfo 2>/dev/null | cut -d: -f2 | tr -d ' ')"
echo "cpu_cache=$(grep -m1 'cache size' /proc/cpuinfo 2>/dev/null | cut -d: -f2- | sed 's/^ *//')"
echo "bogomips=$(grep -m1 -i 'bogomips' /proc/cpuinfo 2>/dev/null | cut -d: -f2 | tr -d ' ')"
echo "ips=$(hostname -I 2>/dev/null || ip -4 -o addr show scope global 2>/dev/null | awk '{print $4}' | cut -d/ -f1 | tr '\n' ' ')"
if command -v systemctl >/dev/null 2>&1; then
  systemctl --failed --no-legend --plain 2>/dev/null | awk '{ if ($1 == "●" || $1 == "*") print "failed=" $2; else print "failed=" $1 }'
fi
echo "users=$(who 2>/dev/null | wc -l)"
fi
echo "cpus=$(nproc 2>/dev/null || grep -c ^processor /proc/cpuinfo)"
echo "uptime=$(cut -d. -f1 /proc/uptime 2>/dev/null)"
echo "load=$(cut -d' ' -f1-3 /proc/loadavg 2>/dev/null)"
awk '/^(MemTotal|MemAvailable|MemFree|Buffers|Cached|SwapTotal|SwapFree):/ {sub(":", "", $1); print "mem_" $1 "=" $2}' /proc/meminfo 2>/dev/null
echo "tick1=$(cut -d' ' -f1 /proc/uptime 2>/dev/null)"
echo "cpu1=$(head -n1 /proc/stat)"
[ -r /proc/net/dev ] && sed 's/^/net1=/' /proc/net/dev
p1=$(cat /proc/[0-9]*/stat 2>/dev/null)
sleep 0.5
echo "tick2=$(cut -d' ' -f1 /proc/uptime 2>/dev/null)"
echo "cpu2=$(head -n1 /proc/stat)"
[ -r /proc/net/dev ] && sed 's/^/net2=/' /proc/net/dev
p2=$(cat /proc/[0-9]*/stat 2>/dev/null)
mounts=$(dfx -PT)
if [ -n "$mounts" ]; then
  printf '%s\n' "$mounts" | awk 'NR>1 && NF>=7 {
    dev = $1; for (i = 2; i <= NF-6; i++) dev = dev " " $i
    print "mnt=" $NF "|" dev "|" $(NF-5) "|" $(NF-4) "|" $(NF-3) "|" $(NF-2)
    if ((dev ~ /^\/dev\// && dev !~ /loop/) || $NF == "/") print "disk=" $NF "|" dev "|" $(NF-4) "|" $(NF-3) "|" $(NF-2)
  }'
else
  dfx -P | awk 'NR>1 && NF>=6 && (($1 ~ /^\/dev\// && $1 !~ /loop/) || $NF == "/") {print "disk=" $NF "|" $1 "|" $(NF-4) "|" $(NF-3) "|" $(NF-2)}'
fi
echo "procs=$(ls -d /proc/[0-9]* 2>/dev/null | wc -l)"
list=
if [ -n "$p2" ]; then
  list=$(printf '%s\n@@\n%s\n' "$p1" "$p2" | awk -v page="$(getconf PAGESIZE 2>/dev/null || echo 4096)" '` + procAwk + `' 2>/dev/null)
fi
if [ -n "$list" ]; then
  printf '%s\n' "$list" | sort -t'|' -k2,2nr | head -n 8 | sed 's/^/pcpu=/'
  printf '%s\n' "$list" | sort -t'|' -k3,3nr | head -n 8 | sed 's/^/pmem=/'
else
  ps -eo pid,pcpu,pmem,comm --sort=-pcpu 2>/dev/null | awk 'NR>1 && NR<=9 {print "proc=" $1 "|" $2 "|" $3 "|" $4}'
fi
true`

func atoi64(s string) int64 {
	v, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return v
}

func atof(s string) float64 {
	v, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return v
}

// cpuFields 取出 /proc/stat 第一行里的各项时间：user nice system idle iowait irq softirq steal。
func cpuFields(line string) (t [8]int64, ok bool) {
	f := strings.Fields(line)
	if len(f) < 5 || f[0] != "cpu" {
		return t, false
	}
	for i, v := range f[1:] {
		if i < 8 {
			t[i] = atoi64(v)
		}
	}
	return t, true
}

// netLine 解析 /proc/net/dev 的一行（表头没有冒号，会被跳过），返回网卡名、累计接收和累计发送的字节数。
func netLine(line string) (name string, rx, tx int64, ok bool) {
	idx := strings.IndexByte(line, ':')
	if idx <= 0 {
		return "", 0, 0, false
	}
	f := strings.Fields(line[idx+1:])
	if len(f) < 9 {
		return "", 0, 0, false
	}
	return strings.TrimSpace(line[:idx]), atoi64(f[0]), atoi64(f[8]), true
}

func collect(ctx context.Context, pool *sshx.Pool, serverID string, lite bool) (*ServerInfo, error) {
	sc := sshx.Script{Content: collectScript, Interpreter: "sh"}
	if lite {
		sc.Env = map[string]string{"SSHPILOT_LITE": "1"}
	}
	res, err := pool.RunScript(ctx, serverID, sc, sshx.ExecOptions{Timeout: 30 * time.Second})
	if err != nil {
		return nil, err
	}
	return ParseInfo(res.Stdout), nil
}

// CollectInfo 在服务器上收集系统信息（不需要 root）。
func CollectInfo(ctx context.Context, pool *sshx.Pool, serverID string) (*ServerInfo, error) {
	return collect(ctx, pool, serverID, false)
}

// CollectLive 只收集经常变化的部分（见 collectScript），结果里主机名、系统版本等是空的：用 MergeLive 和之前完整采集的结果合起来。
func CollectLive(ctx context.Context, pool *sshx.Pool, serverID string) (*ServerInfo, error) {
	return collect(ctx, pool, serverID, true)
}

// MergeLive 把精简采集的结果和之前完整采集的结果合成一份：经常变化的部分用新的，其余沿用完整采集时的。
func MergeLive(full, live *ServerInfo) *ServerInfo {
	out := *live
	out.Hostname, out.OS, out.Kernel, out.Arch = full.Hostname, full.OS, full.Kernel, full.Arch
	out.CPUModel, out.CPUMHz, out.CPUCache, out.BogoMIPS = full.CPUModel, full.CPUMHz, full.CPUCache, full.BogoMIPS
	out.IPs, out.FailedUnits, out.Users = full.IPs, full.FailedUnits, full.Users
	return &out
}

func ParseInfo(out string) *ServerInfo {
	info := &ServerInfo{CollectedAt: time.Now().UnixMilli(), Load: []float64{0, 0, 0}, Disks: []DiskInfo{}, Mounts: []DiskInfo{}, Nets: []NetInfo{},
		IPs: []string{}, FailedUnits: []string{}, TopProcs: []ProcInfo{}, TopMem: []ProcInfo{}}
	var c1, c2 [8]int64
	var hasC1, hasC2 bool
	var tick1, tick2 float64
	var buffers, cached int64
	net1 := map[string][2]int64{}
	type rawProc struct {
		ProcInfo
		ticks int64
	}
	var byCPU, byMem []rawProc
	var psProcs []ProcInfo
	disk := func(mount, device, size, used, avail string) DiskInfo {
		u, a := atoi64(used), atoi64(avail)
		d := DiskInfo{Mount: mount, Device: device, Size: atoi64(size) * 1024, Used: u * 1024, Avail: a * 1024}
		if u+a > 0 {
			d.UsePct = float64(u) * 100 / float64(u+a)
		}
		return d
	}
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimRight(line, "\r"), "=")
		if !ok {
			continue
		}
		switch k {
		case "hostname":
			info.Hostname = v
		case "os":
			info.OS = v
		case "kernel":
			info.Kernel = v
		case "arch":
			info.Arch = v
		case "cpus":
			info.CPUs = int(atoi64(v))
		case "cpu_model":
			info.CPUModel = strings.TrimSpace(v)
		case "cpu_mhz":
			info.CPUMHz = atof(v)
		case "cpu_cache":
			info.CPUCache = strings.TrimSpace(v)
		case "bogomips":
			info.BogoMIPS = atof(v)
		case "uptime":
			info.Uptime = atoi64(v)
		case "load":
			for i, f := range strings.Fields(v) {
				if i < 3 {
					info.Load[i] = atof(f)
				}
			}
		case "mem_MemTotal":
			info.MemTotal = atoi64(v) * 1024
		case "mem_MemAvailable":
			info.MemAvailable = atoi64(v) * 1024
		case "mem_MemFree":
			info.MemFree = atoi64(v) * 1024
		case "mem_Buffers":
			buffers = atoi64(v) * 1024
		case "mem_Cached":
			cached = atoi64(v) * 1024
		case "mem_SwapTotal":
			info.SwapTotal = atoi64(v) * 1024
		case "mem_SwapFree":
			info.SwapFree = atoi64(v) * 1024
		case "tick1":
			tick1 = atof(v)
		case "tick2":
			tick2 = atof(v)
		case "cpu1":
			c1, hasC1 = cpuFields(v)
		case "cpu2":
			c2, hasC2 = cpuFields(v)
		case "net1":
			if name, rx, tx, ok := netLine(v); ok {
				net1[name] = [2]int64{rx, tx}
			}
		case "net2":
			if name, rx, tx, ok := netLine(v); ok {
				info.Nets = append(info.Nets, NetInfo{Name: name, Rx: rx, Tx: tx, Virtual: virtualIface(name)})
			}
		case "disk":
			if p := strings.Split(v, "|"); len(p) == 5 {
				info.Disks = append(info.Disks, disk(p[0], p[1], p[2], p[3], p[4]))
			}
		case "mnt":
			if p := strings.Split(v, "|"); len(p) == 6 {
				d := disk(p[0], p[1], p[3], p[4], p[5])
				d.FSType = p[2]
				info.Mounts = append(info.Mounts, d)
			}
		case "ips":
			info.IPs = strings.Fields(v)
		case "failed":
			if v != "" {
				info.FailedUnits = append(info.FailedUnits, v)
			}
		case "procs":
			info.Procs = int(atoi64(v))
		case "users":
			info.Users = int(atoi64(v))
		case "pcpu", "pmem":
			if p := strings.SplitN(v, "|", 4); len(p) == 4 {
				rp := rawProc{ProcInfo: ProcInfo{PID: int(atoi64(p[0])), RSS: atoi64(p[2]), Command: p[3]}, ticks: atoi64(p[1])}
				if k == "pcpu" {
					byCPU = append(byCPU, rp)
				} else {
					byMem = append(byMem, rp)
				}
			}
		case "proc":
			// 读不到 /proc/<pid>/stat 时用 ps 兜底：这里的 CPU 是进程启动以来的平均值
			if p := strings.SplitN(v, "|", 4); len(p) == 4 {
				psProcs = append(psProcs, ProcInfo{PID: int(atoi64(p[0])), CPU: atof(p[1]), Mem: atof(p[2]), Command: p[3]})
			}
		}
	}
	var dt int64
	if hasC1 && hasC2 {
		var d [8]int64
		for i := range d {
			d[i] = c2[i] - c1[i]
			dt += d[i]
		}
		if dt > 0 {
			pct := func(i int) float64 { return clampPct(float64(d[i]) * 100 / float64(dt)) }
			info.CPUTimes = CPUTimes{User: pct(0), Nice: pct(1), System: pct(2), Idle: pct(3), IOWait: pct(4), IRQ: pct(5), SoftIRQ: pct(6), Steal: pct(7)}
			info.CPUUsage = clampPct(float64(dt-d[3]-d[4]) * 100 / float64(dt))
		}
	}
	info.MemCache = buffers + cached
	// 3.14 以前的内核没有 MemAvailable，用空闲 + 缓冲 + 缓存估算
	if info.MemAvailable == 0 && info.MemTotal > 0 {
		info.MemAvailable = min(info.MemFree+buffers+cached, info.MemTotal)
	}
	// 网卡速率：两次读数的差除以间隔（间隔取自服务器自己的开机时长，读不到时按脚本里等待的半秒算）
	elapsed := tick2 - tick1
	if elapsed <= 0 {
		elapsed = 0.5
	}
	for i := range info.Nets {
		n := &info.Nets[i]
		if p, ok := net1[n.Name]; ok {
			n.RxRate = max(float64(n.Rx-p[0])/elapsed, 0)
			n.TxRate = max(float64(n.Tx-p[1])/elapsed, 0)
		}
	}
	// 真实的网卡排在前面
	slices.SortStableFunc(info.Nets, func(a, b NetInfo) int {
		if a.Virtual != b.Virtual {
			if a.Virtual {
				return 1
			}
			return -1
		}
		return 0
	})
	// 进程：把这段时间用掉的 CPU 时间换算成“占一个核心的百分比”
	finish := func(list []rawProc) []ProcInfo {
		out := make([]ProcInfo, 0, len(list))
		for _, p := range list {
			if dt > 0 && info.CPUs > 0 {
				p.CPU = float64(p.ticks) * 100 * float64(info.CPUs) / float64(dt)
			}
			if info.MemTotal > 0 {
				p.Mem = float64(p.RSS) * 100 / float64(info.MemTotal)
			}
			out = append(out, p.ProcInfo)
		}
		return out
	}
	if len(byCPU) > 0 {
		info.TopProcs, info.TopMem = finish(byCPU), finish(byMem)
	} else if len(psProcs) > 0 {
		info.TopProcs = psProcs
		info.TopMem = slices.Clone(psProcs)
		slices.SortStableFunc(info.TopMem, func(a, b ProcInfo) int {
			switch {
			case a.Mem > b.Mem:
				return -1
			case a.Mem < b.Mem:
				return 1
			}
			return 0
		})
	}
	return info
}
