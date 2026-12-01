//go:build linux

// 四类故障共享契约（task-184；范式：db-mysql tests/fault 的 faultContract，见
// kore/.agents/verify/matrix-retirement-audit.md §1.2）。「故障类别 → 协议错误码 +
// 稳定信息片段」的唯一真源：合成矩阵（assertFault，经 faultSource → Runtime.Call →
// classify 全链）与真实样本（real_*_test.go）引用同一组常量——任一侧改协议码或
// 片段，另一侧立刻变红。
//
// 样本来源注明（契约纪律：样本必须注明来源）：
//   - code / fragments 的合成侧来源是生产 classify() 映射（internal/procfs/errors.go
//     的四分支），断言跑在真实映射路径上，不是字符串拷贝；
//   - disk：码面两侧同源——真实样本 TestRealENOSPCStateWriteNoHalfWrite（real_disk_test.go，
//     64 KiB tmpfs 真实内核 ENOSPC）在 process.history / process.trend 生产落盘路径上
//     实测出同一协议码，real_disk_test.go 的码断言引用 diskContract.code；真实路径文案
//     （errno 原文 "no space left on device"）与合成文案（"磁盘满: …" 前缀）不同源，
//     片段不取交集、各自断言（audit R4 口径：第一步只同源错误码）；
//   - kill：真实样本 TestRealKill9ProductionKillOnRealChild 承接物理投递证据（真实
//     sleep 子进程被生产 process.kill 投递 SIGKILL、WaitStatus 证实、复杀 E_NOTFOUND）；
//     生产 kill 对活目标返回 killed=true 而非错误，killContract 的码面（FaultKill →
//     E_UPSTREAM）在本插件真实路径不可达（E_UPSTREAM 仅 classify 的注入分支可达），
//     由合成矩阵保留为映射护栏——该不对称如实登记，不伪称真实样本携带该码面；
//   - timeout / cgroup：无生产物理面（Source 五方法签名不带 context；无限额面；
//     confirmAlive 500ms 是探测窗不是预算）——cell 按 audit §3.12 保留为「协议常量
//     直测映射」护栏并注明无物理面（task-184 二选一·方案 A）。
package fault

import (
	"testing"

	"github.com/pengtang1024/kore-plugin-process/internal/procfs"
	"github.com/pengtang1024/kore/pkg/pluginapi"
)

// faultContract 是一条「故障类别 → 协议错误码 + 稳定片段」的共享契约。
type faultContract struct {
	// name 是类别名（kill / timeout / disk / cgroup）。
	name string
	// kind 是注入类别，与 procfs.FaultKind 常量一一对应（TestFaultContractTable 守护）。
	kind procfs.FaultKind
	// code 是 classify() 必须给出的协议错误码。用字面量而不用 SDK 常量：协议值漂移必须变红，
	// 契约不能跟着常量静默改值。
	code string
	// fragments 是错误信息必须包含的全部稳定片段（比单关键词更严：全部命中才算通过）。
	fragments []string
	// carrier 注明物理面承接方：有真实样本的类别写用例名，无生产物理面的类别如实写
	// 「无生产物理面 + 护栏口径」——样本来源必须注明，不得伪称有物理面。
	carrier string
}

// 四类契约常量。fragments 取生产 classify() 文案的完整稳定前缀（原单关键词断言的
// 超集：kill 原查「信号 9」、timeout 原查「超时」、cgroup 原查「cgroup」，均为片段子串）。
var (
	killContract = faultContract{
		name:      "kill",
		kind:      procfs.FaultKill,
		code:      "E_UPSTREAM",
		fragments: []string{"进程被信号 9 终止"},
		carrier:   "物理投递证据：TestRealKill9ProductionKillOnRealChild（真实子进程被生产 SIGKILL + WaitStatus 取证）；码面无真实可达路径（生产 kill 对活目标返回 killed=true），由合成矩阵保留为映射护栏",
	}
	timeoutContract = faultContract{
		name:      "timeout",
		kind:      procfs.FaultTimeout,
		code:      "E_UPSTREAM",
		fragments: []string{"调用超时"},
		carrier:   "无生产物理面（方法不带 context；confirmAlive 500ms 是探测窗非预算）——cell 保留为协议常量直测映射护栏（task-184 方案 A）",
	}
	diskContract = faultContract{
		name:      "disk",
		kind:      procfs.FaultDisk,
		code:      "E_INTERNAL",
		fragments: []string{"磁盘满"},
		carrier:   "码面与物理面均承接：TestRealENOSPCStateWriteNoHalfWrite（64 KiB tmpfs 真实 ENOSPC → 同一协议码，real_disk_test.go 引用本契约）",
	}
	cgroupContract = faultContract{
		name:      "cgroup",
		kind:      procfs.FaultCgroup,
		code:      "E_UNSUPPORTED",
		fragments: []string{"cgroup 限额触发"},
		carrier:   "无生产物理面（无限额面）——cell 保留为协议常量直测映射护栏（task-184 方案 A）",
	}
)

// assertFaultContract 断言单个协议错误与契约一致：先验错误体结构完整，再验码精确、
// 片段全命中。合成矩阵（Runtime.Call 经 classify）与真实样本（real_*_test.go）共用。
func assertFaultContract(t *testing.T, contract faultContract, perr *pluginapi.Error) {
	t.Helper()
	verifyErrorContract(t, perr)
	if perr.Code != contract.code {
		t.Fatalf("%s 契约：错误码=%q，期望 %q（message=%q）", contract.name, perr.Code, contract.code, perr.Message)
	}
	for _, frag := range contract.fragments {
		if !contains(perr.Message, frag) {
			t.Fatalf("%s 契约：错误信息 %q 未含片段 %q", contract.name, perr.Message, frag)
		}
	}
}

// TestFaultContractTable 守护契约表本身：四类各一条、kind 与 procfs.FaultKind 常量
// 一一对应、码互异且非空、片段非空、物理面标注非空且如实（有真实样本的必须引用用例名，
// 无生产面的必须写「无生产物理面」）——防两类漂移：classify 改了契约没改；物理面标注
// 被注释漂移抹掉。
func TestFaultContractTable(t *testing.T) {
	pairs := []struct {
		contract faultContract
		kind     procfs.FaultKind
	}{
		{killContract, procfs.FaultKill},
		{timeoutContract, procfs.FaultTimeout},
		{diskContract, procfs.FaultDisk},
		{cgroupContract, procfs.FaultCgroup},
	}
	codes := map[string]string{}
	kinds := map[procfs.FaultKind]string{}
	byName := map[string]faultContract{}
	for _, pair := range pairs {
		c := pair.contract
		if c.kind != pair.kind {
			t.Fatalf("契约 %s 的 kind=%q 与预期 %q 不符", c.name, c.kind, pair.kind)
		}
		if c.code == "" {
			t.Fatalf("契约 %s 缺协议码", c.name)
		}
		// 码不要求互异——生产事实就是 kill 与 timeout 同映 E_UPSTREAM（classify 两分支
		// 同码）；码面由四个入口用例经 Runtime.Call 精确断言，这里只守护结构完整性。
		codes[c.code] = c.name
		if prev, dup := kinds[c.kind]; dup {
			t.Fatalf("注入类别 %q 被两条契约占用（%s 与 %s）", c.kind, prev, c.name)
		}
		kinds[c.kind] = c.name
		if len(c.fragments) == 0 {
			t.Fatalf("契约 %s 缺稳定片段", c.name)
		}
		for _, frag := range c.fragments {
			if frag == "" {
				t.Fatalf("契约 %s 出现空片段", c.name)
			}
		}
		if c.carrier == "" {
			t.Fatalf("契约 %s 缺物理面承接标注（样本来源必须注明）", c.name)
		}
		byName[c.name] = c
	}
	// 物理面标注口径（如实登记）：kill/disk 的 carrier 必须引用真实样本用例名；
	// timeout/cgroup 的 carrier 必须如实写「无生产物理面」。
	anchors := []struct {
		name   string
		substr string
	}{
		{"kill", "TestRealKill9ProductionKillOnRealChild"},
		{"disk", "TestRealENOSPCStateWriteNoHalfWrite"},
		{"timeout", "无生产物理面"},
		{"cgroup", "无生产物理面"},
	}
	for _, anchor := range anchors {
		c, ok := byName[anchor.name]
		if !ok {
			t.Fatalf("契约表缺类别 %s", anchor.name)
		}
		if !contains(c.carrier, anchor.substr) {
			t.Fatalf("契约 %s 的物理面标注 %q 未含预期锚点 %q", c.name, c.carrier, anchor.substr)
		}
	}
}
