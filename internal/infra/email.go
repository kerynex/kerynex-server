package infra

import (
	"context"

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
