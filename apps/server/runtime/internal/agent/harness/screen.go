package harness

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
)

// screenContext 在用户消息携带的控制台视图发生变化时, 以 <system-reminder> 全量注入最新视图.
type screenContext struct{}

func (c screenContext) register(l *lifecycle) { l.on(RoundInput, "screen", c.attach) }

type screenState struct {
	Screen string `json:"screen"`
}

func (screenContext) attach(_ context.Context, o *Occasion) Contribution {
	screen := strings.TrimSpace(o.Input.Screen)
	if screen == "" || !o.fromHuman() {
		return Contribution{}
	}
	var was screenState
	if known := o.known("screen"); known != nil && json.Unmarshal(known, &was) == nil && was.Screen == screen {
		return Contribution{}
	}
	return Contribution{Parts: []loop.Part{reminderPart("When the user sent this message, the console showed:\n" + screen)}, State: screenState{Screen: screen}}
}
