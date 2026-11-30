//go:build linux

package procfs

import (
	"encoding/json"
	"testing"

	"github.com/pengtang1024/kore/pkg/pluginapi"
)

// TestWriteZeroParamIsNotInvalid 是 G-33 规则 A1（写操作零参数不得返回 E_INVALID）
// 的 in-process 回归证明，覆盖 process 插件声明为 proc:write 的两个写方法
// （process.kill / process.renice，见 info.json 的 method_capabilities）。
//
// 为什么不是字面空对象 {}：process 的写操作都是「对指定目标进程做破坏性变更」，
// pid 目标、confirm 显式确认、renice 的 value（新优先级）在语义上不可约；
// kill 的 name 是防 PID 复用复核的必填项。对它们传 {} 返回 E_INVALID 是
// 正确的防误操作提示，不是 A1 违规；强行让空对象成功等于替用户猜一个目标进程
// （UX 事故）。因此按 A1 的兜底口径取「最小不可约参数 + 可选字段零值」：
//   - renice: {"pid":4242,"confirm":true,"value":10}，可选的 name 省略（零值 ""，
//     callRenice 跳过 PID 复用复核）；
//   - kill: {"pid":4243,"confirm":true,"name":"sleep"}，可选的 signal 省略（零值
//     "" → ParseSignal 取默认 TERM）。
//
// 全程 in-process：直接调 Runtime.Call（serve→dispatch 的下游同一执行入口），
// 使用既有 fakeSource 替身——不读真 /proc、不发真信号、不调整真 nice、不需要
// root、不碰运行态（G-29）。执行平面确已走到由 fake 记录的信号 / SetNice 调用
// 证明；断言结果不是 E_INVALID（允许 success / E_NEED_ROOT / E_UNAVAILABLE /
// E_CONFIRM_REQUIRED），任何 E_INVALID 回归都会让本用例失败。
func TestWriteZeroParamIsNotInvalid(t *testing.T) {
	t.Run("process.renice", func(t *testing.T) {
		src := &fakeSource{records: []Record{{
			PID: 4242, Name: "sleep", State: 'S', Nice: 5, Cmdline: "sleep 300",
		}}}
		rt := testRuntime(t, src, nil)

		raw, perr := rt.Call("process.renice", json.RawMessage(`{"pid":4242,"confirm":true,"value":10}`))
		if !assertA1NotInvalid(t, perr) {
			return // 允许的环境性降级：A1 已满足，不再强求执行面证据
		}

		// 执行平面证据：fake 记录到一次 SetNice（不是被参数校验挡回的假成功）。
		if len(src.niceCalls) != 1 || src.niceCalls[0].pid != 4242 || src.niceCalls[0].value != 10 {
			t.Fatalf("fake 未记录 SetNice 调用，疑似未走到执行平面: %v", src.niceCalls)
		}
		var result reniceResult
		if err := json.Unmarshal(raw, &result); err != nil {
			t.Fatalf("解析 renice 结果失败: %v (%s)", err, raw)
		}
		if !result.Changed || result.Previous != 5 || result.Nice != 10 {
			t.Fatalf("renice 最小入参结果不符: %+v", result)
		}
	})

	t.Run("process.kill", func(t *testing.T) {
		src := killSrc(4243, "sleep") // probeState='Z'：确认窗口立即判死，测试不休眠
		rt := testRuntime(t, src, nil)

		raw, perr := rt.Call("process.kill", json.RawMessage(`{"pid":4243,"confirm":true,"name":"sleep"}`))
		if !assertA1NotInvalid(t, perr) {
			return
		}

		// 执行平面证据：fake 记录到一次默认 TERM 信号投递（signal 省略取零值）。
		if len(src.signals) != 1 || src.signals[0] != SignalTERM {
			t.Fatalf("fake 未记录 TERM 信号投递，疑似未走到执行平面: %v", src.signals)
		}
		var result killResult
		if err := json.Unmarshal(raw, &result); err != nil {
			t.Fatalf("解析 kill 结果失败: %v (%s)", err, raw)
		}
		if !result.Killed || result.Signal != string(SignalTERM) {
			t.Fatalf("kill 最小入参结果不符: %+v", result)
		}
	})
}

// assertA1NotInvalid 实现 A1 的错误码判据：E_INVALID 一律失败；success（perr==nil）
// 与协议允许的环境性降级码放行，其余错误视为回归。返回值表示是否走到成功路径，
// 供调用方决定是否继续核对执行面证据。
func assertA1NotInvalid(t *testing.T, perr *pluginapi.Error) bool {
	t.Helper()
	if perr == nil {
		return true
	}
	if perr.Code == pluginapi.E_INVALID {
		t.Fatalf("写操作最小入参返回 E_INVALID（违反 G-33 A1）: %s", perr.Message)
	}
	switch perr.Code {
	case "E_NEED_ROOT", "E_UNAVAILABLE", "E_CONFIRM_REQUIRED": // v0.1.3 SDK 对后两者无导出常量，按协议字符串比较
		t.Logf("写操作返回允许的环境性错误 code=%s message=%s", perr.Code, perr.Message)
		return false
	default:
		t.Fatalf("写操作返回不允许的错误: code=%s message=%s", perr.Code, perr.Message)
		return false
	}
}
