//go:build linux

package fault

import "testing"

// TestTimeoutFault 注入调用超时，期望五个方法按 timeoutContract 返回 E_UPSTREAM。
//
// task-184 二选一·方案 A（协议常量直测映射并注明无物理面）：本仓 Source 五方法签名
// 不带 context（internal/procfs/types.go 的 Source 接口），唯一时间窗是 kill 的 500ms
// confirmAlive 探测窗（internal/procfs/kill.go），不是调用预算——「超时 → E_UPSTREAM」
// 映射无生产物理面，真实注入无法构造（不补伪真实用例，ADR-0072 被否方案 F 口径）。
// cell 按 matrix-retirement-audit §3.12 保留为映射护栏：若未来接入预算面，码与文案
// 不漂移（契约片段「调用超时」比原断言子串「超时」更严）。
func TestTimeoutFault(t *testing.T) {
	assertFault(t, timeoutContract)
}

// TestTimeoutSanity 无故障时五个方法正常返回，防止超时测试假通过。
func TestTimeoutSanity(t *testing.T) {
	sanityNoFault(t)
}
