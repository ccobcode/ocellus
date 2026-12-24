package journal

import (
	"context"
	"strconv"
	"strings"
)

type ActorKind string

const (
	ActorUser      ActorKind = "user"
	ActorSession   ActorKind = "session"
	ActorAutomator ActorKind = "automator"
	ActorNode      ActorKind = "node"
	ActorSystem    ActorKind = "system"
)

// Actor 为写入发起人快照：会话在写入时固化 TeamID 与任务派发 Label，作业表落库全部四项供回填还原。
type Actor struct {
	Kind   ActorKind `json:"kind"`
	ID     string    `json:"id"`
	TeamID int64     `json:"team_id,omitempty"`
	Label  string    `json:"label,omitempty"`
}

func User(name string) Actor {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "user"
	}
	return Actor{Kind: ActorUser, ID: name}
}

func Session(id, teamID int64, label string) Actor {
	return Actor{Kind: ActorSession, ID: strconv.FormatInt(id, 10), TeamID: teamID, Label: label}
}

func Automator(id string) Actor { return Actor{Kind: ActorAutomator, ID: id} }

func Node(id int64) Actor { return Actor{Kind: ActorNode, ID: strconv.FormatInt(id, 10)} }

func System(name string) Actor { return Actor{Kind: ActorSystem, ID: name} }

type actorKey struct{}

// WithActor 在 ctx 中写明会话外工具调用的发起人；会话内的发起人由会话推导。
func WithActor(ctx context.Context, a Actor) context.Context {
	return context.WithValue(ctx, actorKey{}, a)
}

// ActorFrom 取 WithActor 写明的发起人；未写明时为零值，以它署名的流水会被拒绝。
func ActorFrom(ctx context.Context) Actor {
	a, _ := ctx.Value(actorKey{}).(Actor)
	return a
}

func (a Actor) Valid() bool {
	switch a.Kind {
	case ActorUser, ActorSession, ActorAutomator, ActorNode, ActorSystem:
		return strings.TrimSpace(a.ID) != ""
	}
	return false
}

// Operator 仅对控制台用户（ActorUser）返回 true，用于人工专有操作鉴权。
func (a Actor) Operator() bool { return a.Kind == ActorUser }

func (a Actor) SessionID() int64 {
	if a.Kind != ActorSession {
		return 0
	}
	id, _ := strconv.ParseInt(a.ID, 10, 64)
	return id
}
