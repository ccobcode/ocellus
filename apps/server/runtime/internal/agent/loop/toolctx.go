package loop

import "context"

type toolUseKey struct{}

// WithToolUseID 将当前工具调用 id 写入 ctx.
func WithToolUseID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, toolUseKey{}, id)
}

// ToolUseIDFrom 取出当前工具调用 id, 缺失返回空串.
func ToolUseIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(toolUseKey{}).(string)
	return id
}

type earlierKey struct{}

// withEarlier 将批内先于当前组完成的调用写入 ctx (同组并发项彼此不可见).
func withEarlier(ctx context.Context, earlier []BatchCall) context.Context {
	return context.WithValue(ctx, earlierKey{}, earlier)
}

// SeenEarlier 返回同批先完成调用中最近一次访问 path 的内容摘要, 供整批落库前的后续调用 (如先 Read 后 Edit) 读取.
func SeenEarlier(ctx context.Context, path string) (sum string, ok bool) {
	earlier, _ := ctx.Value(earlierKey{}).([]BatchCall)
	for i := len(earlier) - 1; i >= 0; i-- {
		if r := earlier[i].Result; r != nil && r.Seen != nil && r.Seen.Path == path {
			return r.Seen.Sum, true
		}
	}
	return "", false
}
