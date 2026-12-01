//go:build linux

package fault

import "testing"

// TestCgroupLimitFault 注入 cgroup 超限，期望五个方法按 cgroupContract 返回 E_UNSUPPORTED。
//
// task-184 二选一·方案 A（协议常量直测映射并注明无物理面）：本仓无任何限额执行面
// （无 cgroup 逻辑，Source 不暴露限额接口），真实 OOM / 限额注入无处可打，不补伪真实
// 用例。cell 按 matrix-retirement-audit §3.12 保留为映射护栏：若未来接入限额面，码与
// 文案不漂移（契约片段「cgroup 限额触发」比原断言子串「cgroup」更严）。
func TestCgroupLimitFault(t *testing.T) {
	assertFault(t, cgroupContract)
}
