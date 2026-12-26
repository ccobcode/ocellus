package loop

import "strings"

// maxSummaryOutput 为摘要请求预留输出上限（Profile.MaxOutput 为 0 时采用此值）。
const maxSummaryOutput = 20_000

func reservedForSummary(maxOutput int) int {
	if maxOutput <= 0 || maxOutput > maxSummaryOutput {
		return maxSummaryOutput
	}
	return maxOutput
}

func compactionBuffer(effective int) int {
	switch {
	case effective >= 800_000:
		return 50_000
	case effective >= 400_000:
		return 30_000
	default:
		return 13_000
	}
}

// outputReserve 为窗口中始终留给输出的 token 数（至多占窗口一半）：自动压缩阈值据此预留，单次请求的输出上限不低于它。
func outputReserve(p Profile) int { return min(reservedForSummary(p.MaxOutput), p.Window/2) }

// autoThreshold 计算触发自动压缩的上下文阈值（token）：窗口减去预留输出与分档余量；
// 余量至多占剩余的四分之一，阈值始终为正。
func autoThreshold(p Profile) int {
	effective := p.Window - outputReserve(p)
	return effective - min(compactionBuffer(effective), effective/4)
}

// inputDriftPercent 为输入计数的误差余量：本地估算与网关自带的分词器都可能与供应商计数不一致（pi-mono #10497 记录 OpenRouter 多计达 12%）。
const inputDriftPercent = 15

// outputRoom 计算输入为 tokens 时窗口还能容纳的输出；不低于 outputReserve，输入已超窗时由供应商拒绝并触发超窗压缩。
func outputRoom(p Profile, tokens int) int {
	return max(p.Window-tokens-tokens*inputDriftPercent/100, outputReserve(p))
}

// sinceCompaction 从最近一条 compaction 摘要截取历史，并保留摘要之前的 system/developer 指令。
func sinceCompaction(msgs []Message) []Message {
	for i := len(msgs) - 1; i >= 0; i-- {
		for _, p := range msgs[i].Parts {
			if p.Type == "compaction" {
				return append(instructionMessages(msgs[:i]), msgs[i:]...)
			}
		}
	}
	return msgs
}

func instructionMessages(msgs []Message) []Message {
	var out []Message
	for _, m := range msgs {
		if m.Role == "system" || m.Role == "developer" {
			out = append(out, m)
		}
	}
	return out
}

// 上下文本地估算系数：文本按 UTF-8 字节/3（同 Claude Code），图片按 2000 token，PDF 按每页 3000 token（未知页数按单张图片计）。
const (
	bytesPerToken = 3
	mediaTokens   = 2000
	pdfPageTokens = 3000
)

func mediaEstimate(media []Media) int {
	n := 0
	for _, m := range media {
		if m.IsPDF() && m.Pages > 0 {
			n += m.Pages * pdfPageTokens
		} else {
			n += mediaTokens
		}
	}
	return n
}

// ContextTokens 估算下一轮请求的上下文 token 数：以最近一条带用量的 assistant 回复为基线加上后续估算；
// 无用量基线时全量估算历史，系统提示与工具定义。
func ContextTokens(spec Spec, msgs []Message) int {
	bytes, media := 0, 0
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.Role == "assistant" && m.Meta != nil && m.Meta.Usage.Input+m.Meta.Usage.Output > 0 {
			return m.Meta.Usage.Input + m.Meta.Usage.Output + bytes/bytesPerToken + media
		}
		for _, p := range m.Parts {
			bytes += len(p.Text) + len(p.Data) + len(p.Name) + len(p.Input) + len(p.Output) + len(p.Summary)
			media += mediaEstimate(p.Media)
		}
	}
	for _, s := range spec.System {
		bytes += len(s)
	}
	for _, t := range spec.Tools {
		bytes += len(t.Name) + len(t.Description) + len(t.Schema)
	}
	return bytes/bytesPerToken + media
}

// compactionPrompt 为摘要请求末尾的 user 指令；请求复用主对话 system 与 tools 以命中提示缓存，故在文本中禁止工具调用。
const compactionPrompt = `Pause the current task and compact the conversation above into a summary that lets the work continue later. Output text only; do not call any tools. Requirements:
1. Keep the task's goal, the important context and conclusions, the key actions taken and their results, and the directions not yet finished.
2. Keep every instruction, constraint and preference the user gave, one by one, without generalizing them; state the approaches the user corrected.
3. Drop small talk, repetition, and intermediate judgments that later results overturned.
4. Do not add information the conversation does not contain.
5. Wrap the summary in <summary>...</summary>.`

// 压缩接续文案沿用 Claude Code；自动压缩追加续跑提示。
const (
	compactionLead   = "This session is being continued from a previous conversation that ran out of context. The summary below covers the earlier portion of the conversation."
	compactionResume = "Continue the conversation from where it left off without asking the user any further questions. Resume directly — do not acknowledge the summary, do not recap what was happening, do not preface with \"I'll continue\" or similar. Pick up the last task as if the break never happened."
)

// CompactionText 格式化 compaction 片段发给模型的文本。
func CompactionText(p Part) string {
	text := compactionLead + "\n\nSummary:\n" + strings.TrimSpace(p.Summary)
	if p.Auto {
		text += "\n\n" + compactionResume
	}
	return text
}
