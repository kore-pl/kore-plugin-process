//go:build linux

// 真实 SIGKILL 用例（task-171）：生产 process.kill 对真实子进程投递 SIGKILL。
//
// 与存量 TestKillFault（faultSource 模拟 Signal 失败）不同，本用例的执行面是真实
// /proc：测试拉起一个真实 sleep 子进程，先走生产护栏拿到可读拒绝，再让生产
// callKill 真正投递 SIGKILL（src.Signal → syscall.Kill），断言：
//  1. 四层护栏可读：缺 force → E_INVALID「SIGKILL 不可恢复…」；name 与 /proc comm
//     不符（防 PID 复用）→ E_CONFLICT「进程名不符…」，且两次拒绝都没有投递信号
//     （子进程仍活着）；
//  2. 生产 kill 结果如实：killed=true、still_alive=false（confirmAlive 在 500ms 窗口
//     内看到进程消失/进入僵尸）、signal=KILL、name 与 comm 一致；
//  3. 子进程被 SIGKILL 终止（父进程 Wait 的 WaitStatus 取证）并被回收（ESRCH）；
//  4. 对已回收的 pid 再走生产 kill → E_NOTFOUND「pid %d 不存在或已退出」，错误可读。
//
// 门控：默认 `go test` 打印 skip 原因后跳过；真实注入由
// `KORE_REAL_FAULT=1 go test -count=1 ./tests/fault/...` 单独验收。
//
// 契约绑定（task-184）：killContract 的码面（FaultKill → E_UPSTREAM）在本插件真实路径
// 不可达——callKill 对活目标投递信号后返回 killed=true（kill.go 的 callKill 结果段），
// 投递失败走 notFound / needRoot / classify 兜底（kill.go 的 signalError），均不经
// FaultError 分支。因此本用例承接 kill 类的物理面（SIGKILL 真实投递 + 死亡确认 +
// WaitStatus 取证），码面由合成矩阵（TestKillFault）保留为映射护栏；两侧口径如实登记在
// contract_test.go 的 killContract.carrier，不伪称真实样本携带该码面。
package fault

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/pengtang1024/kore-plugin-process/internal/procfs"
)

// realKillResult 与生产 killResult 的 JSON 形状对齐（字段显式，不用 any）。
type realKillResult struct {
	Schema     string `json:"schema"`
	PID        int    `json:"pid"`
	Signal     string `json:"signal"`
	Name       string `json:"name"`
	Killed     bool   `json:"killed"`
	StillAlive bool   `json:"still_alive"`
	WaitedMS   int64  `json:"waited_ms"`
	Note       string `json:"note,omitempty"`
}

// realKillCall 用生产 Runtime 调一次 process.kill，params 由字段拼 JSON。
func realKillCall(t *testing.T, rt *procfs.Runtime, pid int, signal, name string, confirm, force bool) (json.RawMessage, string, string) {
	t.Helper()
	params := fmt.Sprintf(`{"pid":%d,"signal":%q,"confirm":%t,"force":%t,"name":%q}`,
		pid, signal, confirm, force, name)
	raw, perr := rt.Call("process.kill", json.RawMessage(params))
	if perr != nil {
		return nil, perr.Code, perr.Message
	}
	return raw, "", ""
}

// TestRealKill9ProductionKillOnRealChild 真实 SIGKILL：生产护栏可读拒绝两次后，
// 生产 process.kill 对真实子进程投递 SIGKILL 并确认死亡，再对已回收 pid 给可读 not-found。
func TestRealKill9ProductionKillOnRealChild(t *testing.T) {
	requireRealFault(t)
	requireRealBin(t, "sleep", "复现命令 `sleep 300 & kill -9 <pid>`（由生产 process.kill 投递信号）")

	cmd := exec.Command("sleep", "300")
	if err := cmd.Start(); err != nil {
		t.Fatalf("启动真实子进程失败：%v", err)
	}
	pid := cmd.Process.Pid
	requireRealPIDAlive(t, pid)

	// 生产执行面：真实 /proc。SelfPID=本用例进程、ParentPID=宿主 go 工具链进程，
	// sleep 子进程不在任何保护名单内（comm=sleep、cmdline 非空、exe 不在 kore 运行目录）。
	rt := procfs.NewRuntime(procfs.Options{
		SelfPID:   os.Getpid(),
		ParentPID: os.Getppid(),
		MaskArgs:  true,
		GOOS:      "linux",
	}, nil)

	// 护栏 1：SIGKILL 缺 force → 可读拒绝，且没有投递信号。
	raw, code, msg := realKillCall(t, rt, pid, "KILL", "sleep", true, false)
	if raw != nil || code != "E_INVALID" || !strings.Contains(msg, "SIGKILL 不可恢复") {
		t.Fatalf("缺 force 的 SIGKILL 应被可读拒绝（code=%s message=%q raw=%.100s）", code, msg, raw)
	}
	requireRealPIDAlive(t, pid)

	// 护栏 2：name 与 /proc/<pid>/comm 复核不符（防 PID 复用）→ 可读拒绝，且没有投递信号。
	raw, code, msg = realKillCall(t, rt, pid, "KILL", "not-sleep", true, true)
	if raw != nil || code != "E_CONFLICT" || !strings.Contains(msg, "进程名不符") {
		t.Fatalf("name 与 comm 不符应被可读拒绝（code=%s message=%q raw=%.100s）", code, msg, raw)
	}
	requireRealPIDAlive(t, pid)

	// 生产 kill：四层护栏全过 → 真实投递 SIGKILL。
	raw, code, msg = realKillCall(t, rt, pid, "KILL", "sleep", true, true)
	if code != "" || raw == nil {
		t.Fatalf("生产 kill 应成功（code=%s message=%q）", code, msg)
	}
	var result realKillResult
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("kill 结果解码失败：%v（原文 %.200s）", err, raw)
	}
	if !result.Killed {
		t.Fatalf("killed=false：%+v", result)
	}
	if result.StillAlive {
		t.Fatalf("still_alive=true：SIGKILL 后 500ms 确认窗口内进程未判定死亡：%+v", result)
	}
	if result.Signal != "KILL" || result.Name != "sleep" || result.Schema != "process.kill.v2" {
		t.Fatalf("结果字段与生产契约不符：%+v", result)
	}
	if result.PID != pid || result.WaitedMS < 0 {
		t.Fatalf("结果字段与生产契约不符：%+v", result)
	}

	// 父进程侧取证：子进程确实是被 SIGKILL 终止，并被生产/测试路径回收。
	requireSignalKilled(t, cmd.Wait(), pid)
	requireRealProcessReaped(t, pid)

	// 对已回收的 pid 再走生产 kill → 可读 not-found。
	raw, code, msg = realKillCall(t, rt, pid, "KILL", "sleep", true, true)
	if raw != nil || code != "E_NOTFOUND" || !strings.Contains(msg, "不存在或已退出") {
		t.Fatalf("已回收 pid 应返回可读 not-found（code=%s message=%q raw=%.100s）", code, msg, raw)
	}

	t.Logf("真实 SIGKILL 证据：真实子进程 pid=%d comm=sleep；生产护栏两次可读拒绝（缺 force / name 不符）且未投递信号；"+
		"生产 process.kill 投递 SIGKILL → killed=true still_alive=false waited_ms=%d；"+
		"父进程 WaitStatus 证实死于 SIGKILL；回收后复杀 → E_NOTFOUND %q",
		pid, result.WaitedMS, msg)
}
