package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store/storetest"
)

// poolDB 打开测试独占的一个库, 连接池照生产 (sqldb.Open 的缺省).
func poolDB(t *testing.T) *sql.DB {
	t.Helper()
	return storetest.OpenPool(t)
}

// 生产连接池上几个写者并发做 "先读再写" 的短事务, 同时几个读者并发小查询: 写事务彼此串行, 一次不因抢锁失败, 计数一次不丢;
// 每条读都拿到自己的那一行, 不空, 不出错.
func TestPoolConcurrentWritersAndReadersStayConsistent(t *testing.T) {
	db := poolDB(t)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `CREATE TABLE crosstalk_t (id INTEGER PRIMARY KEY, v TEXT); CREATE TABLE crosstalk_c (id INTEGER PRIMARY KEY, n INTEGER)`); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 50; i++ {
		if _, err := db.ExecContext(ctx, `INSERT INTO crosstalk_t (id, v) VALUES ($1, $2)`, i, fmt.Sprintf("row-%d", i)); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO crosstalk_c (id, n) VALUES ($1, 0)`, i); err != nil {
			t.Fatal(err)
		}
	}
	var txs, txFailed atomic.Int64
	var firstErr sync.Map
	var writers sync.WaitGroup
	for w := 0; w < 4; w++ {
		writers.Add(1)
		go func(w int) {
			defer writers.Done()
			for i := 0; i < 100; i++ {
				id := (i+w*13)%50 + 1
				err := func() error {
					tx, err := db.BeginTx(ctx, nil)
					if err != nil {
						return err
					}
					defer func() { _ = tx.Rollback() }()
					var n int
					if err := tx.QueryRowContext(ctx, `SELECT n FROM crosstalk_c WHERE id=$1`, id).Scan(&n); err != nil {
						return err
					}
					if _, err := tx.ExecContext(ctx, `UPDATE crosstalk_c SET n=$2 WHERE id=$1`, id, n+1); err != nil {
						return err
					}
					return tx.Commit()
				}()
				if err != nil {
					txFailed.Add(1)
					firstErr.LoadOrStore("tx", err)
					continue
				}
				txs.Add(1)
			}
		}(w)
	}
	stop := make(chan struct{})
	var ok, wrong, empty, failed atomic.Int64
	var readers sync.WaitGroup
	for w := 0; w < 8; w++ {
		readers.Add(1)
		go func(w int) {
			defer readers.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				want := (i*7+w*3)%50 + 1
				var got int
				var v string
				err := db.QueryRowContext(ctx, `SELECT id, v FROM crosstalk_t WHERE id=$1`, want).Scan(&got, &v)
				switch {
				case errors.Is(err, sql.ErrNoRows):
					empty.Add(1)
				case err != nil:
					failed.Add(1)
					firstErr.LoadOrStore("read", err)
				case got != want || v != fmt.Sprintf("row-%d", want):
					wrong.Add(1)
				default:
					ok.Add(1)
				}
			}
		}(w)
	}
	writers.Wait()
	close(stop)
	readers.Wait()
	var sum int64
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(sum(n), 0) FROM crosstalk_c`).Scan(&sum); err != nil {
		t.Fatal(err)
	}
	t.Logf("reads: ok %d, wrong %d, empty %d, failed %d; transactions %d (failed %d), counter sum %d",
		ok.Load(), wrong.Load(), empty.Load(), failed.Load(), txs.Load(), txFailed.Load(), sum)
	firstErr.Range(func(k, v any) bool { t.Logf("first error (%s): %v", k, v); return true })
	if wrong.Load() != 0 || empty.Load() != 0 || failed.Load() != 0 || ok.Load() == 0 {
		t.Fatal("concurrent reads got the wrong rows or failed")
	}
	if txFailed.Load() != 0 || sum != txs.Load() || sum != 400 {
		t.Fatalf("lost updates: sum %d, committed %d, failed %d", sum, txs.Load(), txFailed.Load())
	}
}

// 生产连接池上的 Store: 几个 goroutine 同时往同一个会话入队输入, 同时列会话: 输入一条不丢, 会话进入运行中, 都不因抢锁失败.
func TestPoolConcurrentEnqueuesKeepEveryInput(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, poolDB(t))
	if err != nil {
		t.Fatal(err)
	}
	parent := &session.Session{WorkspaceID: 1, Role: "agent"}
	if err := st.CreateSession(ctx, parent); err != nil {
		t.Fatal(err)
	}
	child := &session.Session{WorkspaceID: 1, Role: "worker", ParentSessionID: &parent.ID, Depth: 1}
	if err := st.CreateSession(ctx, child); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				in := &session.Input{SessionID: child.ID, Kind: session.InputUser, Text: fmt.Sprintf("w%d-%d", w, i)}
				if _, err := st.EnqueueInputActiveWith(ctx, in, nil); err != nil {
					errs <- err
				}
			}
		}(w)
	}
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				if _, err := st.Sessions(ctx, ListFilter{WorkspaceID: 1}); err != nil {
					errs <- err
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent store call failed: %v", err)
	}
	queued, err := st.QueuedInputs(ctx, child.ID)
	if err != nil || len(queued) != 40 {
		t.Fatalf("queued inputs: %d (%v)", len(queued), err)
	}
	for id, want := range map[int64]session.Status{child.ID: session.Running, parent.ID: session.Idle} {
		got, err := st.Session(ctx, id)
		if err != nil || got.Status != want {
			t.Fatalf("session %d status: %+v (%v), want %s", id, got, err, want)
		}
	}
}

// 写事务开着时, 另一个等写锁的事务被取消 (如浏览器离开页面, 请求被撤): 它当场失败, 不占着库; 事务开到一半被取消的回滚,
// 写锁随之放开. 之后的写不用等.
func TestPoolCanceledTransactionsLeaveTheDatabaseFree(t *testing.T) {
	db := poolDB(t)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `CREATE TABLE cancel_t (id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY, n BIGINT)`); err != nil {
		t.Fatal(err)
	}
	holder, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := holder.ExecContext(ctx, `INSERT INTO cancel_t (n) VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	cctx, cancel := context.WithCancel(ctx)
	canceled := make(chan error, 1)
	go func() {
		tx, err := db.BeginTx(cctx, nil) // 排在 holder 的写锁后面, 等着时被取消
		if err == nil {
			_ = tx.Rollback()
		}
		canceled <- err
	}()
	time.Sleep(200 * time.Millisecond)
	cancel()
	select {
	case err := <-canceled:
		if err == nil {
			t.Fatal("BEGIN should fail once canceled")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the canceled BEGIN is still waiting for the write lock")
	}
	if err := holder.Commit(); err != nil {
		t.Fatal(err)
	}

	mctx, mcancel := context.WithCancel(ctx)
	mid, err := db.BeginTx(mctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mid.ExecContext(mctx, `INSERT INTO cancel_t (n) VALUES (2)`); err != nil {
		t.Fatal(err)
	}
	mcancel() // 事务开到一半被取消: 回滚, 放开写锁

	start := time.Now()
	wctx, wcancel := context.WithTimeout(ctx, 5*time.Second)
	defer wcancel()
	if _, err := db.ExecContext(wctx, `INSERT INTO cancel_t (n) VALUES (3)`); err != nil {
		t.Fatalf("write after the cancellations: %v (waited %s)", err, time.Since(start).Round(time.Millisecond))
	}
	if waited := time.Since(start); waited > 2*time.Second {
		t.Fatalf("the write waited %s", waited.Round(time.Millisecond))
	}
	var rows []int
	r, err := db.QueryContext(ctx, `SELECT n FROM cancel_t ORDER BY n`)
	rows, err = Collect(rows, r, err, ScanValue[int])
	if err != nil || fmt.Sprint(rows) != "[1 3]" {
		t.Fatalf("committed rows: %v (%v)", rows, err)
	}
}
