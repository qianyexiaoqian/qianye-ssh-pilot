package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"sshpilot/internal/ops"
	"sshpilot/internal/sshx"
	"sshpilot/internal/store"
)

type ServerInput struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Avatar：空表示默认头像（名称缩写），"flag:US" 表示用国家或地区的旗帜
	Avatar        string   `json:"avatar"`
	Host          string   `json:"host"`
	Port          int      `json:"port"`
	Username      string   `json:"username"`
	AuthType      string   `json:"authType"`
	KeyID         string   `json:"keyId"`
	Password      string   `json:"password"`
	ClearPassword bool     `json:"clearPassword"`
	Group         string   `json:"group"`
	Tags          []string `json:"tags"`
	JumpServerID  string   `json:"jumpServerId"`
	// Proxy.Type 不为空表示经代理连接（与跳板机二选一，填了跳板机时忽略）。
	Proxy             ProxyInput `json:"proxy"`
	UseSudo           bool       `json:"useSudo"`
	SudoPassword      string     `json:"sudoPassword"`
	ClearSudoPassword bool       `json:"clearSudoPassword"`
	Notes             string     `json:"notes"`
	// OS 是保存前「测试连接」时识别出的系统名称（地址没有再改动时由界面带上），省得保存后还要再连一次。
	OS string `json:"os"`
}

var avatarFlagRe = regexp.MustCompile(`^flag:[A-Za-z]{2}$`)

// normalizeAvatar 检查并整理头像设置：目前只有默认头像（空）和旗帜（flag: 加两位国家或地区代码，统一成大写）。
func normalizeAvatar(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	if !avatarFlagRe.MatchString(v) {
		return "", errors.New("头像设置无效：旗帜要写成两位国家或地区代码，例如 US、JP、HK")
	}
	return "flag:" + strings.ToUpper(v[len("flag:"):]), nil
}

func (in *ServerInput) normalize() error {
	avatar, err := normalizeAvatar(in.Avatar)
	if err != nil {
		return err
	}
	in.Avatar = avatar
	in.Host = strings.TrimSpace(in.Host)
	in.Name = strings.TrimSpace(in.Name)
	in.Username = strings.TrimSpace(in.Username)
	in.Group = strings.TrimSpace(in.Group)
	if in.Host == "" {
		return errors.New("请填写主机地址")
	}
	if strings.ContainsAny(in.Host, " \t/") {
		return errors.New("主机地址格式不正确")
	}
	if in.Port == 0 {
		in.Port = 22
	}
	if in.Port < 1 || in.Port > 65535 {
		return errors.New("端口范围应为 1-65535")
	}
	if in.Username == "" {
		in.Username = "root"
	}
	if in.Name == "" {
		in.Name = in.Host
	}
	if in.AuthType != "password" {
		in.AuthType = "key"
	}
	var tags []string
	for _, t := range in.Tags {
		if t = strings.TrimSpace(t); t != "" && !slices.Contains(tags, t) {
			tags = append(tags, t)
		}
	}
	in.Tags = tags
	if in.JumpServerID == in.ID && in.ID != "" {
		in.JumpServerID = ""
	}
	return nil
}

func (a *App) ListServers() []store.Server {
	out := []store.Server{}
	a.store.Read(func(d *store.Data) {
		for _, s := range d.Servers {
			out = append(out, a.serverView(*s))
		}
	})
	return out
}

func (a *App) SaveServer(in ServerInput) (store.Server, error) {
	if err := in.normalize(); err != nil {
		return store.Server{}, err
	}
	var proxy *store.ProxyConfig
	switch {
	case in.JumpServerID != "":
		if err := a.checkJump(in.ID, in.JumpServerID); err != nil {
			return store.Server{}, err
		}
	case in.Proxy.Type != "":
		p, err := normalizeProxy(in.Proxy, a.savedProxies(in.ID)...)
		if err != nil {
			return store.Server{}, err
		}
		proxy = p
	}
	var saved store.Server
	err := a.store.Update(func(d *store.Data) error {
		if in.AuthType == "key" {
			if d.Key(in.KeyID) == nil {
				return errors.New("请选择用于登录的私钥（可在「密钥」页导入或生成）")
			}
		}
		now := store.Now()
		s := d.Server(in.ID)
		if s == nil {
			if in.AuthType == "password" && in.Password == "" {
				return errors.New("请填写登录密码")
			}
			s = &store.Server{ID: store.NewID(), CreatedAt: now}
			d.Servers = append(d.Servers, s)
		} else if s.Host != in.Host || s.Port != in.Port {
			s.HostKey, s.HostKeyFP = "", "" // 地址变化后重新学习主机密钥
			s.OS = ""
		}
		if in.OS != "" {
			s.OS = in.OS
		}
		s.Name, s.Host, s.Port, s.Username = in.Name, in.Host, in.Port, in.Username
		s.Avatar = in.Avatar
		s.AuthType, s.KeyID, s.Group, s.Tags = in.AuthType, in.KeyID, in.Group, in.Tags
		s.JumpServerID, s.UseSudo, s.Notes = in.JumpServerID, in.UseSudo, in.Notes
		s.Proxy = proxy
		if proxy != nil {
			cp := *proxy
			d.Settings.General.LastProxy = &cp
		}
		if in.AuthType != "key" {
			s.KeyID = ""
		}
		switch {
		case in.Password != "":
			s.Password = in.Password
		case in.ClearPassword:
			s.Password = ""
		}
		if in.AuthType == "password" && s.Password == "" {
			return errors.New("请填写登录密码")
		}
		switch {
		case in.SudoPassword != "":
			s.SudoPassword = in.SudoPassword
		case in.ClearSudoPassword:
			s.SudoPassword = ""
		}
		s.UpdatedAt = now
		saved = *s
		return nil
	})
	if err != nil {
		return store.Server{}, err
	}
	a.pool.Invalidate(saved.ID)
	a.forgetOwners(saved.ID)
	a.forgetInfo(saved.ID)
	a.monitor.unblock(saved.ID)
	a.forgetOSAttempt(saved.ID)
	a.RefreshStatus()
	return a.serverView(saved), nil
}

// ReorderServers 调整服务器的先后顺序：ids 里的服务器按给出的顺序，重新排进它们现在占着的那几个位置，没有列出的服务器不动。
// 这样在筛选或搜索后的列表里拖动卡片，只会调整看得见的这几台之间的顺序。
func (a *App) ReorderServers(ids []string) error {
	return a.store.Update(func(d *store.Data) error {
		var order []*store.Server
		listed := map[string]bool{}
		for _, id := range ids {
			if s := d.Server(id); s != nil && !listed[id] {
				listed[id] = true
				order = append(order, s)
			}
		}
		next := 0
		for i, s := range d.Servers {
			if listed[s.ID] {
				d.Servers[i] = order[next]
				next++
			}
		}
		return nil
	})
}

// ServerSecrets 是一台服务器保存的密码（明文），只在界面要显示或复制时读取。
type ServerSecrets struct {
	Password      string `json:"password"`
	SudoPassword  string `json:"sudoPassword"`
	ProxyPassword string `json:"proxyPassword"`
}

// GetServerSecrets 返回一台服务器保存的登录密码、sudo 密码和代理密码，供界面显示和复制。
func (a *App) GetServerSecrets(id string) (ServerSecrets, error) {
	if err := a.guard(); err != nil {
		return ServerSecrets{}, err
	}
	var out ServerSecrets
	found := false
	a.store.Read(func(d *store.Data) {
		if s := d.Server(id); s != nil {
			found = true
			out.Password, out.SudoPassword = s.Password, s.SudoPassword
			if s.Proxy != nil {
				out.ProxyPassword = s.Proxy.Password
			}
		}
	})
	if !found {
		return out, errors.New("服务器不存在或已删除")
	}
	return out, nil
}

// ---- 系统识别 ----

func (a *App) setServerOS(id, name string) {
	changed := false
	a.store.Read(func(d *store.Data) {
		if s := d.Server(id); s != nil {
			changed = s.OS != name
		}
	})
	if !changed {
		return
	}
	_ = a.store.Update(func(d *store.Data) error {
		if s := d.Server(id); s != nil {
			s.OS = name
		}
		return nil
	})
	a.emit("servers:changed")
}

// learnOS 在新建立的连接上识别系统名称。任何方式连上服务器（终端、文件管理、执行命令、监控）都会走到这里；
// 每台服务器每次运行只识别一次，系统升级后重启程序即可刷新。程序不会为了识别系统主动去登录没有连接过的服务器。
func (a *App) learnOS(id string, c *sshx.Client) {
	a.osMu.Lock()
	if a.osSeen[id] {
		a.osMu.Unlock()
		return
	}
	a.osSeen[id] = true
	a.osMu.Unlock()
	name := sshx.DetectOS(c, 10*time.Second)
	if name == "" {
		// 这次没有识别出来（例如连接马上被关闭了），下次连接时再试
		a.osMu.Lock()
		delete(a.osSeen, id)
		a.osMu.Unlock()
		return
	}
	a.setServerOS(id, name)
}

// forgetOSAttempt 在服务器的地址、凭据或线路变化后调用：允许重新识别系统。
func (a *App) forgetOSAttempt(id string) {
	a.osMu.Lock()
	delete(a.osSeen, id)
	a.osMu.Unlock()
}

func (a *App) DeleteServer(id string) error {
	err := a.store.Update(func(d *store.Data) error {
		if d.Server(id) == nil {
			return errors.New("服务器不存在")
		}
		d.Servers = slices.DeleteFunc(d.Servers, func(s *store.Server) bool { return s.ID == id })
		d.Bindings = slices.DeleteFunc(d.Bindings, func(b *store.KeyBinding) bool { return b.ServerID == id })
		d.Targets = slices.DeleteFunc(d.Targets, func(t *store.DeployTarget) bool { return t.ServerID == id })
		for _, s := range d.Servers {
			if s.JumpServerID == id {
				s.JumpServerID = ""
			}
		}
		return nil
	})
	a.pool.Invalidate(id)
	a.forgetOwners(id)
	a.forgetInfo(id)
	a.monitor.forget(id)
	a.dropRoutesVia(id)
	return err
}

func (a *App) ListGroups() []string {
	out := []string{}
	a.store.Read(func(d *store.Data) {
		for _, s := range d.Servers {
			if s.Group != "" && !slices.Contains(out, s.Group) {
				out = append(out, s.Group)
			}
		}
	})
	slices.Sort(out)
	return out
}

// RefreshStatus 立即触发一次在线状态探测。
func (a *App) RefreshStatus() {
	select {
	case a.probeNow <- struct{}{}:
	default:
	}
}

type TestResult struct {
	OK          bool   `json:"ok"`
	LatencyMs   int64  `json:"latencyMs"`
	Message     string `json:"message"`
	OS          string `json:"os"`
	HostKeyFP   string `json:"hostKeyFingerprint"`
	HostKeyNew  bool   `json:"hostKeyNew"`
	Mismatch    bool   `json:"mismatch"`
	SudoOK      bool   `json:"sudoOk"`
	SudoChecked bool   `json:"sudoChecked"`
}

func (a *App) runTest(ep *sshx.Endpoint, persist bool) TestResult {
	var learned string
	learn := func(serverID, key, fp string) {
		learned = fp
		if persist {
			a.learnHostKey(serverID, key, fp)
		}
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	cl, err := sshx.Dial(ctx, ep, learn, 12*time.Second)
	if err != nil {
		var mm *sshx.HostKeyMismatchError
		return TestResult{Message: err.Error(), Mismatch: errors.As(err, &mm)}
	}
	defer cl.Close()
	res := TestResult{OK: true, LatencyMs: time.Since(start).Milliseconds(), HostKeyFP: learned, HostKeyNew: learned != ""}
	res.OS = sshx.DetectOS(cl, 10*time.Second)
	if ep.UseSudo && !ep.IsRoot() {
		res.SudoChecked = true
		if s, err := cl.NewSession(); err == nil {
			pw := ep.SudoPassword
			if pw == "" {
				pw = ep.Password
			}
			cmd := "sudo -n true"
			if pw != "" {
				cmd = "sudo -S -p '' true"
				s.Stdin = strings.NewReader(pw + "\n")
			}
			res.SudoOK = s.Run(cmd) == nil
			s.Close()
		}
	}
	res.Message = fmt.Sprintf("连接成功（%d ms）", res.LatencyMs)
	if res.SudoChecked && !res.SudoOK {
		res.Message += "，但 sudo 验证失败：请检查 sudo 密码或 sudoers 配置"
	}
	return res
}

// TestServer 测试已保存服务器的连接，并更新系统信息。
func (a *App) TestServer(id string) TestResult {
	ep, err := a.resolveEndpoint(id)
	if err != nil {
		return TestResult{Message: err.Error()}
	}
	res := a.runTest(ep, true)
	if res.OK && res.OS != "" {
		a.setServerOS(id, res.OS)
	}
	a.pool.Invalidate(id)
	if res.OK {
		a.monitor.unblock(id)
	}
	return res
}

// TestServerInput 在保存前用表单中的参数测试连接。
func (a *App) TestServerInput(in ServerInput) TestResult {
	if err := in.normalize(); err != nil {
		return TestResult{Message: err.Error()}
	}
	ep := &sshx.Endpoint{Name: in.Name, Host: in.Host, Port: in.Port, User: in.Username, UseSudo: in.UseSudo, SudoPassword: in.SudoPassword}
	var err error
	a.store.Read(func(d *store.Data) {
		if old := d.Server(in.ID); old != nil {
			if old.Host == in.Host && old.Port == in.Port {
				ep.HostKey = old.HostKey
			}
			if in.Password == "" && !in.ClearPassword {
				in.Password = old.Password
			}
			if ep.SudoPassword == "" && !in.ClearSudoPassword {
				ep.SudoPassword = old.SudoPassword
			}
		}
		if in.AuthType == "password" {
			ep.Password = in.Password
		} else {
			k := d.Key(in.KeyID)
			if k == nil {
				err = errors.New("请选择私钥")
				return
			}
			ep.PrivateKey, ep.Passphrase = k.PrivatePEM, k.Passphrase
		}
	})
	if err != nil {
		return TestResult{Message: err.Error()}
	}
	if in.AuthType == "password" && ep.Password == "" {
		return TestResult{Message: "请填写登录密码"}
	}
	switch {
	case in.JumpServerID != "":
		if err := a.checkJump(in.ID, in.JumpServerID); err != nil {
			return TestResult{Message: err.Error()}
		}
		j, err := a.resolveEndpoint(in.JumpServerID)
		if err != nil {
			return TestResult{Message: err.Error()}
		}
		ep.Jump = j
	case in.Proxy.Type != "":
		p, err := normalizeProxy(in.Proxy, a.savedProxies(in.ID)...)
		if err != nil {
			return TestResult{Message: err.Error()}
		}
		ep.Proxy = dialProxy(p)
	}
	return a.runTest(ep, false)
}

// TrustHostKey 清除记录的主机密钥，下次连接时重新学习。
func (a *App) TrustHostKey(id string) error {
	err := a.store.Update(func(d *store.Data) error {
		s := d.Server(id)
		if s == nil {
			return errors.New("服务器不存在")
		}
		s.HostKey, s.HostKeyFP = "", ""
		return nil
	})
	a.pool.Invalidate(id)
	return err
}

func (a *App) GetServerInfo(id string) (*ops.ServerInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	info, err := ops.CollectInfo(ctx, a.pool, id)
	if err != nil {
		return nil, err
	}
	if info.OS != "" {
		a.setServerOS(id, info.OS)
	}
	a.infoMu.Lock()
	if a.infoFull == nil {
		a.infoFull = map[string]*ops.ServerInfo{}
	}
	a.infoFull[id] = info
	a.infoMu.Unlock()
	return info, nil
}

// infoFullFor 是完整采集的结果可以沿用多久：主机名、系统版本、失败的服务这些很少变化。
const infoFullFor = 2 * time.Minute

// GetServerLive 返回服务器当前的系统信息，供终端旁边的「服务器信息」面板每隔几秒刷新一次。
// 只在服务器上采集经常变化的部分（负载、内存、CPU、网卡、磁盘、进程），其余沿用最近一次完整采集的结果；
// 还没有完整采集过、或者那一次已经太旧时，做一次完整采集。
func (a *App) GetServerLive(id string) (*ops.ServerInfo, error) {
	a.infoMu.Lock()
	full := a.infoFull[id]
	a.infoMu.Unlock()
	if full == nil || time.Since(time.UnixMilli(full.CollectedAt)) > infoFullFor {
		return a.GetServerInfo(id)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	live, err := ops.CollectLive(ctx, a.pool, id)
	if err != nil {
		return nil, err
	}
	return ops.MergeLive(full, live), nil
}

// forgetInfo 丢掉记着的系统信息（服务器的地址改了、或者被删除了）。
func (a *App) forgetInfo(id string) {
	a.infoMu.Lock()
	delete(a.infoFull, id)
	a.infoMu.Unlock()
}

// ---- 终端 ----

func (a *App) OpenTerminal(serverID string, cols, rows int) (string, error) {
	if err := a.guard(); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	id, err := a.terms.Open(ctx, serverID, cols, rows)
	if err == nil {
		a.routeUsed(serverID)
	}
	return id, err
}

// TerminalReady 在前端订阅输出事件后调用，此后缓存的输出才会推送。
func (a *App) TerminalReady(id string) { a.terms.Ready(id) }

func (a *App) TerminalWrite(id, data string) error {
	if err := a.guard(); err != nil {
		return err
	}
	return a.terms.Write(id, data)
}

func (a *App) TerminalResize(id string, cols, rows int) error { return a.terms.Resize(id, cols, rows) }

func (a *App) CloseTerminal(id string) { a.terms.Close(id) }
