// Command openrunner-server 是 openrunner 的 HTTP 服务入口（ADR-0002）。
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/fghosth/openrunner/core"

	"github.com/fghosth/openrunner/server/api"
	"github.com/fghosth/openrunner/server/store"
	"github.com/fghosth/openrunner/server/web"
)

var version = "dev"

func main() {
	var (
		dataDir = flag.String("data", defaultDataDir(), "数据目录（SQLite 库所在位置）")
		addr    = flag.String("addr", ":8080", "监听地址")
	)
	flag.Parse()

	dbPath := filepath.Join(*dataDir, "openrunner.db")
	if err := os.MkdirAll(*dataDir, 0o700); err != nil {
		log.Fatalf("创建数据目录失败: %v", err)
	}

	// OPENRUNNER_DB_DSN 非空 → MySQL；否则 SQLite（默认，见 ADR-0002）
	db, err := store.OpenFromEnv(dbPath)
	if err != nil {
		log.Fatalf("打开数据库失败: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			log.Printf("关闭数据库失败: %v", err)
		}
	}()

	// 领域库连通性冒烟：证明 server→core 依赖成立（walking skeleton）
	if err := (core.Athlete{Name: "default"}).Validate(); err != nil {
		log.Fatalf("领域库不可用: %v", err)
	}

	srv := &http.Server{
		Addr:              *addr,
		Handler:           api.NewMux(db.Gorm(), version, web.Handler()),
		ReadHeaderTimeout: 5 * time.Second,
		// WriteTimeout 必须设：/export（整档案 + base64 流）与
		// /activities/{id}/stream（上万采样点 × 8 通道）都是大响应，
		// 慢客户端能把 goroutine 挂到天荒地老。5 分钟足够写出最大的档案。
		WriteTimeout: 5 * time.Minute,
		IdleTimeout:  2 * time.Minute,
	}

	// 收到 SIGINT/SIGTERM 就停：先停止接收新请求、让在飞的请求跑完，
	// 再取消调度 goroutine。不这么做的话，进程被硬杀时正在跑的同步会留下
	// 一条 status=running 的 sync_runs 记录，永远不会被收尾。
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// 云同步定时任务（票 15）；OPENRUNNER_SYNC_ENABLED=false 可关闭
	if getenv("OPENRUNNER_SYNC_ENABLED") != "false" {
		startScheduler(ctx, db.Gorm())
	}
	// 赛历定期更新（默认每 7 天；表为空时启动后先拉一次，否则新装的地图要空一周）
	// OPENRUNNER_RACES_ENABLED=false 可关闭（e2e 用：别让测试去打第三方站点）
	if getenv("OPENRUNNER_RACES_ENABLED") != "false" {
		startRaceCalendarScheduler(ctx, db.Gorm())
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("openrunner %s listening on %s (data: %s)", version, *addr, dbPath)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("服务异常退出: %v", err)
		}
	case <-ctx.Done():
		log.Printf("收到退出信号，等待在飞请求结束……")
		shutCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutCtx); err != nil {
			log.Printf("优雅退出超时，强制关闭: %v", err)
			_ = srv.Close()
		}
		log.Printf("已退出")
	}
}

func defaultDataDir() string {
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".openrunner")
	}
	return "./data"
}

func getenv(key string) string {
	return os.Getenv(key)
}
