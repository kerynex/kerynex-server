package main

import (
	"context"
	"fmt"
	"github.com/kerynex/kerynex-server/internal/session"

	"github.com/minio/minio-go/v7"

	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-server/internal/domain/agent"
	"github.com/kerynex/kerynex-server/internal/domain/auth"
	"github.com/kerynex/kerynex-server/internal/domain/contact"
	"github.com/kerynex/kerynex-server/internal/domain/conversation"
	"github.com/kerynex/kerynex-server/internal/domain/group"
	"github.com/kerynex/kerynex-server/internal/domain/media"
	"github.com/kerynex/kerynex-server/internal/domain/message"
	"github.com/kerynex/kerynex-server/internal/domain/push"
	"github.com/kerynex/kerynex-server/internal/domain/sync"
	"github.com/kerynex/kerynex-server/internal/domain/user"
	"github.com/kerynex/kerynex-server/internal/infra"
)

// services holds all domain service instances.
type services struct {
	Auth         *auth.Service
	User         *user.Service
	Contact      *contact.Service
	Group        *group.Service
	Push         *push.Service
	Media        *media.Service
	Conversation *conversation.Service
	Message      *message.Service
	Stream       *message.StreamService
	Sync         *sync.SyncService
	Agent        *agent.Service

	// Repos/validators needed by handlers but not wrapped in a service.
	UserRepo       user.Repository
	ContactRepo    contact.Repository
	AgentRepo      agent.Repository
	MessageRepo    *message.Repository
	APIValidator   *auth.TokenValidator
	AgentValidator *agent.TokenValidator
}

func initServices(ctx context.Context, d *deps, cfg *config.ServerConfig) (*services, error) {
	// Fail before serving requests if the budget migration is missing.
	if cfg.Auth.DevFixedCode == "" && (cfg.Client.EmailLoginEnabled() || cfg.Client.PhoneLoginEnabled()) {
		if _, err := d.PG.Exec(ctx, "SELECT scope,subject,used,expires_at,cooldown_until,owner FROM verification_budgets LIMIT 0"); err != nil {
			return nil, fmt.Errorf("verification budget schema unavailable; run --migrate-postgres: %w", err)
		}
	}
	// Repositories.
	userRepo := user.NewPGRepo(d.PG)
	deviceRepo := user.NewPGDeviceRepo(d.PG)
	contactRepo := contact.NewPGRepo(d.PG)
	groupRepo := group.NewPGRepo(d.PG)
	agentRepo := agent.NewPGRepo(d.PG)
	sessionStore := auth.NewSessionStore(d.Redis, d.PG)
	sessionStore.DevelopmentFixedCode = cfg.Auth.DevFixedCode != ""
	msgRepo := message.NewRepository(d.Stores.Messages, d.Redis, d.PG)

	// Validators.
	apiValidator := &auth.TokenValidator{Store: session.Store{Redis: d.Redis, DB: d.PG}}
	agentValidator := agent.NewTokenValidator(agentRepo, d.Redis)

	// Verification code sender.
	codeSender, err := buildCodeSender(ctx, cfg.Verify)
	if err != nil {
		return nil, fmt.Errorf("build code sender: %w", err)
	}

	// Services.
	messageSvc := message.NewService(msgRepo, d.Pub, message.NewRedisCallbackStore(d.Redis), agentRepo, &userInfoAdapter{userRepo})
	messageSvc.SetReactionConfig(cfg.Client.ReactionSettings())
	contactSvc := contact.NewService(contactRepo, userRepo, agentRepo, d.Pub, msgRepo)
	agentSvc := agent.NewService(agentRepo, userRepo, groupRepo, contactSvc, contactRepo, contactRepo, groupRepo, agentValidator, d.Pub, d.Redis, d.BG, cfg.Webhook.SkipURLValidation)
	var mediaService *media.Service
	if cfg.Media.IsEnabled() {
		if cfg.Media.Provider == "oss" {
			mediaService = media.NewOSSService(media.NewPGRepo(d.PG), media.NewSessionStore(d.Redis), cfg.Media)
		} else {
			presigner, err := buildMediaPresigner(cfg)
			if err != nil {
				return nil, fmt.Errorf("build storage presigner: %w", err)
			}
			publicURLs, downloadSigner, err := buildMediaURLAccess(cfg, presigner)
			if err != nil {
				return nil, fmt.Errorf("build media URL access: %w", err)
			}
			mediaService = media.NewServiceWithURLs(media.NewPGRepo(d.PG), media.NewSessionStore(d.Redis), d.MinIO, presigner, cfg.MinIO.Bucket, publicURLs, downloadSigner)
		}
		mediaService.ConfigureLimits(cfg.Media.Limits)
		mediaService.CanDownload = msgRepo.CanDownload
	}
	outboxCtx, stopOutbox := context.WithCancel(ctx)
	outboxDone := make(chan struct{})
	go func() { defer close(outboxDone); messageSvc.RunReactionOutbox(outboxCtx) }()
	cleanupDone := make(chan struct{})
	go func() {
		defer close(cleanupDone)
		if mediaService != nil {
			mediaService.RunCleanup(outboxCtx)
		}
	}()
	budgetDone := make(chan struct{})
	go func() { defer close(budgetDone); sessionStore.RunBudgetCleanup(outboxCtx) }()
	eraseDone := make(chan struct{})
	go func() { defer close(eraseDone); messageSvc.RunErasure(outboxCtx, d.Stores) }()
	grantDone := make(chan struct{})
	go func() { defer close(grantDone); messageSvc.RunGrantCleanup(outboxCtx) }()
	d.stopBackground = func() {
		stopOutbox()
		<-outboxDone
		<-cleanupDone
		<-budgetDone
		<-grantDone
		<-eraseDone
	}

	return &services{
		Auth: auth.NewService(userRepo, deviceRepo, sessionStore, codeSender, d.Pub, auth.ServiceConfig{
			BcryptCost:      cfg.Auth.BcryptCost,
			AccessTokenTTL:  cfg.Auth.AccessTokenTTL,
			RefreshTokenTTL: cfg.Auth.RefreshTokenTTL,
			DevFixedCode:    cfg.Auth.DevFixedCode,
		}),
		User:         user.NewService(userRepo, deviceRepo, sessionStore, d.Pub, d.BG),
		Contact:      contactSvc,
		Group:        group.NewService(groupRepo, userRepo, contactRepo, agentRepo, d.Pub, msgRepo, cfg.Group.MaxMembers, cfg.Group.MaxAgents, cfg.Group.MinMembers),
		Push:         push.NewService(deviceRepo),
		Media:        mediaService,
		Conversation: conversation.NewService(conversation.NewPGRepo(d.PG), d.Pub),
		Message:      messageSvc,
		Stream:       message.NewStreamService(d.Redis, d.Pub, msgRepo),
		Sync:         sync.NewSyncService(d.Stores.Updates, d.PG, cfg.Diff.MaxGap, cfg.Diff.MaxBatch),
		Agent:        agentSvc,

		UserRepo:       userRepo,
		ContactRepo:    contactRepo,
		AgentRepo:      agentRepo,
		MessageRepo:    msgRepo,
		APIValidator:   apiValidator,
		AgentValidator: agentValidator,
	}, nil
}

func buildMediaPresigner(cfg *config.ServerConfig) (*minio.Core, error) {
	presignEndpoint := cfg.Media.S3.PresignEndpoint
	forcePathStyle := cfg.Media.S3.ForcePathStyleEnabled(cfg.MinIO.Region == "")
	public := cfg.MinIO
	if cfg.Media.S3.PresignUseSSL != nil {
		public.UseSSL = *cfg.Media.S3.PresignUseSSL
	}
	presigner, err := infra.NewMinIOPresignerWithEndpoint(public, presignEndpoint, forcePathStyle)
	if err != nil {
		return nil, err
	}
	return presigner, nil
}

func buildMediaURLAccess(cfg *config.ServerConfig, presigner *minio.Core) (media.PublicURLBuilder, media.DownloadURLSigner, error) {
	publicBaseURL := cfg.Media.PublicBaseURL

	privateMode := cfg.Media.PrivateMode
	if privateMode == "" {
		privateMode = config.MediaPrivateURLModeS3Presigned
	}

	publicURLs := media.NewBaseURLPublicURLBuilder(publicBaseURL)
	switch privateMode {
	case config.MediaPrivateURLModeS3Presigned:
		return publicURLs, media.NewS3DownloadURLSigner(presigner), nil
	case config.MediaPrivateURLModeCloudFrontSigned:
		baseURL := cfg.Media.CloudFront.BaseURL
		if baseURL == "" {
			baseURL = publicBaseURL
		}
		if cfg.Media.CloudFront.KeyPairID == "" {
			return nil, nil, fmt.Errorf("media.cloudfront.key_pair_id is required")
		}
		if cfg.Media.CloudFront.PrivateKeyPEM == "" {
			return nil, nil, fmt.Errorf("media.cloudfront.private_key_pem is required")
		}
		signer, err := media.NewCloudFrontDownloadURLSigner(baseURL, cfg.Media.CloudFront.KeyPairID, cfg.Media.CloudFront.PrivateKeyPEM)
		if err != nil {
			return nil, nil, err
		}
		return publicURLs, signer, nil
	default:
		return nil, nil, fmt.Errorf("unsupported media.private_url_mode %q", privateMode)
	}
}

// buildCodeSender creates a CodeSender from the verify delivery config.
// When no provider is configured (or provider is "log"), it falls back
// to the development log providers.
func buildCodeSender(ctx context.Context, cfg config.VerifyDeliveryConfig) (auth.CodeSender, error) {
	sms, err := buildSMSProvider(cfg.SMS)
	if err != nil {
		return nil, err
	}
	email, err := buildEmailProvider(ctx, cfg.Email)
	if err != nil {
		return nil, err
	}
	return auth.NewCompositeCodeSender(sms, email, auth.CodeSenderConfig{
		SMSTemplate:          cfg.Template.SMS,
		EmailSubjectTemplate: cfg.Template.EmailSubject,
		EmailBodyTemplate:    cfg.Template.EmailBody,
	})
}

func buildSMSProvider(cfg config.SMSDeliveryConfig) (infra.SMSProvider, error) {
	switch cfg.Provider {
	case "twilio":
		return infra.NewTwilioSMSProvider(infra.TwilioConfig{
			AccountSID: cfg.Twilio.AccountSID,
			AuthToken:  cfg.Twilio.AuthToken,
			FromNumber: cfg.Twilio.FromNumber,
		}), nil
	case "log", "":
		return infra.NewLogSMSProvider(), nil
	default:
		return nil, fmt.Errorf("unknown sms provider: %q", cfg.Provider)
	}
}

func buildEmailProvider(ctx context.Context, cfg config.EmailDeliveryConfig) (infra.EmailProvider, error) {
	switch cfg.Provider {
	case "smtp":
		return infra.NewSMTPEmailProvider(cfg.SMTP)
	case "ses":
		return infra.NewSESEmailProvider(ctx, infra.SESConfig{
			Region:    cfg.SES.Region,
			From:      cfg.SES.From,
			AccessKey: cfg.SES.AccessKey,
			SecretKey: cfg.SES.SecretKey,
		})
	case "log", "":
		return infra.NewLogEmailProvider(), nil
	default:
		return nil, fmt.Errorf("unknown email provider: %q", cfg.Provider)
	}
}

// userInfoAdapter adapts user.Repository to message.UserLookup.
type userInfoAdapter struct {
	repo user.Repository
}

func (a *userInfoAdapter) FindUserInfoByID(ctx context.Context, userID int32) (*sharedv1.UserInfo, error) {
	u, err := a.repo.FindByID(ctx, userID)
	if err != nil || u == nil {
		return nil, err
	}
	return u.ToUserInfo(), nil
}
