package arch

import "testing"

// 日志只经 log/slog (结构化, 消息英文): 非测试代码不引标准库 log.
func TestCodeLogsThroughSlog(t *testing.T) {
	mod := modulePath(t)
	files := scan(t, mod)
	if len(files) == 0 {
		t.Fatal("没扫到 Go 文件")
	}
	for _, f := range files {
		if f.deps["log"] {
			t.Errorf("%s 引了标准库 log: 改用 log/slog", f.rel)
		}
	}
}
