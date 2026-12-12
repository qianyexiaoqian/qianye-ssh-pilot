package ops

import (
	"bytes"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"sshpilot/internal/testsshd"
)

// 一台真实 Linux 服务器上采集脚本的输出（节选）：两次读数相隔 0.5 秒。
const detailOutput = `hostname=web-01
os=Ubuntu 24.04.1 LTS
kernel=6.8.0-45-generic
arch=x86_64
cpu_model=Intel(R) Xeon(R) Gold 6148 CPU @ 2.40GHz
cpu_mhz=2399.998
cpu_cache=28160 KB
bogomips=4800.00
ips=10.0.0.5 172.17.0.1
users=1
cpus=2
uptime=23500800
load=0.06 0.05 0.00
mem_MemTotal=2000000
mem_MemFree=300000
mem_MemAvailable=1200000
mem_Buffers=100000
mem_Cached=700000
mem_SwapTotal=0
mem_SwapFree=0
tick1=23500800.10
cpu1=cpu  100000 200 50000 800000 3000 0 800 0 0 0
net1=Inter-|   Receive                                                |  Transmit
net1= face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
net1=    lo: 9000000   1000    0    0    0     0          0         0  9000000   1000    0    0    0     0       0          0
net1=  eth0: 2000000   5000    0    0    0     0          0         0  4000000   4000    0    0    0     0       0          0
net1=docker0:  700000    100    0    0    0     0          0         0   600000    100    0    0    0     0       0          0
tick2=23500800.60
cpu2=cpu  100018 200 50025 800050 3005 0 802 0 0 0
net2=Inter-|   Receive                                                |  Transmit
net2= face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
net2=    lo: 9000000   1000    0    0    0     0          0         0  9000000   1000    0    0    0     0       0          0
net2=docker0:  700000    100    0    0    0     0          0         0   600000    100    0    0    0     0       0          0
net2=  eth0: 2005300   5020    0    0    0     0          0         0  4007900   4030    0    0    0     0       0          0
mnt=/run|tmpfs|tmpfs|201340|1228|200112
mnt=/|/dev/vda2|ext4|41000000|9700000|29200000
disk=/|/dev/vda2|41000000|9700000|29200000
mnt=/dev/shm|tmpfs|tmpfs|1006800|0|1006800
mnt=/var/lib/docker/rootfs/overlayfs/abc|overlay|overlay|41000000|9700000|29200000
procs=142
pcpu=901|4|79376384|app-server
pcpu=1203|1|11939840|sshd
pcpu=77|0|0|kworker/0:1-events
pmem=901|4|79376384|app-server
pmem=640|0|40960000|dockerd
pmem=1203|1|11939840|sshd
`

func near(a, b float64) bool { return math.Abs(a-b) < 0.05 }

func TestParseInfoDetails(t *testing.T) {
	in := ParseInfo(detailOutput)
	if in.CPUMHz != 2399.998 || in.CPUCache != "28160 KB" || in.BogoMIPS != 4800.00 || in.CPUs != 2 {
		t.Fatalf("cpu details: %+v", in)
	}
	// 两次读数之间总共 100 个滴答：用户 18、系统 25、空闲 50、IO 等待 5、软中断 2
	c := in.CPUTimes
	if !near(c.User, 18) || !near(c.System, 25) || !near(c.Idle, 50) || !near(c.IOWait, 5) || !near(c.SoftIRQ, 2) || c.Nice != 0 || c.Steal != 0 {
		t.Fatalf("cpu times: %+v", c)
	}
	if sum := c.User + c.Nice + c.System + c.Idle + c.IOWait + c.IRQ + c.SoftIRQ + c.Steal; !near(sum, 100) {
		t.Errorf("cpu times should add up to 100, got %.2f", sum)
	}
	if !near(in.CPUUsage, 45) {
		t.Errorf("cpu usage %.2f", in.CPUUsage)
	}
	if in.MemFree != 300000*1024 || in.MemCache != 800000*1024 || !near(in.MemUsedPct(), 40) {
		t.Errorf("memory: free=%d cache=%d used=%.1f", in.MemFree, in.MemCache, in.MemUsedPct())
	}
	// 网卡：真实的排前面；速率 = 差值 / 0.5 秒
	if len(in.Nets) != 3 || in.Nets[0].Name != "eth0" || in.Nets[0].Virtual || !in.Nets[1].Virtual || !in.Nets[2].Virtual {
		t.Fatalf("nets: %+v", in.Nets)
	}
	if n := in.Nets[0]; n.Rx != 2005300 || n.Tx != 4007900 || !near(n.RxRate, 10600) || !near(n.TxRate, 15800) {
		t.Errorf("eth0: %+v", n)
	}
	if n := in.Nets[1]; n.Name != "lo" || n.RxRate != 0 || n.TxRate != 0 {
		t.Errorf("lo: %+v", n)
	}
	// 挂载点：全部列出，带类型和可用空间；巡检用的 Disks 仍然只有真实分区
	if len(in.Mounts) != 4 || len(in.Disks) != 1 || in.Disks[0].Mount != "/" {
		t.Fatalf("mounts=%d disks=%+v", len(in.Mounts), in.Disks)
	}
	if m := in.Mounts[1]; m.Mount != "/" || m.Device != "/dev/vda2" || m.FSType != "ext4" || m.Avail != 29200000*1024 || m.UsePct < 24.9 || m.UsePct > 25 {
		t.Errorf("root mount: %+v", m)
	}
	// 进程：这半秒里 app-server 用了 4 个滴答。两个核心、总共 100 个滴答 → 每个核心 50 个 → 占一个核心的 8%
	if len(in.TopProcs) != 3 || in.TopProcs[0].Command != "app-server" || !near(in.TopProcs[0].CPU, 8) || !near(in.TopProcs[1].CPU, 2) {
		t.Fatalf("top by cpu: %+v", in.TopProcs)
	}
	if p := in.TopProcs[0]; p.RSS != 79376384 || p.Mem < 3.8 || p.Mem > 3.9 {
		t.Errorf("app-server memory: %+v", p)
	}
	if in.TopProcs[2].Command != "kworker/0:1-events" || in.TopProcs[2].CPU != 0 {
		t.Errorf("kernel thread: %+v", in.TopProcs[2])
	}
	if len(in.TopMem) != 3 || in.TopMem[1].Command != "dockerd" || in.TopMem[1].RSS != 40960000 {
		t.Errorf("top by memory: %+v", in.TopMem)
	}

	// 精简采集的结果没有主机名这些：和完整采集的合起来
	live := ParseInfo("cpus=2\nuptime=23500900\nload=1.50 0.40 0.10\nmem_MemTotal=2000000\nmem_MemAvailable=600000\ncpu1=cpu 0 0 0 100\ncpu2=cpu 90 0 0 110\nprocs=150\n")
	if live.Hostname != "" || live.OS != "" {
		t.Fatalf("lite output has no static fields: %+v", live)
	}
	m := MergeLive(in, live)
	if m.Hostname != "web-01" || m.OS != "Ubuntu 24.04.1 LTS" || m.CPUModel == "" || m.CPUMHz != 2399.998 || len(m.IPs) != 2 || m.Users != 1 {
		t.Errorf("merged static fields: %+v", m)
	}
	if m.Uptime != 23500900 || m.Load[0] != 1.5 || !near(m.MemUsedPct(), 70) || !near(m.CPUUsage, 90) || m.Procs != 150 || m.CollectedAt != live.CollectedAt {
		t.Errorf("merged live fields: %+v", m)
	}
	if in.Uptime != 23500800 || in.Load[0] != 0.06 {
		t.Error("merging must not change the full result")
	}

	// 读不到 /proc/<pid>/stat 时用 ps 兜底
	ps := ParseInfo("cpus=1\nmem_MemTotal=1000\nproc=10|1.5|20.0|nginx\nproc=11|9.0|3.0|java\n")
	if len(ps.TopProcs) != 2 || ps.TopProcs[0].Command != "nginx" || len(ps.TopMem) != 2 || ps.TopMem[0].Command != "nginx" || ps.TopMem[1].Command != "java" {
		t.Errorf("ps fallback: cpu=%+v mem=%+v", ps.TopProcs, ps.TopMem)
	}
}

// 用本机的 awk 实际跑一遍算进程 CPU 的脚本：进程名里带空格、括号的也要切对。
func TestProcAwk(t *testing.T) {
	bash := testsshd.FindBash()
	if bash == "" {
		t.Skip("找不到 bash")
	}
	prog := filepath.Join(t.TempDir(), "proc.awk")
	if err := os.WriteFile(prog, []byte(procAwk), 0o600); err != nil {
		t.Fatal(err)
	}
	// /proc/<pid>/stat：pid (comm) state ppid pgrp session tty tpgid flags minflt cminflt majflt cmajflt utime stime cutime cstime
	// priority nice threads itrealvalue starttime vsize rss …
	stat := func(pid, comm string, utime, stime, rss int) string {
		return pid + " (" + comm + ") S 1 1 1 0 -1 4194560 100 0 0 0 " + strconv.Itoa(utime) + " " + strconv.Itoa(stime) + " 0 0 20 0 1 0 5000 123456789 " + strconv.Itoa(rss) + " 18446744073709551615 0 0 0 0 0"
	}
	before := []string{stat("1", "systemd", 500, 300, 3000), stat("42", "my (odd) name", 10, 5, 100), stat("77", "kworker/0:1-events", 9, 9, 0), stat("99", "gone", 1, 1, 10)}
	after := []string{stat("1", "systemd", 500, 300, 3000), stat("42", "my (odd) name", 30, 15, 120), stat("77", "kworker/0:1-events", 9, 10, 0), stat("123", "newborn", 7, 7, 50), "garbage line without a comm"}
	input := strings.Join(before, "\n") + "\n@@\n" + strings.Join(after, "\n") + "\n"
	cmd := exec.Command(bash, "-c", "awk -v page=4096 -f '"+filepath.ToSlash(prog)+"'")
	cmd.Stdin = strings.NewReader(input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("awk: %v %s", err, stderr.String())
	}
	got := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(out), "\r", "")), "\n")
	want := []string{
		"1|0|12288000|systemd",
		"42|30|491520|my (odd) name", // 用户态 +20、内核态 +10
		"77|1|0|kworker/0:1-events",
		"123|0|204800|newborn", // 第一次快照里没有它：这段时间的用量算不出来，记 0
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("awk output:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// 采集脚本里没有会破坏 Go 原始字符串或 shell 单引号的字符
	if strings.Contains(procAwk, "'") || strings.Contains(procAwk, "`") {
		t.Error("procAwk must not contain quotes that break the surrounding script")
	}
}
