package store

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 按轮翻页: 至多 rounds 轮, 累计到 bytes 就停在那一轮的开头 (不切开一轮); 最近的一轮自己就超了, 从它的末尾往前按字节截;
// 不在轮里的消息归在它前面那一轮的页里; before 往前翻, MessagesRoundsAfter 从 after 往后翻 (切法对称); 翻到头是空页.
func TestMessagesRoundsCutsAtRoundStartsWithinABudget(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	s := &session.Session{WorkspaceID: 1, Role: "agent", Title: "paging"}
	if err := st.CreateSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	// seq: 0..1 是第 1 轮, 2 不在轮里, 3..5 第 2 轮, 6..7 第 3 轮 (6 很大), 8..9 第 4 轮
	rounds := []int{1, 1, 0, 2, 2, 2, 3, 3, 4, 4}
	for seq, r := range rounds {
		text := "x"
		if seq == 6 {
			text = strings.Repeat("big ", 3000)
		}
		parts, _ := json.Marshal([]map[string]string{{"type": "text", "text": text}})
		if _, err := st.db.ExecContext(ctx, `INSERT INTO agent_messages (session_id, seq, role, kind, parts, round) VALUES ($1,$2,'user','',$3,$4)`,
			s.ID, seq, parts, r); err != nil {
			t.Fatal(err)
		}
	}
	seqs := func(before, n, bytes int) []int {
		t.Helper()
		msgs, err := st.MessagesRounds(ctx, s.ID, before, n, bytes)
		if err != nil {
			t.Fatal(err)
		}
		var out []int
		for _, m := range msgs {
			out = append(out, m.Seq)
		}
		return out
	}
	const plenty = 1 << 20
	if got := seqs(-1, 2, plenty); !slices.Equal(got, []int{6, 7, 8, 9}) {
		t.Fatalf("the latest two rounds: %v", got)
	}
	if got := seqs(-1, 3, plenty); !slices.Equal(got, []int{3, 4, 5, 6, 7, 8, 9}) {
		t.Fatalf("three rounds: %v", got)
	}
	if got := seqs(3, 3, plenty); !slices.Equal(got, []int{0, 1, 2}) {
		t.Fatalf("the message outside rounds comes with the page before the next round start: %v", got)
	}
	if got := seqs(-1, 4, 1000); !slices.Equal(got, []int{8, 9}) {
		t.Fatalf("the byte budget stops before the big round, at a round start: %v", got)
	}
	if got := seqs(6, 1, plenty); !slices.Equal(got, []int{3, 4, 5}) {
		t.Fatalf("paging back from seq 6 gives round 2: %v", got)
	}
	if got := seqs(8, 4, 1000); !slices.Equal(got, []int{7}) {
		t.Fatalf("a round over the budget alone is cut from its end by bytes: %v", got)
	}
	if got := seqs(0, 3, plenty); len(got) != 0 {
		t.Fatalf("nothing before the first message: %v", got)
	}

	after := func(after, n, bytes int) []int {
		t.Helper()
		msgs, err := st.MessagesRoundsAfter(ctx, s.ID, after, n, bytes)
		if err != nil {
			t.Fatal(err)
		}
		var out []int
		for _, m := range msgs {
			out = append(out, m.Seq)
		}
		return out
	}
	if got := after(-1, 2, plenty); !slices.Equal(got, []int{0, 1, 2, 3, 4, 5}) {
		t.Fatalf("the first two rounds, with the message outside rounds: %v", got)
	}
	if got := after(2, 1, plenty); !slices.Equal(got, []int{3, 4, 5}) {
		t.Fatalf("paging forward from seq 2 gives round 2: %v", got)
	}
	if got := after(3, 1, plenty); !slices.Equal(got, []int{4, 5}) {
		t.Fatalf("a page starting inside a round runs to the next round start: %v", got)
	}
	if got := after(-1, 4, 1000); !slices.Equal(got, []int{0, 1, 2, 3, 4, 5}) {
		t.Fatalf("the byte budget stops before the big round, at a round start: %v", got)
	}
	if got := after(5, 2, 1000); !slices.Equal(got, []int{6}) {
		t.Fatalf("a round over the budget alone is cut from its start by bytes: %v", got)
	}
	if got := after(7, 3, plenty); !slices.Equal(got, []int{8, 9}) {
		t.Fatalf("the page ends with the history: %v", got)
	}
	if got := after(9, 3, plenty); len(got) != 0 {
		t.Fatalf("nothing after the last message: %v", got)
	}
}
