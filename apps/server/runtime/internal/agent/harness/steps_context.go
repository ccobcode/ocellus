package harness

import (
	"context"
	"fmt"
	"strings"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// stepsContext 在压缩后 (ContextReset) 将当前步骤清单重新注入上下文.
type stepsContext struct{ st *store.Store }

func (c stepsContext) register(l *lifecycle) { l.on(ContextReset, "steps", c.plan) }

func (c stepsContext) plan(ctx context.Context, o *Occasion) Contribution {
	steps, err := c.st.Steps(ctx, o.Session.ID)
	if err != nil || len(steps) == 0 {
		return Contribution{}
	}
	var b strings.Builder
	b.WriteString("The context was just compacted. The current plan (step list):")
	for _, t := range steps {
		fmt.Fprintf(&b, "\n#%d [%s] %s", t.ID, t.Status, t.Subject)
	}
	return Contribution{Parts: []loop.Part{reminderPart(b.String())}}
}
