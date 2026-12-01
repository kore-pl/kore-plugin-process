//go:build linux

package fault

import (
	"encoding/json"
	"testing"
)

// TestKillFault 注入 kill -9（进程被信号终止），期望五个方法按 killContract 返回
// E_UPSTREAM 且信息含完整前缀「进程被信号 9 终止」。
// 物理面承接：TestRealKill9ProductionKillOnRealChild（真实子进程被生产 SIGKILL +
// WaitStatus 取证）；码面（FaultKill → E_UPSTREAM）在本插件真实路径不可达（生产 kill
// 对活目标返回 killed=true 而非错误），由本 cell 保留为映射护栏——口径见 contract_test.go。
func TestKillFault(t *testing.T) {
	assertFault(t, killContract)
}

// TestKillFaultContract 单独验证 kill 契约与 classify() 映射一致：错误体结构完整 +
// 码精确 + 片段全命中（比原「错误体字段完整」自检更严，仍先走 verifyErrorContract）。
func TestKillFaultContract(t *testing.T) {
	rt := newRuntime(t, faultSource{kind: killContract.kind})
	_, perr := rt.Call("process.detail", json.RawMessage(`{"pid":4242}`))
	assertFaultContract(t, killContract, perr)
}
