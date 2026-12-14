package main

import (
	"context"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	panel "github.com/aland685/keepalived-panel"
	"github.com/aland685/keepalived-panel/internal/api"
	"github.com/aland685/keepalived-panel/internal/auth"
	"github.com/aland685/keepalived-panel/internal/config"
	"github.com/aland685/keepalived-panel/internal/keepalived"
	"github.com/aland685/keepalived-panel/internal/notify"
)

// Version is injected at build time via -ldflags; defaults to 1.1.1.
var Version = "1.1.1"

func main() {
	port := envOr("PANEL_PORT", "18080")
	dataDir := envOr("DATA_DIR", "/data")
	nodeName := os.Getenv("NODE_NAME")
	panelPass := os.Getenv("PANEL_PASSWORD")

	store, err := config.NewStore(filepath.Join(dataDir, "config.json"), nodeName)
	if err != nil {
		log.Fatalf("init config store: %v", err)
	}

	authMgr, effectivePass, generated := auth.NewManager(panelPass)
	if generated {
		log.Printf("PANEL_PASSWORD not set. Generated temporary password: %s", effectivePass)
	}

	notifier := notify.NewSender()
	// Store generated keepalived runtime files inside container /tmp so NAS host ACL/mount umask never sets +x on keepalived.conf.
	kaDir := "/tmp/keepalived"
	mgr := keepalived.NewManager(store, notifier, kaDir)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	mgr.Start(ctx)

	webRoot, err := fs.Sub(panel.WebAssets, "web")
	if err != nil {
		log.Fatalf("load embedded web assets: %v", err)
	}

	srv := api.NewServer(store, authMgr, mgr, notifier, webRoot, Version)
	httpServer := &http.Server{
		Addr:              ":" + port,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("keepalived-panel listening on :%s (node=%s)", port, store.Get().NodeName)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("shutting down...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
	mgr.Stop()
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
