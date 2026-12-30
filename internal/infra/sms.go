package infra

import (
	"context"

	"github.com/kerynex/kerynex-x/kxlog"
)

// SMSProvider abstracts SMS delivery. Implementations call external
// gateways (Twilio, Alibaba Cloud SMS, etc.); the dev environment
// uses LogSMSProvider which records delivery attempts only.
type SMSProvider interface {
	SendSMS(ctx context.Context, phone string, content string) error
}

// LogSMSProvider is a development-only SMSProvider that records
// attempts without storing recipients or message contents.
type LogSMSProvider struct{}

var _ SMSProvider = (*LogSMSProvider)(nil)

// NewLogSMSProvider creates a LogSMSProvider.
func NewLogSMSProvider() *LogSMSProvider {
	return &LogSMSProvider{}
}

func (p *LogSMSProvider) SendSMS(_ context.Context, phone string, content string) error {
	kxlog.Info("sms delivery suppressed in development mode")
	return nil
}
