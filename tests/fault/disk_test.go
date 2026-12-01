//go:build linux

package fault

import "testing"

// TestDiskFullFault 注入磁盘满，期望五个方法按 diskContract 返回 E_INTERNAL。
// 码面与真实样本同源：TestRealENOSPCStateWriteNoHalfWrite 在 64 KiB tmpfs 上对生产
// history / trend 原子写实测出同一协议码（real_disk_test.go 的码断言引用
// diskContract.code）——「方法注入面 × StateDir 落盘面」两条证据路径共享一份契约，
// 任一侧改码或文案另一侧变红；片段不取交集（真实 errno 原文与合成前缀不同源）。
func TestDiskFullFault(t *testing.T) {
	assertFault(t, diskContract)
}
