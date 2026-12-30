package infra

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ses"
	"github.com/aws/aws-sdk-go-v2/service/ses/types"
)

// SESEmailProvider sends emails via AWS Simple Email Service.
type SESEmailProvider struct {
	client *ses.Client
	from   string
}

// SESConfig holds AWS SES configuration.
type SESConfig struct {
	Region    string `yaml:"region"`
	From      string `yaml:"from"`       // sender address, e.g. "noreply@example.com"
	AccessKey string `yaml:"access_key"` // empty = use IAM role credentials
	SecretKey string `yaml:"secret_key"`
}

var _ EmailProvider = (*SESEmailProvider)(nil)

// NewSESEmailProvider creates an SES-backed EmailProvider.
func NewSESEmailProvider(ctx context.Context, cfg SESConfig) (*SESEmailProvider, error) {
	opts := []func(*awsconfig.LoadOptions) error{
		awsconfig.WithRegion(cfg.Region),
	}
	if cfg.AccessKey != "" {
		opts = append(opts, awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(cfg.AccessKey, cfg.SecretKey, ""),
		))
	}

	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("load aws config for ses: %w", err)
	}

	return &SESEmailProvider{
		client: ses.NewFromConfig(awsCfg),
		from:   cfg.From,
	}, nil
}

func (p *SESEmailProvider) SendEmail(ctx context.Context, to string, subject string, htmlBody string) error {
	input := &ses.SendEmailInput{
		Source: aws.String(p.from),
		Destination: &types.Destination{
			ToAddresses: []string{to},
		},
		Message: &types.Message{
			Subject: &types.Content{
				Data:    aws.String(subject),
				Charset: aws.String("UTF-8"),
			},
			Body: &types.Body{
				Html: &types.Content{
					Data:    aws.String(htmlBody),
					Charset: aws.String("UTF-8"),
				},
			},
		},
	}

	_, err := p.client.SendEmail(ctx, input)
	if err != nil {
		return errors.New("ses send email failed")
	}
	return nil
}
