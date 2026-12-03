package loop

// pairToolResults 为单次请求修复 tool_call 与 tool_result 配对 (不修改持久化历史):
// 丢弃孤立结果, 为缺失结果补中断错误, 并将同条 user 消息中的结果置于文本之前.
func pairToolResults(msgs []Message) []Message {
	// tool_result 仅匹配紧邻上一条 assistant 消息中的 tool_call.
	filtered := make([]Message, 0, len(msgs))
	for i, m := range msgs {
		if m.Role != "user" {
			filtered = append(filtered, m)
			continue
		}
		ids := map[string]bool{}
		if i > 0 && msgs[i-1].Role == "assistant" {
			for _, p := range msgs[i-1].Parts {
				if p.Type == "tool_call" {
					ids[p.ToolUseID] = true
				}
			}
		}
		parts := make([]Part, 0, len(m.Parts))
		for _, p := range m.Parts {
			if p.Type == "tool_result" && !ids[p.ToolUseID] {
				continue
			}
			parts = append(parts, p)
		}
		if len(parts) == 0 && len(m.Parts) > 0 {
			continue
		}
		m.Parts = parts
		filtered = append(filtered, m)
	}

	out := make([]Message, 0, len(filtered)+1)
	for i := 0; i < len(filtered); i++ {
		m := filtered[i]
		out = append(out, m)
		if m.Role != "assistant" {
			continue
		}
		var calls []Part
		for _, p := range m.Parts {
			if p.Type == "tool_call" {
				calls = append(calls, p)
			}
		}
		if len(calls) == 0 {
			continue
		}
		var next *Message
		if i+1 < len(filtered) && filtered[i+1].Role == "user" {
			next = &filtered[i+1]
		}
		answered := map[string]bool{}
		if next != nil {
			for _, p := range next.Parts {
				if p.Type == "tool_result" {
					answered[p.ToolUseID] = true
				}
			}
		}
		var missing []Part
		for _, c := range calls {
			if answered[c.ToolUseID] {
				continue
			}
			missing = append(missing, ResultPart(c.ToolUseID, ToolResult{Output: Unfinished("an earlier round was interrupted here by an error or a stop"), IsError: true}))
		}
		if len(missing) == 0 {
			continue
		}
		if next != nil {
			merged := Message{Role: "user", Parts: append(missing, next.Parts...)}
			out = append(out, merged)
			i++
		} else {
			out = append(out, Message{Role: "user", Parts: missing})
		}
	}

	for i := range out {
		if out[i].Role != "user" {
			continue
		}
		var results, rest []Part
		for _, p := range out[i].Parts {
			if p.Type == "tool_result" {
				results = append(results, p)
			} else {
				rest = append(rest, p)
			}
		}
		out[i].Parts = append(results, rest...)
	}
	return out
}
