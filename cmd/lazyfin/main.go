package main

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"
	"unicode/utf8"

	"lazyfin/internal/agent"
	"lazyfin/internal/httpapi"
	"lazyfin/internal/store"
)

//go:embed all:webdist
var embeddedWeb embed.FS

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--healthcheck":
			os.Exit(runHealthcheck())
		case "--reset-auth":
			os.Exit(runResetAuth())
		case "--reset-password":
			newPwd := ""
			if len(os.Args) > 2 {
				newPwd = os.Args[2]
			} else {
				newPwd = os.Getenv("LAZYFIN_RESET_PASSWORD")
			}
			os.Exit(runResetPassword(newPwd))
		}
	}

	logger := log.New(os.Stdout, "[lazyfin] ", log.LstdFlags)

	addr := envOr("LAZYFIN_ADDR", ":8787")
	dataDir := envOr("LAZYFIN_DATA_DIR", "/data")
	dbPath := envOr("LAZYFIN_DB_PATH", filepath.Join(dataDir, "lazyfin.db"))
	authDisabled := strings.EqualFold(envOr("LAZYFIN_AUTH_DISABLED", "false"), "true")

	st, err := store.Open(dbPath)
	if err != nil {
		logger.Fatalf("open store failed: %v", err)
	}
	defer func() {
		if err := st.Close(); err != nil {
			logger.Printf("close store error: %v", err)
		}
	}()

	envCfg := agent.TeamConfigFromEnv()
	agentClient := agent.NewDynamicClient(envCfg, func(ctx context.Context) agent.TeamConfig {
		rec, err := st.GetLLMTeamConfig(ctx)
		if err != nil {
			return agent.TeamConfig{}
		}
		return agent.TeamConfigFromStore(rec)
	})

	var staticFS fs.FS
	if sub, err := fs.Sub(embeddedWeb, "webdist"); err == nil {
		if _, err := sub.Open("index.html"); err == nil {
			staticFS = sub
		}
	}

	apiSrv := httpapi.NewServer(httpapi.Options{
		Store:        st,
		Agent:        agentClient,
		StaticFS:     staticFS,
		Logger:       logger,
		CSRFCheck:    true,
		AuthDisabled: authDisabled,
	})

	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           apiSrv,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      300 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		logger.Printf("LazyFin %s listening on %s (db=%s, llm_configured=%v)", httpapi.AppVersion, addr, dbPath, agentClient.Status(context.Background()).Configured)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Fatalf("http server error: %v", err)
		}
	}()

	<-ctx.Done()
	logger.Printf("shutting down gracefully...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		logger.Printf("shutdown error: %v", err)
	}
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func resolveHealthcheckAddr(addr string) string {
	trimmed := strings.TrimSpace(addr)
	host, port, err := net.SplitHostPort(trimmed)
	if err != nil {
		if strings.HasPrefix(trimmed, ":") {
			return "127.0.0.1" + trimmed
		}
		return trimmed
	}
	switch host {
	case "", "0.0.0.0", "::", "*":
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

func runHealthcheck() int {
	addr := envOr("LAZYFIN_ADDR", ":8787")
	target := resolveHealthcheckAddr(addr)
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + target + "/api/health")
	if err != nil {
		return 1
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return 0
	}
	return 1
}

func runResetAuth() int {
	logger := log.New(os.Stdout, "[lazyfin] ", log.LstdFlags)
	dataDir := envOr("LAZYFIN_DATA_DIR", "/data")
	dbPath := envOr("LAZYFIN_DB_PATH", filepath.Join(dataDir, "lazyfin.db"))

	st, err := store.Open(dbPath)
	if err != nil {
		logger.Printf("reset-auth failed to open db (%s): %v", dbPath, err)
		return 1
	}
	defer st.Close()

	if err := st.ResetAuth(context.Background()); err != nil {
		logger.Printf("reset-auth failed: %v", err)
		return 1
	}
	logger.Printf("已清除登录账户与所有会话（财务数据未受影响）。请重新打开网页设置新的账户和密码。")
	return 0
}

func runResetPassword(newPassword string) int {
	logger := log.New(os.Stdout, "[lazyfin] ", log.LstdFlags)
	if strings.TrimSpace(newPassword) == "" || utf8.RuneCountInString(newPassword) < 6 {
		logger.Printf("用法: /lazyfin --reset-password <至少6位新密码>（或设置环境变量 LAZYFIN_RESET_PASSWORD）")
		return 1
	}
	dataDir := envOr("LAZYFIN_DATA_DIR", "/data")
	dbPath := envOr("LAZYFIN_DB_PATH", filepath.Join(dataDir, "lazyfin.db"))

	st, err := store.Open(dbPath)
	if err != nil {
		logger.Printf("reset-password failed to open db (%s): %v", dbPath, err)
		return 1
	}
	defer st.Close()

	u, err := st.ResetSingleUserPassword(context.Background(), newPassword)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			logger.Printf("尚未初始化任何用户，请直接打开网页创建账户。")
			return 1
		}
		logger.Printf("reset-password failed: %v", err)
		return 1
	}
	logger.Printf("已重置用户 %q 的登录密码，旧会话已全部失效。", u.Username)
	return 0
}
