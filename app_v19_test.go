package main

import (
	"strings"
	"testing"

	"sshpilot/internal/agent"
	"sshpilot/internal/testsshd"
)

// 服务器的头像：默认是名称缩写（空），也可以设成一面旗帜（flag: 加两位国家或地区代码）。
func TestServerAvatar(t *testing.T) {
	srv := testsshd.Start(t)
	a := newTestApp(t)
	base := ServerInput{Name: "tokyo-01", Host: srv.Host, Port: srv.Port, Username: srv.User, AuthType: "password", Password: srv.Password}

	// 认不出来的写法不保存
	for _, bad := range []string{"flag:", "flag:USA", "flag:1a", "flag:u s", "emoji:x", "US", "flag:us;rm"} {
		in := base
		in.Avatar = bad
		if _, err := a.SaveServer(in); err == nil || !strings.Contains(err.Error(), "头像") {
			t.Errorf("avatar %q should be refused: %v", bad, err)
		}
	}
	if n := len(a.ListServers()); n != 0 {
		t.Fatalf("refused avatars must not save the server, got %d", n)
	}

	// 代码统一成大写；不设置就是默认头像
	in := base
	in.Avatar = "  flag:jp "
	s, err := a.SaveServer(in)
	if err != nil || s.Avatar != "flag:JP" {
		t.Fatalf("save with a flag: %q %v", s.Avatar, err)
	}
	plain := base
	plain.Name, plain.Port = "plain-01", deadPort(t)
	p, err := a.SaveServer(plain)
	if err != nil || p.Avatar != "" {
		t.Fatalf("default avatar: %q %v", p.Avatar, err)
	}
	// 保存在数据里，重新打开还在
	avatars := func(app *App) string {
		var out []string
		for _, x := range app.ListServers() {
			out = append(out, x.Name+"="+x.Avatar)
		}
		return strings.Join(out, " ")
	}
	b := reopenApp(t, a.dataDir)
	if got := avatars(b); got != "tokyo-01=flag:JP plain-01=" {
		t.Fatalf("after reopen: %q", got)
	}

	// AI 助手：改别的信息时头像不受影响
	tc := &agent.ToolContext{Agent: b.agent, Session: &agent.Session{ID: "test"}}
	r, err, asked := askTool(t, b, tc, "save_server", map[string]any{"server": "tokyo-01", "group": "亚洲"}, false)
	if err != nil || len(asked) != 0 || !strings.Contains(r.Content, "分组") {
		t.Fatalf("AI edits the group: %v %+v", err, r)
	}
	if got := avatars(b); got != "tokyo-01=flag:JP plain-01=" {
		t.Fatalf("an unrelated edit must keep the avatar: %q", got)
	}
	// 设置旗帜只改动程序里记录的信息，不需要批准；小写的代码也认
	r, err, asked = askTool(t, b, tc, "save_server", map[string]any{"server": "plain-01", "flag": "us"}, false)
	if err != nil || len(asked) != 0 || !strings.Contains(r.Content, "头像：默认 → US 的旗帜") || strings.Contains(r.Content, "连接测试") {
		t.Fatalf("AI sets a flag: %v %+v %v", err, r, asked)
	}
	if r, err, _ = askTool(t, b, tc, "save_server", map[string]any{"server": "plain-01", "flag": "US"}, false); err != nil || !strings.Contains(r.Content, "没有需要修改") {
		t.Errorf("setting the same flag again: %v %+v", err, r)
	}
	if _, err, _ = askTool(t, b, tc, "save_server", map[string]any{"server": "plain-01", "flag": "usa"}, false); err == nil || !strings.Contains(err.Error(), "两位") {
		t.Errorf("a three-letter code should be refused: %v", err)
	}
	// 空字符串：恢复默认头像
	if r, err, _ = askTool(t, b, tc, "save_server", map[string]any{"server": "tokyo-01", "flag": ""}, false); err != nil || !strings.Contains(r.Content, "头像：JP 的旗帜 → 默认") {
		t.Fatalf("AI clears a flag: %v %+v", err, r)
	}
	if got := avatars(b); got != "tokyo-01= plain-01=flag:US" {
		t.Fatalf("after the AI changed the avatars: %q", got)
	}
	// 新增服务器时可以直接带上旗帜
	add := map[string]any{"name": "sg-01", "host": srv.Host, "port": srv.Port, "username": srv.User, "password": srv.Password, "flag": "SG"}
	// 同一个地址、端口和用户已经添加过（tokyo-01）：不会再加一台；换一个端口才是另一台
	if _, err, _ = askTool(t, b, tc, "save_server", add, true); err == nil || !strings.Contains(err.Error(), "已经添加过了") {
		t.Fatalf("adding a duplicate: %v", err)
	}
	add["port"] = deadPort(t)
	if r, err, _ = askTool(t, b, tc, "save_server", add, true); err != nil || !strings.Contains(r.Content, "已添加服务器「sg-01」") {
		t.Fatalf("AI adds a server with a flag: %v %+v", err, r)
	}
	if got := avatars(b); got != "tokyo-01= plain-01=flag:US sg-01=flag:SG" {
		t.Fatalf("after adding: %q", got)
	}
}
