package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"sshpilot/internal/ops"
	"sshpilot/internal/testsshd"
)

// 终端旁边的「服务器信息」面板：第一次完整采集，之后只采集经常变化的部分，其余沿用完整采集的结果。
func TestServerLiveInfo(t *testing.T) {
	srv := testsshd.Start(t)
	a := newTestApp(t)
	s, err := a.SaveServer(ServerInput{Name: "web-01", Host: srv.Host, Port: srv.Port, Username: srv.User, AuthType: "password", Password: srv.Password})
	if err != nil {
		t.Fatal(err)
	}
	// 还没有完整采集过：这一次就是完整的
	first, err := a.GetServerLive(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if first.CPUs <= 0 || first.MemTotal <= 0 || first.OS == "" || first.Kernel == "" || first.Hostname == "" {
		t.Fatalf("full info: %+v", first)
	}
	t.Logf("os=%q cpu=%q mhz=%.0f cache=%q cpus=%d usage=%.1f times=%+v", first.OS, first.CPUModel, first.CPUMHz, first.CPUCache, first.CPUs, first.CPUUsage, first.CPUTimes)
	t.Logf("nets=%d mounts=%d disks=%d topCPU=%d topMem=%d procs=%d", len(first.Nets), len(first.Mounts), len(first.Disks), len(first.TopProcs), len(first.TopMem), first.Procs)
	// 挂载点的各列没有错位（设备名里带空格时也一样：在 Windows 的测试环境里根分区的设备名就带空格）
	if len(first.Mounts) == 0 {
		t.Error("mounts should be listed")
	}
	for _, m := range first.Mounts {
		if m.Size <= 0 || m.FSType == "" || strings.ContainsAny(m.FSType, "/ ") || !strings.HasPrefix(m.Mount, "/") {
			t.Errorf("mount parsed wrong: %+v", m)
		}
	}
	a.infoMu.Lock()
	cached := a.infoFull[s.ID]
	a.infoMu.Unlock()
	if cached != first {
		t.Fatal("the full result should be remembered")
	}

	// 精简采集确实跳过了主机名、系统版本这些
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	lite, err := ops.CollectLive(ctx, a.pool, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if lite.Hostname != "" || lite.OS != "" || lite.Kernel != "" || lite.CPUs != first.CPUs || lite.MemTotal != first.MemTotal {
		t.Fatalf("lite info: %+v", lite)
	}
	// 面板拿到的是合起来的一份；记着的完整结果不变
	time.Sleep(5 * time.Millisecond)
	live, err := a.GetServerLive(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if live.OS != first.OS || live.Hostname != first.Hostname || live.Kernel != first.Kernel || live.CPUModel != first.CPUModel || live.MemTotal != first.MemTotal {
		t.Fatalf("merged info: %+v", live)
	}
	if live.CollectedAt <= first.CollectedAt || live == first {
		t.Errorf("live info should be newer: %d vs %d", live.CollectedAt, first.CollectedAt)
	}
	a.infoMu.Lock()
	if a.infoFull[s.ID] != first {
		t.Error("a lite refresh must not replace the remembered full result")
	}
	// 完整的结果太旧了：下一次重新完整采集
	old := *first
	old.CollectedAt = time.Now().Add(-infoFullFor - time.Second).UnixMilli()
	a.infoFull[s.ID] = &old
	a.infoMu.Unlock()
	again, err := a.GetServerLive(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	a.infoMu.Lock()
	refreshed := a.infoFull[s.ID] == again
	a.infoMu.Unlock()
	if !refreshed || again.OS == "" {
		t.Error("a stale full result should be collected again")
	}

	// 改了服务器、删了服务器：不再沿用旧的
	if _, err := a.SaveServer(serverInputOf(s)); err != nil {
		t.Fatal(err)
	}
	a.infoMu.Lock()
	_, kept := a.infoFull[s.ID]
	a.infoMu.Unlock()
	if kept {
		t.Error("saving the server should forget its remembered info")
	}
	if _, err := a.GetServerLive("nope"); err == nil {
		t.Error("unknown server should fail")
	}
}
