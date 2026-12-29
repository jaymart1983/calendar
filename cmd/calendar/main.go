package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"

	"github.com/jaymart1983/calendar/internal/domain"
	"github.com/jaymart1983/calendar/web"
	"github.com/jaymart1983/homelab-ops/platform/pkg/aithread"
	"github.com/jaymart1983/homelab-ops/platform/pkg/auth"
	"github.com/jaymart1983/homelab-ops/platform/pkg/comms"
	"github.com/jaymart1983/homelab-ops/platform/pkg/config"
	"github.com/jaymart1983/homelab-ops/platform/pkg/db"
	"github.com/jaymart1983/homelab-ops/platform/pkg/jobs"
	"github.com/jaymart1983/homelab-ops/platform/pkg/mcp"
	"github.com/jaymart1983/homelab-ops/platform/pkg/media"
	"github.com/jaymart1983/homelab-ops/platform/pkg/notify"
	"github.com/jaymart1983/homelab-ops/platform/pkg/server"
	"github.com/jaymart1983/homelab-ops/platform/pkg/sse"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctx := context.Background()

	cfg, err := config.LoadFromEnv()
	if err != nil {
		logger.Error("invalid configuration", "err", err)
		os.Exit(1)
	}
	// Calendar always enables timezone (plus phone when configured) in ProfileSettingsPanel.
	cfg.ProfileFields.Timezone = true

	secretBox, err := domain.NewSecretBox(os.Getenv("CALENDAR_TOKEN_ENCRYPTION_KEY"), cfg.SessionKey)
	if err != nil {
		logger.Error("invalid token encryption key", "err", err)
		os.Exit(1)
	}

	var (
		authStore   auth.Store
		mcpStore    mcp.Store
		domainStore domain.Store
	)
	if cfg.DatabaseURL != "" {
		pool, err := db.Open(ctx, cfg.DatabaseURL)
		if err != nil {
			logger.Error("failed to open database", "err", err)
			os.Exit(1)
		}
		defer pool.Close()
		authStore = auth.NewPostgresStore(pool)
		mcpStore = mcp.NewPostgresStore(pool)
		domainStore = domain.NewPostgresStore(pool)
	} else {
		logger.Warn("DATABASE_URL unset; running with ephemeral in-memory stores")
		authStore = auth.NewMemoryStore()
		mcpStore = mcp.NewMemoryStore()
		domainStore = domain.NewMemoryStore()
	}

	commsSvc := comms.NewService(cfg, logger)

	authSvc := auth.NewService(cfg, authStore, nil)
	authSvc.SetEmailSender(func(ctx context.Context, to, subject, body string) error {
		_, err := commsSvc.Send(ctx, comms.OutboundMessage{
			Channel: comms.ChannelEmail,
			To:      to,
			Subject: subject,
			Body:    body,
		})
		return err
	})
	authSvc.SetSMSSender(func(ctx context.Context, to, body string) error {
		_, err := commsSvc.Send(ctx, comms.OutboundMessage{
			Channel: comms.ChannelSMS,
			To:      to,
			Body:    body,
		})
		return err
	})

	mcpSrv := mcp.NewServer(cfg, mcpStore, authSvc, authStore)
	mcpSrv.SetServerInfo(mcp.ServerInfo{
		Name:         cfg.AppSlug,
		Title:        cfg.AppName,
		Version:      "1.0.0",
		Description:  "Unified household calendar with Google sync, Gmail AI triage, M365 busy mirroring, public booking, and contributor scheduling.",
		WebsiteURL:   cfg.PublicOrigin,
		Instructions: "Use calendar_* tools to inspect household schedules, find open slots, manage events, approve AI triage items, check contributor availability, and trigger syncs.",
	})

	mux := http.NewServeMux()
	authSvc.RegisterRoutes(mux)
	mcpSrv.RegisterRoutes(mux)

	broker := sse.NewBroker()
	broker.RegisterRoutes(mux, authSvc)

	var aiProvider aithread.Provider = &aithread.EchoProvider{}
	if cfg.GeminiAPIKey != "" {
		aiProvider = aithread.NewGeminiProvider(cfg.GeminiAPIKey, cfg.GeminiModel)
	}
	aiSvc := aithread.NewService(aiProvider, broker, "You are the household scheduling assistant for Calendar.")
	aiSvc.RegisterRoutes(mux, authSvc)

	notifySvc := notify.NewService(broker, cfg.VAPIDPublicKey)
	notifySvc.RegisterRoutes(mux, authSvc)

	sched := jobs.NewScheduler(logger)
	sched.SetCronSecret(cfg.JobCronSecret)
	sched.RegisterRoutes(mux, authSvc)

	mediaStore, err := media.NewStoreFromConfig(cfg, 25<<20)
	if err != nil {
		logger.Error("failed to initialize media store", "err", err)
		os.Exit(1)
	}
	mediaStore.RegisterRoutes(mux, authSvc)
	commsSvc.RegisterRoutes(mux, authSvc)

	calSvc := domain.NewService(domain.Options{
		Config:     cfg,
		Store:      domainStore,
		AuthSvc:    authSvc,
		AuthStore:  authStore,
		SecretBox:  secretBox,
		CommsSvc:   commsSvc,
		Broker:     broker,
		NotifySvc:  notifySvc,
		MediaStore: mediaStore,
		Scheduler:  sched,
		Logger:     logger,
	})
	calSvc.SeedInvitedEmails(ctx)
	calSvc.Register(mux, mcpSrv)

	if !cfg.DisableInternalJobSchedule {
		sched.Start(ctx)
	}

	if err := server.ListenAndServe(ctx, server.Options{
		Config:          cfg,
		Mux:             mux,
		WebFS:           web.StaticFS(),
		Logger:          logger,
		ExtraCSRFExempt: []string{"/share-target", "/api/public/book/"},
	}); err != nil {
		logger.Error("server exited with error", "err", err)
		os.Exit(1)
	}
}
