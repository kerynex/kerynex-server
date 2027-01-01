package infra

import (
	"context"
	"fmt"
	"github.com/kerynex/kerynex-server/internal/config"

	"github.com/kerynex/kerynex-x/kxlog"
)

// EmailProvider abstracts email delivery. Implementations call
// external services (AWS SES, SendGrid, etc.); the dev environment
// uses LogEmailProvider which records delivery attempts only.
type EmailProvider interface {
	SendEmail(ctx context.Context, to string, subject string, htmlBody string) error
}

// LogEmailProvider is a development-only EmailProvider that records
// attempts without storing recipients or message contents.
type LogEmailProvider struct{}

var _ EmailProvider = (*LogEmailProvider)(nil)

// NewLogEmailProvider creates a LogEmailProvider.
func NewLogEmailProvider() *LogEmailProvider {
	return &LogEmailProvider{}
}

func (p *LogEmailProvider) SendEmail(_ context.Context, to string, subject string, htmlBody string) error {
	kxlog.Info("email delivery suppressed in development mode")
	return nil
}

// NewEmailProvider selects the configured delivery channel.
func NewEmailProvider(ctx context.Context, cfg config.EmailDeliveryConfig) (EmailProvider, error) {
	switch cfg.Provider {
	case "smtp":
		return NewSMTPEmailProvider(cfg.SMTP)
	case "ses":
		return NewSESEmailProvider(ctx, SESConfig{
			Region:    cfg.SES.Region,
			From:      cfg.SES.From,
			AccessKey: cfg.SES.AccessKey,
			SecretKey: cfg.SES.SecretKey,
		})
	case "log", "":
		return NewLogEmailProvider(), nil
	default:
		return nil, fmt.Errorf("unknown email provider: %q", cfg.Provider)
	}
}
