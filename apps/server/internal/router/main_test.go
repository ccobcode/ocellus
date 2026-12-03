package router

import (
	"os"
	"testing"

	"github.com/ccobcode/ocellus/internal/pgdb/pgdbtest"
)

// 这里的测试在 TEST_DATABASE_URL 的服务器上独占一个新建的库 (测试结束删掉), 包内的 TEST_DATABASE_URL 改指向它: clearNodeQueue
// 与这里的节点会让库里全部排队的任务失败或被领走, 不能碰别的包并行使用的共用库.
func TestMain(m *testing.M) { os.Exit(pgdbtest.Main(m, "router", nil)) }
