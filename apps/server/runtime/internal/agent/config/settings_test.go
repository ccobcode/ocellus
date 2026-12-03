package config

import (
	"encoding/json"
	"testing"
	"time"
)

// 时长在 JSON 里写成人读的样子, 读回来是同一个值; 写错了报出怎么写.
func TestDurationReadsAndWritesLikeTheSettingsPage(t *testing.T) {
	for v, want := range map[time.Duration]string{
		0: "0s", 30 * time.Second: "30s", 15 * time.Minute: "15m", 2 * time.Hour: "2h", 90 * time.Minute: "1h30m", 90 * time.Second: "1m30s",
	} {
		b, err := json.Marshal(Duration(v))
		if err != nil || string(b) != `"`+want+`"` {
			t.Errorf("%v 写成 %s, 期望 %q", v, b, want)
		}
		var back Duration
		if err := json.Unmarshal(b, &back); err != nil || time.Duration(back) != v {
			t.Errorf("%s 读回来是 %v (%v)", b, time.Duration(back), err)
		}
	}
	var d Duration
	if err := json.Unmarshal([]byte(`"15 分钟"`), &d); err == nil {
		t.Fatal("写错的时长要报错")
	}
}
