package agent

import (
	"strings"
	"unicode/utf8"
)

// pi_thinking.go —— pi thinking 增量的按行缓冲（任务 12-09-run-load-more-count）。
//
// 为什么不逐 delta 直发（D1，方案 A2）：pi 的 thinking_delta 每次只携带一小片
// 文本，此前每个 delta 都落一行 task_message，几千个 delta 就是几千行 DB 记录；
// 而渲染层（round-layout.ts）会把连续 thinking 行合并成 1 个「执行过程」块，
// 行数与用户可见单元严重失真，Run 详情页的「加载更多（前 N 条）」动辄数千。
// 改为攒满一个完整行（遇到 \n）才发一条 Message：行数降到「每行一条」，同时
// 流式期间每到一个 \n 就有新行入库，ActivityRollup 的 thinkingSummary（取最后
// 一个非空行）仍然跟随 pi 当前思考到的位置——这正是选 A2（按行缓冲）而不是
// 「整块一行」的原因。
//
// 拼接无损契约：每个返回元素都保留结尾 \n（flush 残余除外——它本来就没有
// \n），渲染层 round-layout.ts 对连续 thinking 行做「无分隔符直连」（content += …），
// 所以「所有行按序拼接 === 原始 delta 按序拼接」，显示结果与逐 delta 发送逐字节一致。
//
// 为什么不读 thinking_end 的权威 content（D2）：pi 协议里 thinking_end 带着完整
// 的思考文本，理论上可以拿它对账；但 task_message 是 append-only、没有更新路径，
// 无法用它覆盖已入库的行，引入替换还需要新协议字段 + 渲染层去重，收益只覆盖
// 「流式 delta 与最终内容不一致」的罕见情况。因此这里只把它当 flush 信号，
// content 刻意不解码——与 text_end 今天被忽略、Result.Output 另存权威副本的
// 取舍对称。
//
// 为什么是字节上限 + UTF-8 安全切点：某些 provider 会输出整段无换行的思考，
// 不设上限会让单行无限膨胀（缓冲内存 + 单条 ui:messages 帧 + 单行入库都过大）。
// 上限按字节计（对齐 toolOutputPreviewLimit 的 8 KiB），但 Postgres 的 text 列
// 会拒绝无效的 UTF-8 字节序列，按字节硬切可能把一个多字节字符拦腰截断——
// 所以切点用 piThinkingCut 回退到 rune 起点。
const piThinkingLineMaxBytes = 8192

// drainPiThinkingLines 把 delta 追加进 buf，返回这次调用新闭合的所有完整行
// （每个元素保留结尾 \n），未闭合的残余留在 buf 等下一个 delta。这是
// thinking_delta 事件的入口。
func drainPiThinkingLines(buf *strings.Builder, delta string) []string {
	buf.WriteString(delta)
	return takePiThinkingLines(buf, false)
}

// flushPiThinkingLines 返回 buf 里的未闭合残余（非空时）并清空 buf。
// 在三个时机调用：thinking_end（一个思考块结束）、turn_start 的 Reset 之前
// （上一轮最后一行不能丢）、流末兜底（agent_end / error 都不单独处理）。
func flushPiThinkingLines(buf *strings.Builder) []string {
	return takePiThinkingLines(buf, true)
}

// takePiThinkingLines 是 drain / flush 共用的核心：从 buf 取出完整行；
// flushAll=true 时把无换行的残余也一并发出。返回 nil（而不是空 slice）表示
// 这次没有可发内容：调用方 for range 无差别，也省一次分配。
func takePiThinkingLines(buf *strings.Builder, flushAll bool) []string {
	s := buf.String()
	if s == "" {
		return nil
	}
	var lines []string
	for {
		i := strings.IndexByte(s, '\n')
		if i < 0 {
			break
		}
		// \n 结束一行；\r 不特殊处理（随行走，渲染层 split('\n') + trim 已兼容 CRLF）。
		lines = append(lines, s[:i+1])
		s = s[i+1:]
	}
	// 超长强制切发：残余无换行且已达上限时，按 UTF-8 安全切点分段发出，防止
	// 无换行的超长思考撑爆缓冲 / 单行入库。切完剩余可能仍 ≥ 上限（一个 delta
	// 可以远超 8 KiB），所以用循环继续切，直到剩余小于上限为止。
	for len(s) >= piThinkingLineMaxBytes {
		cut := piThinkingCut(s, piThinkingLineMaxBytes)
		lines = append(lines, s[:cut])
		s = s[cut:]
	}
	if flushAll && s != "" {
		// 块末 / 流末：最后一个没等到 \n 的残余原样发出。行边界只是展示提示，
		// 不是丢弃或延迟文本的理由。
		lines = append(lines, s)
		s = ""
	}
	buf.Reset()
	buf.WriteString(s)
	return lines
}

// piThinkingCut 返回 s 的安全切点：切出至多 max 字节，且不落在多字节字符中间。
// UTF-8 的续字节（10xxxxxx）不是 rune 起点，从 max 往回退到最近的 rune 起点。
//
// 回退的下界是 1 而不是 0：合法 UTF-8 下 s[0] 恒为 rune 起点，正常路径最坏停在
// 第 0 字节；但如果调用方传入整串续字节（非法 UTF-8——pi 的 delta 经
// json.Unmarshal 解码后不会出现，但本函数是包内可直接调用的），回退会一路
// 走到 0，调用方 takePiThinkingLines 的 `for len(s) >= max` 就永远切不动、
// 死循环。所以宁可切出 1 个非法字节也不返回 0：输入本来就非法，切不切都
// 非法，但不能让循环卡死。
func piThinkingCut(s string, max int) int {
	if len(s) <= max {
		return len(s)
	}
	cut := max
	for cut > 1 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return cut
}
