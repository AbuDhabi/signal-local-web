package main

import (
	"context"
	"log"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/AbuDhabi/signal-local-web/internal/config"
	signalsvc "github.com/AbuDhabi/signal-local-web/internal/signal"
	"github.com/AbuDhabi/signal-local-web/internal/store"
	"github.com/AbuDhabi/signal-local-web/internal/web"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	// signal-cli (installed via Flatpak: org.asamk.SignalCli 0.14.11)
	// is used via its JSON-RPC daemon (HTTP); register/verify go
	// through the CLI. Default command:
	// `flatpak run org.asamk.SignalCli` — see docs/signal-cli.md.
	client := signalsvc.NewClient(cfg.CLICommand, cfg.Account, cfg.CLIDataDir, cfg.RPCAddr, cfg.StartDaemon, cfg.CLITimeout)

	st, err := store.New(filepath.Join(cfg.DataDir, "messages.json"))
	if err != nil {
		log.Fatalf("store: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	defer client.StopDaemon()

	// Start the daemon in the background (returns at once, so the UI
	// loads immediately); it restarts itself if it exits. Non-fatal:
	// register/verify and the UI still work without it.
	_ = client.StartDaemon(ctx)

	srv := web.New(cfg, client, st)
	if err := srv.Run(ctx); err != nil && err.Error() != "http: Server closed" {
		log.Fatalf("server: %v", err)
	}
}
