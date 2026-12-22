// P2-1：验收门槛 + 有上限自动补派。
//
// 背景（HMEM 实战教训）：并行子代理的产出不能默认全量达标——需计数验证、
// 铁律检查、未达标回归待办队列而不是整体重跑。这里把「验收」做成可选闭环：
// tasks[] 里带 verify（一条 shell 命令，退出码 0 = 达标），子代理正常返回后
// 由管理器执行校验；不达标则带着失败输出自动 continue 一轮（有上限），
// 达到上限仍不达标时标注 ⚠验收未通过，交由主代理决定补派或换方案。
//
// 安全边界：verify 与子代理自身 bash 工具等价（同一用户/Bash 权限），
// 受 20s 超时与工作目录锚定约束；不启用时零开销。
package agent

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const defaultVerifyTimeout = 20 * time.Second
const defaultVerifyRetries = 2

// runVerify 在工作目录里执行验收命令，返回 (是否通过, 输出/错误)。
func (sm *SubagentManager) runVerify(ctx context.Context, cmdLine, workDir string) (bool, string) {
	cmdLine = strings.TrimSpace(cmdLine)
	if cmdLine == "" {
		return true, ""
	}
	vctx, cancel := context.WithTimeout(ctx, defaultVerifyTimeout)
	defer cancel()
	cmd := exec.CommandContext(vctx, "bash", "-lc", cmdLine)
	if workDir != "" {
		cmd.Dir = workDir
	}
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if vctx.Err() == context.DeadlineExceeded {
		return false, "验收命令超时（20s）：" + text
	}
	if err != nil {
		if text == "" {
			text = err.Error()
		}
		return false, fmt.Sprintf("验收命令退出码非 0：%s\n输出：%s", err, truncate(text, 800))
	}
	return true, truncate(text, 400)
}
