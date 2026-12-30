package infra

import (
	"context"
	"errors"

	"github.com/twilio/twilio-go"
	twilioApi "github.com/twilio/twilio-go/rest/api/v2010"
)

// TwilioSMSProvider sends SMS messages via the official Twilio Go SDK.
type TwilioSMSProvider struct {
	client     *twilio.RestClient
	fromNumber string
}

// TwilioConfig holds Twilio SMS configuration.
type TwilioConfig struct {
	AccountSID string `yaml:"account_sid"`
	AuthToken  string `yaml:"auth_token"`
	FromNumber string `yaml:"from_number"` // e.g. "+1234567890"
}

var _ SMSProvider = (*TwilioSMSProvider)(nil)

// NewTwilioSMSProvider creates a Twilio-backed SMSProvider using the
// official SDK (github.com/twilio/twilio-go).
func NewTwilioSMSProvider(cfg TwilioConfig) *TwilioSMSProvider {
	client := twilio.NewRestClientWithParams(twilio.ClientParams{
		Username: cfg.AccountSID,
		Password: cfg.AuthToken,
	})
	return &TwilioSMSProvider{
		client:     client,
		fromNumber: cfg.FromNumber,
	}
}

func (p *TwilioSMSProvider) SendSMS(_ context.Context, phone string, content string) error {
	params := &twilioApi.CreateMessageParams{}
	params.SetTo(phone)
	params.SetFrom(p.fromNumber)
	params.SetBody(content)

	_, err := p.client.Api.CreateMessage(params)
	if err != nil {
		return errors.New("twilio send sms failed")
	}
	return nil
}
