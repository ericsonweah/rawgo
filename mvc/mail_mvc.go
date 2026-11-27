package mvc

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/mail"
)

type mvcMailTransport struct {
	app *App
}

func (t *mvcMailTransport) SendMessage(ctx context.Context, msg *mail.Message) (*mail.SendReceipt, error) {
	if t == nil || t.app == nil {
		return nil, errors.New("mvc: nil mail transport")
	}
	if msg == nil {
		return nil, mail.ErrInvalidMessage
	}
	smtpAddr := ""
	if t.app.Config != nil {
		smtpAddr = strings.TrimSpace(t.app.Config.String("SMTP_ADDR", ""))
	}
	if smtpAddr == "" || t.app.Mailer == nil {
		if t.app.MailCapture != nil {
			return t.app.MailCapture.SendMessage(ctx, msg)
		}
		return nil, errors.New("mvc: no mail transport configured")
	}
	receipt, err := t.app.Mailer.SendMessage(ctx, msg)
	if err == nil && t.app.MailCapture != nil {
		_, _ = t.app.MailCapture.SendMessage(ctx, msg)
	}
	return receipt, err
}

func (a *App) configureMailIntegration() error {
	if a == nil {
		return nil
	}
	a.MailTemplates = mail.NewTemplateRegistry()
	a.MailCapture = mail.NewMemoryTransport()
	a.MailSuppressions = mail.NewSuppressionList()

	observer := func(ev mail.MailEvent) {
		if a.Metrics != nil {
			a.Metrics.Counter("rawgo_mail_events_total").Inc()
			switch ev.Kind {
			case mail.EventSent:
				a.Metrics.Counter("rawgo_mail_sent_total").Inc()
			case mail.EventSendFailed, mail.EventDeadLettered:
				a.Metrics.Counter("rawgo_mail_failed_total").Inc()
			}
		}
		if a.Events != nil {
			meta := map[string]any{
				"kind":            string(ev.Kind),
				"job_id":          ev.JobID,
				"message_id":      ev.MessageID,
				"recipient_count": ev.RecipientCount,
				"accepted_count":  ev.AcceptedCount,
				"rejected_count":  ev.RejectedCount,
				"status":          string(ev.Status),
				"duration_ms":     float64(ev.Duration.Microseconds()) / 1000.0,
			}
			if ev.Error != "" {
				meta["error"] = ev.Error
			}
			outEv := a.EnrichEventEnvelopeFromContext(context.Background(), event.Event{
				Name:     string(ev.Kind),
				Source:   "mail",
				Payload:  ev,
				Metadata: meta,
			}, event.KindOperational, event.GuaranteeBestEffort)
			_ = a.Events.Publish(context.Background(), outEv)
		}
	}

	smtpAddr := ""
	if a.Config != nil {
		smtpAddr = strings.TrimSpace(a.Config.String("SMTP_ADDR", ""))
	}
	a.Mailer = mail.NewSMTPClient(mail.SMTPOptions{
		Addr:     smtpAddr,
		Observer: observer,
	})

	spoolDir := ""
	if strings.TrimSpace(a.DataDir) != "" {
		spoolDir = filepath.Join(a.DataDir, "mail", "spool")
	}
	mq, err := mail.NewMailQueue(mail.QueueConfig{
		Transport:       &mvcMailTransport{app: a},
		SpoolDir:        spoolDir,
		Concurrency:     2,
		MaxPending:      500,
		MaxAttempts:     3,
		BaseRetryDelay:  20 * time.Millisecond,
		PollInterval:    15 * time.Millisecond,
		SuppressionList: a.MailSuppressions,
		Observer:        observer,
	})
	if err != nil {
		return err
	}
	a.MailQueue = mq

	if a.Health != nil {
		a.Health.Register("mail_queue", func(_ context.Context) error {
			if a.MailQueue == nil {
				return errors.New("mail queue not initialized")
			}
			return nil
		})
	}
	return nil
}

// EnqueueMail validates and enqueues an outbound email message onto the durable MVC MailQueue.
func (a *App) EnqueueMail(ctx context.Context, msg mail.Message) (string, error) {
	if a == nil || a.MailQueue == nil {
		return "", errors.New("mvc: mail queue is not initialized")
	}
	if strings.TrimSpace(msg.From) == "" && a.Config != nil {
		msg.From = a.Config.String("SMTP_FROM", "noreply@rawgo.local")
	}
	return a.MailQueue.Enqueue(ctx, msg)
}

// RenderAndEnqueueMail renders a registered template from a.MailTemplates and enqueues the resulting message.
func (a *App) RenderAndEnqueueMail(ctx context.Context, templateName string, data any, base mail.Message) (string, error) {
	if a == nil || a.MailTemplates == nil {
		return "", errors.New("mvc: mail template registry is not initialized")
	}
	if strings.TrimSpace(base.From) == "" && a.Config != nil {
		base.From = a.Config.String("SMTP_FROM", "noreply@rawgo.local")
	}
	msg, err := a.MailTemplates.Render(templateName, base, data)
	if err != nil {
		return "", err
	}
	return a.EnqueueMail(ctx, msg)
}

// SendVerificationEmail composes and enqueues a transactional email verification workflow message.
func (a *App) SendVerificationEmail(ctx context.Context, params mail.VerificationEmailParams) (string, error) {
	if strings.TrimSpace(params.AppName) == "" && a.Config != nil {
		params.AppName = a.Config.String("APP_NAME", "RawGo Application")
	}
	if strings.TrimSpace(params.From) == "" && a.Config != nil {
		params.From = a.Config.String("SMTP_FROM", "noreply@rawgo.local")
	}
	msg, err := mail.ComposeVerificationEmail(params)
	if err != nil {
		return "", err
	}
	return a.EnqueueMail(ctx, msg)
}

// SendPasswordResetEmail composes and enqueues a transactional password reset workflow message.
func (a *App) SendPasswordResetEmail(ctx context.Context, params mail.PasswordResetEmailParams) (string, error) {
	if strings.TrimSpace(params.AppName) == "" && a.Config != nil {
		params.AppName = a.Config.String("APP_NAME", "RawGo Application")
	}
	if strings.TrimSpace(params.From) == "" && a.Config != nil {
		params.From = a.Config.String("SMTP_FROM", "noreply@rawgo.local")
	}
	msg, err := mail.ComposePasswordResetEmail(params)
	if err != nil {
		return "", err
	}
	return a.EnqueueMail(ctx, msg)
}

// SendTransactionalReceipt composes and enqueues an itemized transactional receipt message.
func (a *App) SendTransactionalReceipt(ctx context.Context, params mail.TransactionalReceiptParams) (string, error) {
	if strings.TrimSpace(params.AppName) == "" && a.Config != nil {
		params.AppName = a.Config.String("APP_NAME", "RawGo Application")
	}
	if strings.TrimSpace(params.From) == "" && a.Config != nil {
		params.From = a.Config.String("SMTP_FROM", "noreply@rawgo.local")
	}
	msg, err := mail.ComposeTransactionalReceipt(params)
	if err != nil {
		return "", err
	}
	return a.EnqueueMail(ctx, msg)
}

// EnqueueMarkdownMail renders safe CommonMark + email components into paired HTML + plain-text
// multipart/alternative bodies via mail.ComposeMarkdownMessage and enqueues the message onto MailQueue.
func (a *App) EnqueueMarkdownMail(ctx context.Context, markdown string, layout *mail.MailLayout, base mail.Message) (string, error) {
	if a == nil || a.MailQueue == nil {
		return "", errors.New("mvc: mail queue is not initialized")
	}
	if strings.TrimSpace(base.From) == "" && a.Config != nil {
		base.From = a.Config.String("SMTP_FROM", "noreply@rawgo.local")
	}
	if layout == nil {
		appName := "RawGo Application"
		if a.Config != nil {
			appName = a.Config.String("APP_NAME", appName)
		}
		def := mail.DefaultMailLayout(appName)
		layout = &def
	}
	msg, err := mail.ComposeMarkdownMessage(base, markdown, layout)
	if err != nil {
		return "", err
	}
	return a.EnqueueMail(ctx, msg)
}

// ProcessInboundMail parses an inbound RFC 5322/MIME stream, optionally verifies its DKIM signature,
// inspects it for RFC 3464 DSN or ARF complaint reports, reconciles bounces against MailQueue /
// MailSuppressions, and emits MVC metrics and events.
func (a *App) ProcessInboundMail(ctx context.Context, r io.Reader, dkimLookup mail.DKIMKeyLookupFunc) (*mail.ParsedMessage, *mail.BounceReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rawBytes, err := io.ReadAll(io.LimitReader(r, 10<<20))
	if err != nil {
		return nil, nil, err
	}
	parsed, err := mail.ParseMessage(bytes.NewReader(rawBytes), mail.ParseOptions{
		MaxMessageBytes: 10 << 20,
	})
	if err != nil {
		return nil, nil, err
	}
	if dkimLookup != nil {
		if _, err := mail.VerifyDKIM(rawBytes, dkimLookup); err != nil {
			return parsed, nil, err
		}
	}
	bounce, _ := mail.ParseBounce(parsed)
	if a != nil {
		var reconciled bool
		if bounce != nil && a.MailQueue != nil {
			reconciled, _ = a.MailQueue.ReconcileBounce(*bounce)
		}
		if a.Metrics != nil {
			a.Metrics.Counter("rawgo_mail_inbound_total").Inc()
			if bounce != nil {
				a.Metrics.Counter("rawgo_mail_bounces_total").Inc()
				if reconciled {
					a.Metrics.Counter("rawgo_mail_bounces_reconciled_total").Inc()
				}
			}
		}
		if a.Events != nil {
			_ = a.Events.Publish(ctx, a.EnrichEventEnvelopeFromContext(ctx, event.Event{
				Name:    "mail.inbound.received",
				Source:  "mail",
				Payload: parsed,
				Metadata: map[string]any{
					"message_id": parsed.MessageID,
					"subject":    parsed.Subject,
				},
			}, event.KindDomain, event.GuaranteeBestEffort))
			if bounce != nil {
				_ = a.Events.Publish(ctx, a.EnrichEventEnvelopeFromContext(ctx, event.Event{
					Name:    "mail.bounce.detected",
					Source:  "mail",
					Payload: bounce,
					Metadata: map[string]any{
						"bounce_kind":         string(bounce.Kind),
						"final_recipient":     bounce.FinalRecipient,
						"original_message_id": bounce.OriginalMessageID,
						"reconciled":          reconciled,
					},
				}, event.KindDomain, event.GuaranteeBestEffort))
			}
		}
	}
	return parsed, bounce, nil
}
