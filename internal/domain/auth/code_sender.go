package auth

import (
	"bytes"
	"context"
	"fmt"
	"html/template"

	"github.com/kerynex/kerynex-server/internal/infra"
)

// CodeSender abstracts SMS and email delivery for verification codes.
// The auth.Service depends on this interface; the concrete
// implementation is assembled at startup from independent SMS and
// Email providers via NewCompositeCodeSender.
type CodeSender interface {
	SendSMS(ctx context.Context, phone string, code string) error
	SendEmail(ctx context.Context, email string, code string) error
}

// ──────────────────────────────────────────────────────────────────
// Composite code sender (production path)
// ──────────────────────────────────────────────────────────────────

// CompositeCodeSender combines independent SMS and Email providers
// into the CodeSender interface expected by auth.Service. It renders
// application-side templates before delegating to the providers.
type CompositeCodeSender struct {
	sms           infra.SMSProvider
	email         infra.EmailProvider
	smsTemplate   *template.Template
	emailSubject  *template.Template
	emailBodyTmpl *template.Template
}

// CodeSenderConfig holds template strings for verification code
// messages. Templates use Go text/template syntax with a single
// variable {{.Code}}.
type CodeSenderConfig struct {
	// SMSTemplate is the SMS body template.
	// Default: "Your verification code is {{.Code}}. It expires in 5 minutes."
	SMSTemplate string `yaml:"sms_template"`

	// EmailSubjectTemplate is the email subject template.
	// Default: "Your verification code"
	EmailSubjectTemplate string `yaml:"email_subject_template"`

	// EmailBodyTemplate is the email HTML body template.
	// Default: a simple HTML template containing the code.
	EmailBodyTemplate string `yaml:"email_body_template"`
}

const (
	defaultSMSTemplate          = `Your verification code is {{.Code}}. It expires in 5 minutes.`
	defaultEmailSubjectTemplate = `Your verification code`
	defaultEmailBodyTemplate    = `<!DOCTYPE html>
<html>
<head><meta charset="UTF-8"></head>
<body style="font-family: sans-serif; padding: 20px;">
  <h2>Verification Code</h2>
  <p>Your verification code is:</p>
  <p style="font-size: 32px; font-weight: bold; letter-spacing: 4px; color: #333;">{{.Code}}</p>
  <p>This code expires in 5 minutes. If you did not request this, please ignore this email.</p>
</body>
</html>`
)

type codeData struct {
	Code string
}

var _ CodeSender = (*CompositeCodeSender)(nil)

// NewCompositeCodeSender creates a CodeSender backed by independent
// SMS and Email providers with configurable message templates.
func NewCompositeCodeSender(sms infra.SMSProvider, email infra.EmailProvider, cfg CodeSenderConfig) (*CompositeCodeSender, error) {
	if cfg.SMSTemplate == "" {
		cfg.SMSTemplate = defaultSMSTemplate
	}
	if cfg.EmailSubjectTemplate == "" {
		cfg.EmailSubjectTemplate = defaultEmailSubjectTemplate
	}
	if cfg.EmailBodyTemplate == "" {
		cfg.EmailBodyTemplate = defaultEmailBodyTemplate
	}

	smsTmpl, err := template.New("sms").Parse(cfg.SMSTemplate)
	if err != nil {
		return nil, fmt.Errorf("parse sms template: %w", err)
	}
	subjectTmpl, err := template.New("email_subject").Parse(cfg.EmailSubjectTemplate)
	if err != nil {
		return nil, fmt.Errorf("parse email subject template: %w", err)
	}
	bodyTmpl, err := template.New("email_body").Parse(cfg.EmailBodyTemplate)
	if err != nil {
		return nil, fmt.Errorf("parse email body template: %w", err)
	}

	return &CompositeCodeSender{
		sms:           sms,
		email:         email,
		smsTemplate:   smsTmpl,
		emailSubject:  subjectTmpl,
		emailBodyTmpl: bodyTmpl,
	}, nil
}

func (c *CompositeCodeSender) SendSMS(ctx context.Context, phone string, code string) error {
	if receipt, ok := ctx.Value(deletionReceiptKey{}).(string); ok {
		return c.sms.SendSMS(ctx, phone, fmt.Sprintf("Kerynex permanent deletion code %s (5 min). Never share. After confirmation, check the private receipt in Help. Cleanup target 24h. Receipt valid until 30 days after completion. %s", code, receipt))
	}
	content, err := renderTemplate(c.smsTemplate, code)
	if err != nil {
		return fmt.Errorf("render sms template: %w", err)
	}
	return c.sms.SendSMS(ctx, phone, content)
}

func (c *CompositeCodeSender) SendEmail(ctx context.Context, email string, code string) error {
	if receipt, ok := ctx.Value(deletionReceiptKey{}).(string); ok {
		body := fmt.Sprintf(`<h2>Kerynex · Permanent deletion / 永久注销</h2>
<p>Verification code / 验证码</p><strong>%s</strong>
<p>Valid for 5 minutes. Only enter this if you requested deletion. Never share this message.</p>
<p>五分钟内有效。仅在本人申请注销时输入，请勿转发此邮件。</p>
<p>Private receipt / 私密回执</p><code style="overflow-wrap:anywhere">%s</code>
<p>After confirming deletion, enter this receipt under Help → Check status on your service website. Sign-out is immediate. Allow 24 hours for server cleanup. Delays are possible. The receipt works until 30 days after completion.</p>
<p>确认注销后立即退出登录。请在服务官网的「用户支持 → 查询进度」输入回执，查看清理进度与完成结果。服务端预计在 24 小时内完成，可能延迟。回执在完成后 30 天失效。</p>`, template.HTMLEscapeString(code), template.HTMLEscapeString(receipt))
		return c.email.SendEmail(ctx, email, "Kerynex account deletion / 账号注销", body)
	}
	subject, err := renderTemplate(c.emailSubject, code)
	if err != nil {
		return fmt.Errorf("render email subject template: %w", err)
	}
	body, err := renderTemplate(c.emailBodyTmpl, code)
	if err != nil {
		return fmt.Errorf("render email body template: %w", err)
	}
	return c.email.SendEmail(ctx, email, subject, body)
}

func renderTemplate(tmpl *template.Template, code string) (string, error) {
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, codeData{Code: code}); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// ──────────────────────────────────────────────────────────────────
// Log code sender (development only)
// ──────────────────────────────────────────────────────────────────

// LogCodeSender is a development-only CodeSender that records
// delivery attempts without revealing identities or codes.
// It delegates to the infra-level log providers.
type LogCodeSender struct {
	composite *CompositeCodeSender
}

var _ CodeSender = (*LogCodeSender)(nil)

// NewLogCodeSender creates a LogCodeSender with default templates.
func NewLogCodeSender() *LogCodeSender {
	c, _ := NewCompositeCodeSender(
		infra.NewLogSMSProvider(),
		infra.NewLogEmailProvider(),
		CodeSenderConfig{},
	)
	return &LogCodeSender{composite: c}
}

func (s *LogCodeSender) SendSMS(ctx context.Context, phone string, code string) error {
	return s.composite.SendSMS(ctx, phone, code)
}

func (s *LogCodeSender) SendEmail(ctx context.Context, email string, code string) error {
	return s.composite.SendEmail(ctx, email, code)
}
