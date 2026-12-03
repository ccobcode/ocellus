package harness

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
)

var loopRe = regexp.MustCompile(`^/loop(?:\s+([\s\S]*))?$`)
var loopEvery = regexp.MustCompile(`^(\d+)([smhd])(?:\s+|$)`)

// loopSteps 为标准 cron 可整除的分钟间隔档位.
var loopSteps = func() []int {
	out := []int{1, 2, 3, 4, 5, 6, 10, 12, 15, 20, 30}
	for _, h := range []int{1, 2, 3, 4, 6, 8, 12} {
		out = append(out, h*60)
	}
	for d := 1; d <= 31; d++ {
		out = append(out, d*1440)
	}
	return out
}()

// loopInterval 将间隔换算为标准 cron 及可读描述: 秒向上取整至分钟, 按对数距离取最接近的可整除档位.
func loopInterval(n int, unit string) (string, string) {
	minutes := map[string]float64{"s": 1.0 / 60, "m": 1, "h": 60, "d": 1440}[unit] * float64(n)
	want := max(1, int(math.Ceil(minutes)))
	best := loopSteps[0]
	for _, s := range loopSteps {
		if math.Abs(math.Log(float64(s)/float64(want))) < math.Abs(math.Log(float64(best)/float64(want))) {
			best = s
		}
	}
	switch {
	case best < 60:
		return fmt.Sprintf("*/%d * * * *", best), plural(best, "minute")
	case best < 1440:
		return fmt.Sprintf("0 */%d * * *", best/60), plural(best/60, "hour")
	}
	return fmt.Sprintf("0 0 */%d * *", best/1440), plural(best/1440, "day")
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// loopContext 展开 /loop [间隔] <任务> (同 Claude Code): 指定间隔引导模型建 CronCreate 定时, 省略间隔引导其经 ScheduleWakeup 自调度.
type loopContext struct{}

func (c loopContext) register(l *lifecycle) { l.on(RoundInput, "loop", c.command) }

func (loopContext) command(_ context.Context, o *Occasion) Contribution {
	if !commandInput(o.Input.Kind) || instruction(o.Input.Role) {
		return Contribution{}
	}
	if part, ok := loopCommand(o.Input.Text); ok {
		return Contribution{Parts: []loop.Part{part}}
	}
	return Contribution{}
}

func loopCommand(text string) (part loop.Part, ok bool) {
	m := loopRe.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil {
		return loop.Part{}, false
	}
	rest := strings.TrimSpace(m[1])
	if rest == "" {
		return reminderPart("The user ran /loop without saying what to repeat: ask what to do and how often."), true
	}
	var reminder string
	if i := loopEvery.FindStringSubmatch(rest); i != nil {
		n, _ := strconv.Atoi(i[1])
		expr, every := loopInterval(n, strings.ToLower(i[2]))
		rest = strings.TrimSpace(rest[len(i[0]):])
		reminder = fmt.Sprintf("The user ran /loop to repeat the task in <ocellus-loop-prompt> at a fixed interval. First create a recurring schedule with CronCreate: cron %s (every %s; cron only takes intervals that divide evenly, so tell the user when this differs from the %s%s they wrote), and prompt exactly the content of <ocellus-loop-prompt>. Then do the task once right away. In your reply give the interval and the schedule id; to stop, delete it with CronDelete (the user can also delete it in the console).",
			expr, every, i[1], i[2])
	} else {
		reminder = "The user ran /loop to repeat the task in <ocellus-loop-prompt>, at an interval you choose. Do it once now, then schedule the next run with ScheduleWakeup: delaySeconds between 60 and 3600, short while something is in progress (a task running, a result pending) and long when nothing is moving; prompt exactly \"/loop \" followed by the content of <ocellus-loop-prompt>, so the next run goes through this flow again; reason in one sentence on why that wait. When the matter is settled and needs no more watching, do not call ScheduleWakeup again; the loop ends there, and tell the user."
	}
	return textPart([]any{systemReminder{Text: reminder}, ocellusLoopPrompt{Prompt: rest}}), true
}
