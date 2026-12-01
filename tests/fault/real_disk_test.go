//go:build linux

// 真实 ENOSPC 用例（task-171）：插件自有落盘面（StateDir 下 history.json / trend.json
// 的原子写）被真实写满 → 真实内核 ENOSPC。
//
// 挂 64 KiB tmpfs 需要 CAP_SYS_ADMIN，因此父用例用 `unshare -rm` 复跑本测试二进制、
// 只执行子用例；父进程只做环境探测与结论转述，子进程里的断言全是硬失败（不 skip），
// 避免「子进程 skip、父进程 exit 0」的假通过。
//
// 为什么不用 /dev/full：writeStateAtomic 的临时文件必须落在目标目录（CreateTemp），
// /dev/full 上无法同目录建临时文件，制造不了「写到一半撞满」的真实路径；因此用 tmpfs
// 配额制造真实 ENOSPC（与 tests/boundary/resource_test.go 的结论一致）。
//
// 子用例断言（生产路径，两处落盘面各一）：
//  1. 控制组：statfs 容量 ≤128 KiB 且对满载文件系统的新建小文件写入必得 ENOSPC
//     （证明限额真实生效，不是目录权限之类的旁路）；
//  2. process.history：生产 sampleSystem 先真实读 /proc/stat 成功，随后 saveHistoryState
//     的原子写在满载 tmpfs 上失败 → E_INTERNAL 且错误含 errno 原文
//     "no space left on device"；history.json 一个字节不变（无半写），无 .state-* 残留；
//  3. process.trend：首次采样走 saveTrendState 原子写 → 同样 E_INTERNAL + errno 原文；
//     trend.json 零半成品（保持不存在）。
//
// 门控：默认 `go test` 打印 skip 原因后跳过；真实注入由
// `KORE_REAL_FAULT=1 go test -count=1 ./tests/fault/...` 单独验收。
//
// 契约绑定（task-184）：本用例的协议码断言引用共享契约 diskContract.code（contract_test.go）
// ——真实 ENOSPC 路径与合成注入矩阵对「磁盘满」类给出同一协议码，任一侧改码另一侧变红；
// 文案不同源（真实 errno 原文 vs 合成「磁盘满: …」前缀），片段不取交集、各自断言。
package fault

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"github.com/pengtang1024/kore-plugin-process/internal/procfs"
)

const (
	// realENOSPCChildEnv 把「已在 user+mount 命名空间内」传达给复用的测试二进制：
	// 值为挂了 64 KiB tmpfs 的插件状态目录。
	realENOSPCChildEnv = "KORE_REAL_PROC_ENOSPC_DIR"

	// realENOSPCChildCase 是子用例过滤表达式：父进程复跑同一二进制时只跑它。
	realENOSPCChildCase = "^TestRealENOSPCStateWriteNoHalfWrite$"

	// realENOSPCTmpfsSize 是 tmpfs 容量：放得下目录项与夹具文件，远小于一次填充写入。
	realENOSPCTmpfsSize = "64k"

	// realHistoryFixture 是预写 history.json 的合法形状（points 空、prev_at 空 →
	// 生产 callHistory 不会走「30s 内复用上一点」的短路，必然走到采样+落盘）。
	realHistoryFixture = `{"points":[],"truncated":false,"prev_total":0,"prev_busy":0,"prev_at":""}` + "\n"
)

// TestRealENOSPCStateWriteNoHalfWrite 真实 ENOSPC：64 KiB tmpfs 被真实写满后，
// 生产 history/trend 的 StateDir 原子写撞上内核 ENOSPC → errno 可读 + 无半写。
func TestRealENOSPCStateWriteNoHalfWrite(t *testing.T) {
	requireRealFault(t)
	if stateDir := os.Getenv(realENOSPCChildEnv); stateDir != "" {
		requireENOSPCStateWrites(t, stateDir)
		return
	}

	unshare := requireRealBin(t, "unshare", "复现命令 `unshare -rm sh -c 'mount -t tmpfs -o size=64k tmpfs <dir> && dd if=/dev/zero of=<dir>/x bs=1024 count=512'`")
	sh := requireRealBin(t, "sh", "复现命令 `dd if=/dev/zero of=/dev/full bs=1024 count=1`")
	binary, err := os.Executable()
	if err != nil {
		t.Fatalf("定位测试二进制失败：%v", err)
	}
	dir := t.TempDir()

	// 环境探测：同一命名空间里挂 64 KiB tmpfs 并写 512 KiB，必须拿到内核 ENOSPC。
	// 不具备 user namespace / tmpfs 限额的宿主在这里 skip，并打印可复现命令与原文。
	probe := `mount -t tmpfs -o size=` + realENOSPCTmpfsSize + ` tmpfs "$1" || exit 97
dd if=/dev/zero of="$1/probe.bin" bs=1024 count=512 2>/dev/null
if echo x > "$1/probe.txt" 2>/dev/null; then rm -f "$1/probe.txt"; echo PROBE-NOT-FULL; exit 99; fi
echo PROBE-ENOSPC-OK`
	probeOut, probeErr := exec.Command(unshare, "-rm", sh, "-c", probe, "sh", dir).CombinedOutput()
	// 探测脚本口径：tmpfs 挂载 + 写满 + 控制组写入被内核拒绝后打印 PROBE-ENOSPC-OK
	// 并 exit 0；任何其它退出或缺少标记都是环境不可用。
	if probeErr != nil || !strings.Contains(string(probeOut), "PROBE-ENOSPC-OK") {
		skipRealFault(t, "不可用环境：user+mount 命名空间或 tmpfs 限额不可用（退出："+
			realErrText(probeErr)+"；原文："+realLastLine(string(probeOut))+
			"）；复现命令 `unshare -rm sh -c 'mount -t tmpfs -o size=64k tmpfs <dir> && dd if=/dev/zero of=<dir>/x bs=1024 count=512'`")
	}

	// 子用例：同一二进制在新命名空间内只跑本用例，断言落在生产落盘路径上。
	child := `mount -t tmpfs -o size=` + realENOSPCTmpfsSize + ` tmpfs "$1" || exit 97
exec "$2" -test.run="$3" -test.v -test.timeout=120s`
	cmd := exec.Command(unshare, "-rm", sh, "-c", child, "sh", dir, binary, realENOSPCChildCase)
	cmd.Env = append(os.Environ(), realFaultGate+"=1", realENOSPCChildEnv+"="+dir)
	childOut, childErr := cmd.CombinedOutput()
	if childErr != nil {
		t.Fatalf("真实 ENOSPC 子用例失败（退出 %v）：\n%s", childErr, childOut)
	}
	// 退出码 0 不足以证明实跑：必须命中子用例且没被 skip（-run 未命中也是 exit 0）。
	if strings.Contains(string(childOut), "--- SKIP") ||
		!strings.Contains(string(childOut), "--- PASS: "+strings.Trim(realENOSPCChildCase, "^$")) ||
		!strings.Contains(string(childOut), "真实 ENOSPC 证据") {
		t.Fatalf("子用例退出 0 但没有真实 ENOSPC 证据标记（skip 不等于通过）：\n%s", childOut)
	}
	for _, line := range strings.Split(string(childOut), "\n") {
		if strings.Contains(line, "真实 ENOSPC 证据") {
			t.Logf("子用例证据：%s", strings.TrimSpace(line))
		}
	}
	t.Logf("真实 ENOSPC 父进程核对：子用例在 unshare -rm 命名空间内 exit 0 且带证据标记；末行：%s",
		realLastLine(string(childOut)))
}

// requireENOSPCStateWrites 是命名空间内的子用例：在已挂 64 KiB tmpfs 的 StateDir 上
// 走生产 process.history / process.trend 的真实落盘路径，断言内核 ENOSPC 被读成
// 可读错误且无半写。
func requireENOSPCStateWrites(t *testing.T, stateDir string) {
	t.Helper()

	// 证据 0：目录容量确实是 64 KiB（tmpfs 限额已生效，不是普通目录）。
	totalBytes := realTmpfsBytes(t, stateDir)
	if totalBytes == 0 || totalBytes > 128<<10 {
		t.Fatalf("StateDir 容量 = %d 字节，期望 ≤128 KiB 的 tmpfs 限额（限额未生效）", totalBytes)
	}

	// 生产执行面：真实 /proc + StateDir 指向满载 tmpfs。
	// 历史夹具预写为合法形状，让失败打在「生产真正写数据」的路径上而不是 mkdir 上。
	historyPath := stateDir + "/history.json"
	if err := os.WriteFile(historyPath, []byte(realHistoryFixture), 0o600); err != nil {
		t.Fatalf("预写 history 夹具失败：%v", err)
	}
	rt := procfs.NewRuntime(procfs.Options{
		StateDir: stateDir,
		SelfPID:  os.Getpid(),
		MaskArgs: true,
		GOOS:     "linux",
	}, nil)

	// 把 tmpfs 写满：追加 4 KiB 块直到内核拒绝，再用「新建小文件必得 ENOSPC」做控制组。
	realFillUntilFull(t, stateDir)
	probePath := stateDir + "/kernel-probe.txt"
	probeErr := os.WriteFile(probePath, []byte("probe"), 0o600)
	_ = os.Remove(probePath)
	if !errors.Is(probeErr, syscall.ENOSPC) {
		t.Fatalf("控制组：满载 tmpfs 上的新建文件写入未返回 ENOSPC，而是 %v", probeErr)
	}

	// 落盘面 1：process.history。生产 sampleSystem 先真实读 /proc/stat（成功），
	// 随后 saveHistoryState 原子写 → 内核 ENOSPC → E_INTERNAL + errno 原文。
	_, histPerr := rt.Call("process.history", nil)
	if histPerr == nil {
		t.Fatal("满载 StateDir 上 process.history 未返回错误")
	}
	// 协议码引用共享契约 diskContract.code：真实 ENOSPC 与合成矩阵同码面（task-184）。
	if histPerr.Code != diskContract.code ||
		!strings.Contains(histPerr.Message, "写 history state 失败") ||
		!strings.Contains(histPerr.Message, "no space left on device") {
		t.Fatalf("process.history 应返回 E_INTERNAL 且含 errno 原文（code=%s message=%q）",
			histPerr.Code, histPerr.Message)
	}
	if got, err := os.ReadFile(historyPath); err != nil || string(got) != realHistoryFixture {
		t.Fatalf("写失败不得半写 history.json：读取=%v 内容=%q", err, got)
	}
	if leftovers := realStateTempNames(t, stateDir); len(leftovers) != 0 {
		t.Fatalf("原子写失败后不得残留 .state-* 临时文件：%v", leftovers)
	}

	// 落盘面 2：process.trend（首次采样路径）。loadTrendState 无文件 → 空态；
	// 生产 Stat 读取真实 /proc/<pid>/stat 成功 → saveTrendState 原子写 → ENOSPC。
	_, trendPerr := rt.Call("process.trend", []byte(fmt.Sprintf(`{"pid":%d,"window":10}`, os.Getpid())))
	if trendPerr == nil {
		t.Fatal("满载 StateDir 上 process.trend 未返回错误")
	}
	if trendPerr.Code != diskContract.code ||
		!strings.Contains(trendPerr.Message, "写 trend state 失败") ||
		!strings.Contains(trendPerr.Message, "no space left on device") {
		t.Fatalf("process.trend 应返回 E_INTERNAL 且含 errno 原文（code=%s message=%q）",
			trendPerr.Code, trendPerr.Message)
	}
	if _, err := os.Stat(stateDir + "/trend.json"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("trend.json 应保持不存在（零半成品），实际 stat=%v", err)
	}

	t.Logf("真实 ENOSPC 证据：tmpfs 容量 %d 字节；控制组新建文件写入 → ENOSPC；"+
		"process.history 生产原子写返回 %s（%q）；history.json 零半写、无 .state-* 残留；"+
		"process.trend 生产原子写返回 %s（%q）；trend.json 零半成品",
		totalBytes, histPerr.Code, histPerr.Message, trendPerr.Code, trendPerr.Message)
}

// realTmpfsBytes 返回目录所在文件系统的总字节数（statfs）。
func realTmpfsBytes(t *testing.T, dir string) uint64 {
	t.Helper()
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		t.Fatalf("statfs %s 失败：%v", dir, err)
	}
	return stat.Blocks * uint64(stat.Bsize)
}

// realFillUntilFull 向 tmpfs 追加 4 KiB 块直到内核拒绝写入；上限 64 次（64 KiB / 4 KiB
// 的 8 倍余量），超限说明限额未生效，按硬失败处理。
func realFillUntilFull(t *testing.T, dir string) {
	t.Helper()
	filler := dir + "/filler.bin"
	for attempt := 0; attempt < 64; attempt++ {
		file, err := os.OpenFile(filler, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err != nil {
			if errors.Is(err, syscall.ENOSPC) {
				return // 连新建/打开都被拒绝：文件系统已满
			}
			t.Fatalf("打开填充文件失败：%v", err)
		}
		_, writeErr := file.Write(make([]byte, 4096))
		_ = file.Close()
		if writeErr != nil {
			if errors.Is(writeErr, syscall.ENOSPC) {
				return
			}
			t.Fatalf("填充 tmpfs 失败：%v", writeErr)
		}
	}
	t.Fatalf("追加 64 次 4 KiB 后 tmpfs 仍未写满（限额未生效）")
}

// realStateTempNames 列出 StateDir 下残留的 .state-* 临时文件名。
func realStateTempNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取 StateDir %s 失败：%v", dir, err)
	}
	names := make([]string, 0, 2)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".state-") {
			names = append(names, entry.Name())
		}
	}
	return names
}

// realErrText 把 error 压成一行，nil 时返回 "nil"（skip 证据不丢）。
func realErrText(err error) string {
	if err == nil {
		return "nil"
	}
	return strings.Join(strings.Fields(err.Error()), " ")
}

// realLastLine 取多行输出的最后一条非空行（错误里带原文，不刷屏）。
func realLastLine(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			return line
		}
	}
	return ""
}
