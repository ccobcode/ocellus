package store

import (
	"context"
	"fmt"
	"testing"
)

// Collect 不吞错误: 查询失败, 某一行读不出来, 遍历到一半失败都报出来, 之后连接照常可用 (rows 已关闭); 没有结果时返回调用方给的初值.
func TestCollectReportsEveryFailureAndClosesRows(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	query := func(tx *Store, sql string) ([]int64, error) {
		rows, err := tx.QueryContext(ctx, sql)
		return Collect(nil, rows, err, ScanValue[int64])
	}
	err := st.InTx(ctx, func(tx *Tx) error {
		got, err := query(tx.Store, series(3, `g`))
		if err != nil || len(got) != 3 || got[2] != 3 {
			t.Fatalf("三行都读出来: %v, %v", got, err)
		}
		// 第一行就读不出来: 这里还有两行没读, rows 没关的话同一个事务里的下一条语句会失败.
		if got, err := query(tx.Store, series(3, `'x'`)); err == nil || got != nil {
			t.Fatalf("读不出来的行要报错: %v, %v", got, err)
		}
		if got, err := query(tx.Store, series(1, `g`)); err != nil || len(got) != 1 {
			t.Fatalf("rows 已关闭, 连接照常可用: %v, %v", got, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := query(st, `SELECT FROM no_such_table`); err == nil {
		t.Fatal("查询失败要报错")
	}
	if _, err := query(st, series(3, `json(CASE WHEN g = 2 THEN 'x' ELSE g END)`)); err == nil {
		t.Fatal("遍历到一半失败要报错 (rows.Err)")
	}
	rows, err := st.QueryContext(ctx, `SELECT 1 WHERE FALSE`)
	if got, err := Collect([]int64{}, rows, err, ScanValue[int64]); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("没有结果时返回非 nil 的初值: %v, %v", got, err)
	}
	rows, err = st.QueryContext(ctx, `SELECT 1 WHERE FALSE`)
	if got, err := Collect(nil, rows, err, ScanValue[int64]); err != nil || got != nil {
		t.Fatalf("初值为 nil 时没有结果还是 nil: %v, %v", got, err)
	}
}

// series 是 1 到 n 的每个 g 读一列 col 的查询.
func series(n int, col string) string {
	return fmt.Sprintf(`WITH RECURSIVE s(g) AS (SELECT 1 UNION ALL SELECT g + 1 FROM s WHERE g < %d) SELECT %s FROM s`, n, col)
}
