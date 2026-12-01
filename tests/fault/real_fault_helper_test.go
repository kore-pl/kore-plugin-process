//go:build linux

// 真实故障套件（task-171）的公共夹具：KORE_REAL_FAULT=1 门控、skip 原文打印、
// 生产路径调用与进程回收断言。
//
// process 生产执行面是真实 /proc 执行面（procSource：读 stat/status/cmdline、
// Signal 走 syscall.Kill、StateDir 下 history.json/trend.json 原子写）。四类硬检查中
// 该仓可落地的真实注入是两类：
//   - kill：生产 process.kill 对真实子进程投递 SIGKILL（四层护栏 + confirmAlive 轮询）；
//   - disk：64 KiB tmpfs 写满后生产 StateDir 原子写撞内核 ENOSPC（无半写契约）。
//
// cgroup 与 timeout 在本仓没有可注入的生产限额面/超时面（方法不带 context，唯一的
// confirmAlive 500ms 窗口是探测窗口而非预算），不补伪真实用例；存量模拟注入用例
// （assertFault 面）与本套件互补，继续由门禁实跑。
//
// 隔离口径（G-29 运行态写边界）：真实用例一律用 t.TempDir() 作 StateDir，绝不触碰
// 本机真实 state；真实 kill 的目标是用例自己拉起的 sleep 子进程，绝不碰宿主其它进程。
//
// 门控：未开启时 `go test ./tests/fault/...` 只跑模拟注入用例，真实用例打印 skip 原因
// （含可复现命令）后跳过。skip 不是通过；真实注入由
// `KORE_REAL_FAULT=1 go test -count=1 ./tests/fault/...` 单独验收。
package fault

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

const (
	// realFaultGate 是真实故障套件的环境门控：只有值为 "1" 时才真正注入。
	realFaultGate = "KORE_REAL_FAULT"

	// realCallBudget 是注入故障后等待方法收敛的上限：故障方法必须返回，不能挂住。
	realCallBudget = 30 * time.Second

	// realPIDWaitTimeout 是等待替身把自身 PID 写入文件的上限。
	realPIDWaitTimeout = 10 * time.Second
)

// requireRealFault 检查门控；未开启时 skip 并打印原因。
// 原因用 fmt.Printf 主动打印：不加 -v 的 `go test` 不显示 Skip 消息，门控跳过必须在
// 默认输出里可见——否则「静默跳过」和「真的通过」在日志上无法区分。
func requireRealFault(t *testing.T) {
	t.Helper()
	if os.Getenv(realFaultGate) == "1" {
		return
	}
	reason := fmt.Sprintf(
		"环境门控未开启：只有 %s=1 才运行真实故障用例；当前 %s=%q（默认 go test 不碰真实子进程与生产 SIGKILL/内核 ENOSPC）",
		realFaultGate, realFaultGate, os.Getenv(realFaultGate))
	fmt.Printf("[SKIP] %s: %s\n", t.Name(), reason)
	t.Skip(reason)
}

// skipRealFault 打印 skip 原因（含复现命令与原始输出）并跳过当前用例。
// 只用于「环境确实不具备」的场景（如宿主不支持 user+mount 命名空间），
// 门控未开启不走这里（走 requireRealFault）。
func skipRealFault(t *testing.T, reason string) {
	t.Helper()
	fmt.Printf("[SKIP] %s: %s\n", t.Name(), reason)
	t.Skip(reason)
}

// requireRealBin 返回 PATH 中的可执行文件绝对路径；缺失时 skip 并打印复现命令。
func requireRealBin(t *testing.T, name, hint string) string {
	t.Helper()
	path, err := exec.LookPath(name)
	if err != nil {
		skipRealFault(t, fmt.Sprintf("不可用环境：PATH 中无 %s（%v）；%s", name, err, hint))
	}
	return path
}

// requireRealPIDAlive 断言真实子进程在注入前还活着（PID 不是陈旧值）。
func requireRealPIDAlive(t *testing.T, pid int) {
	t.Helper()
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("真实子进程 pid=%d 在注入前已不存在（%v）", pid, err)
	}
}

// requireRealProcessReaped 断言进程已被回收：kill(pid, 0) 必须是 ESRCH。
// 僵尸进程仍占 /proc 条目，未回收会让生产 /proc 扫描继续看到它。
func requireRealProcessReaped(t *testing.T, pid int) {
	t.Helper()
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("真实子进程 pid=%d 未被回收（kill(pid,0)=%v，期望 ESRCH）", pid, err)
	}
}

// requireSignalKilled 断言本用例持有的子进程是被 SIGKILL 终止的（父进程 Wait 后取证）。
func requireSignalKilled(t *testing.T, err error, pid int) {
	t.Helper()
	if err == nil {
		t.Fatalf("子进程 pid=%d 正常退出，没有被信号终止", pid)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("子进程 pid=%d 的 Wait 错误不是退出错误：%v", pid, err)
	}
	status, ok := exitErr.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() || status.Signal() != syscall.SIGKILL {
		t.Fatalf("子进程 pid=%d 未被 SIGKILL 终止（WaitStatus=%v）", pid, status)
	}
}
