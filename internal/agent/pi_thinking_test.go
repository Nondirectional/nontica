package agent

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// TestPiThinkingLineBuffering 钉住 thinking 按行缓冲的核心契约（12-09）：
// 每个完整行（含结尾 \n）发一条；flush 补发没等到 \n 的残余；所有行按序拼接
// 必须逐字节还原输入（渲染层 round-layout.ts 对 thinking 行做无分隔符直连，
// 丢/改一个字节显示就错一个字节）；无换行的超长残余按字节上限 + UTF-8 安全
// 切点强制切发（Postgres text 列拒绝无效 UTF-8 字节序列）。
func TestPiThinkingLineBuffering(t *testing.T) {
	t.Run("AC1 行边界跨 delta 切分且拼接无损", func(t *testing.T) {
		var buf strings.Builder
		got := drainPiThinkingLines(&buf, "第一行\n第二")
		if len(got) != 1 || got[0] != "第一行\n" {
			t.Fatalf("first delta lines = %q, want [\"第一行\\n\"]", got)
		}
		got = drainPiThinkingLines(&buf, "行\n\n")
		if len(got) != 2 || got[0] != "第二行\n" || got[1] != "\n" {
			t.Fatalf("second delta lines = %q, want [\"第二行\\n\" \"\\n\"]", got)
		}
		if got = drainPiThinkingLines(&buf, "第三行"); got != nil {
			t.Fatalf("third delta lines = %q, want nil (尚无完整行)", got)
		}
		got = flushPiThinkingLines(&buf)
		if len(got) != 1 || got[0] != "第三行" {
			t.Fatalf("flush = %q, want [\"第三行\"]", got)
		}
		if joined := strings.Join([]string{"第一行\n", "第二行\n", "\n", "第三行"}, ""); joined != "第一行\n第二行\n\n第三行" {
			t.Fatalf("joined = %q, want lossless reconstruction", joined)
		}
		if buf.Len() != 0 {
			t.Fatalf("buffer not empty after flush: %q", buf.String())
		}
	})

	t.Run("AC2 无换行超长按字节上限强制切发且无损", func(t *testing.T) {
		original := strings.Repeat("x", 10000)
		var buf strings.Builder
		var lines []string
		lines = append(lines, drainPiThinkingLines(&buf, original)...)
		lines = append(lines, flushPiThinkingLines(&buf)...)
		total := 0
		for _, l := range lines {
			if len(l) > piThinkingLineMaxBytes {
				t.Fatalf("chunk of %d bytes exceeds the %d-byte cap", len(l), piThinkingLineMaxBytes)
			}
			total += len(l)
		}
		if total != len(original) || strings.Join(lines, "") != original {
			t.Fatalf("forced split lost bytes: got %d of %d", total, len(original))
		}
	})

	t.Run("远超上限的单个 delta 循环切发", func(t *testing.T) {
		original := strings.Repeat("y", 20000)
		var buf strings.Builder
		var lines []string
		lines = append(lines, drainPiThinkingLines(&buf, original)...)
		lines = append(lines, flushPiThinkingLines(&buf)...)
		if len(lines) != 3 {
			t.Fatalf("got %d chunks, want 3 (8192 + 8192 + 3616残余)", len(lines))
		}
		if strings.Join(lines, "") != original {
			t.Fatal("repeated forced split lost bytes")
		}
	})

	t.Run("多字节字符不被切点劈开（8 KiB 边界落在「中」的 3 字节内部）", func(t *testing.T) {
		original := strings.Repeat("中", 5000) // 15000 字节，无换行
		var buf strings.Builder
		first := drainPiThinkingLines(&buf, original)
		if len(first) != 1 || len(first[0]) != 8190 {
			// 8192 字节处落在「中」的第 2 字节上，切点必须回退到最近的 rune
			// 起点：8190 = 2730 个完整「中」。
			t.Fatalf("first forced chunk = %d element(s), len[0] = %d, want 1 element of 8190 bytes", len(first), len(first[0]))
		}
		if !utf8.ValidString(first[0]) {
			t.Fatal("first forced chunk is not valid UTF-8; Postgres would reject this row")
		}
		rest := flushPiThinkingLines(&buf)
		if len(rest) != 1 || len(rest[0]) != 6810 { // 15000 - 8190
			t.Fatalf("flushed tail = %d element(s), len[0] = %d, want 1 element of 6810 bytes", len(rest), len(rest[0]))
		}
		if !utf8.ValidString(rest[0]) {
			t.Fatal("flushed tail is not valid UTF-8")
		}
		if strings.Join([]string{first[0], rest[0]}, "") != original {
			t.Fatal("multi-byte split lost or reordered bytes")
		}
	})

	t.Run("delta 边界切断一行时残余留在缓冲", func(t *testing.T) {
		var buf strings.Builder
		if got := drainPiThinkingLines(&buf, "abc"); got != nil {
			t.Fatalf("no newline yet, got %q, want nil", got)
		}
		if buf.String() != "abc" {
			t.Fatalf("buffer holds %q, want %q", buf.String(), "abc")
		}
		got := drainPiThinkingLines(&buf, "def\n")
		if len(got) != 1 || got[0] != "abcdef\n" {
			t.Fatalf("lines = %q, want [\"abcdef\\n\"]", got)
		}
	})

	t.Run("CRLF 原样随行不特殊处理", func(t *testing.T) {
		var buf strings.Builder
		got := drainPiThinkingLines(&buf, "a\r\n")
		if len(got) != 1 || got[0] != "a\r\n" {
			t.Fatalf("lines = %q, want [\"a\\r\\n\"]（\\n 结束行，\\r 随行走）", got)
		}
	})

	t.Run("空缓冲 flush 与空 delta drain 都返回 nil", func(t *testing.T) {
		var buf strings.Builder
		if got := flushPiThinkingLines(&buf); got != nil {
			t.Fatalf("flush of empty buffer = %q, want nil", got)
		}
		if got := drainPiThinkingLines(&buf, ""); got != nil {
			t.Fatalf("drain of empty delta = %q, want nil", got)
		}
	})

	t.Run("单个 delta 含多行一次全发", func(t *testing.T) {
		var buf strings.Builder
		got := drainPiThinkingLines(&buf, "a\nb\nc")
		if len(got) != 2 || got[0] != "a\n" || got[1] != "b\n" {
			t.Fatalf("lines = %q, want [\"a\\n\" \"b\\n\"]", got)
		}
		if buf.String() != "c" {
			t.Fatalf("remainder = %q, want %q", buf.String(), "c")
		}
	})

	// 回归：piThinkingCut 对整串续字节（非法 UTF-8）的回退下界是 1 而不是 0。
	// pi 的 delta 经 json.Unmarshal 解码后恒为合法 UTF-8，生产路径到不了这里；但
	// takePiThinkingLines 是包内可直接调用的，若切点返回 0，`for len(s) >= max`
	// 就永远切不动——这个用例在 cut=0 的实现下会超时/死循环。整串没有 rune 起点，
	// 每次只能切 1 字节；切 10 次后剩余恰好 8192 字节，piThinkingCut 走 `len(s) <=
	// max` 分支整块返回，所以是 10 个 1 字节块 + 1 个 8192 字节块，缓冲清空。
	t.Run("非法 UTF-8 续字节不会让切点卡死在 0", func(t *testing.T) {
		input := strings.Repeat("\x80", piThinkingLineMaxBytes+10)
		if cut := piThinkingCut(input, piThinkingLineMaxBytes); cut != 1 {
			t.Fatalf("piThinkingCut on continuation bytes = %d, want 1 (never 0)", cut)
		}
		var buf strings.Builder
		got := drainPiThinkingLines(&buf, input)
		if len(got) != 11 {
			t.Fatalf("forced split of invalid UTF-8 = %d chunk(s), want 11 (loop must terminate)", len(got))
		}
		for i, l := range got[:10] {
			if len(l) != 1 {
				t.Fatalf("chunk %d has %d bytes, want 1", i, len(l))
			}
		}
		if len(got[10]) != piThinkingLineMaxBytes {
			t.Fatalf("last chunk has %d bytes, want %d (exactly the cap → returned whole)", len(got[10]), piThinkingLineMaxBytes)
		}
		if buf.Len() != 0 {
			t.Fatalf("remainder = %d bytes, want 0", buf.Len())
		}
		if total := strings.Join(got, ""); len(total) != len(input) {
			t.Fatalf("split lost bytes: %d of %d", len(total), len(input))
		}
	})
}
