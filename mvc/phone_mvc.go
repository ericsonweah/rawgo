package mvc

import (
	"context"
	"errors"
	"html/template"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/notify"
	"github.com/ericsonweah/rawgo/primitives/phone"
	"github.com/ericsonweah/rawgo/primitives/security"
)

func (app *App) configurePhoneIntegration(secretBytes []byte) error {
	reg := phone.DefaultRegistry().Clone()
	provider := phone.NewMemoryTelephonyProvider()

	verifyKey, err := security.DeriveKey(secretBytes, "rawgo-mvc-phone-verification", 32)
	if err != nil {
		return err
	}

	isProd := app.Config.String("APP_ENV", "") == "production"
	provider.AllowReservedTest = !isProd

	verifier := phone.NewVerificationService(phone.VerificationConfig{
		CodeLength:         6,
		TTL:                5 * time.Minute,
		Cooldown:           30 * time.Second,
		MaxAttempts:        5,
		MaxStartsPerWindow: 5,
		RateLimitWindow:    15 * time.Minute,
		AttestationTTL:     24 * time.Hour,
		SigningSecret:      verifyKey,
		AppName:            app.Config.String("APP_NAME", "RawGo"),
		AllowReservedTest:  !isProd,
		Registry:           reg,
		SMS:                provider,
		Voice:              provider,
	})

	app.PhoneRegistry = reg
	app.PhoneProvider = provider
	app.PhoneVerifier = verifier

	// Register "sms" and "voice" notification channels on app.Notifications via public APIs
	if app.Notifications != nil {
		app.Notifications.RegisterChannel(notify.ChannelFunc{
			ChannelName: "sms",
			Fn: func(ctx context.Context, n notify.Notification) error {
				if strings.TrimSpace(n.RecipientAddress) == "" {
					return errors.New("recipient phone number is required for sms notification channel")
				}
				_, err := app.SendSMS(ctx, n.RecipientAddress, app.Config.String("PHONE_DEFAULT_REGION", "US"), n.Body, true)
				return err
			},
		})
		app.Notifications.RegisterChannel(notify.ChannelFunc{
			ChannelName: "voice",
			Fn: func(ctx context.Context, n notify.Notification) error {
				if strings.TrimSpace(n.RecipientAddress) == "" {
					return errors.New("recipient phone number is required for voice notification channel")
				}
				num, err := app.ParsePhone(n.RecipientAddress, app.Config.String("PHONE_DEFAULT_REGION", "US"))
				if err != nil {
					return err
				}
				_, err = app.PhoneProvider.InitiateVoiceCall(ctx, phone.VoiceCallRequest{
					ID:             n.ID,
					To:             num,
					SpokenPrompt:   n.Body,
					Purpose:        n.Category,
					ConsentGranted: true,
				})
				if err == nil {
					app.Metrics.Counter("rawgo_phone_voice_calls_total").Inc()
				}
				return err
			},
		})
	}

	// Register reusable MVC business operations for HTTP controllers, CLI commands, and background jobs
	app.RegisterOperation("phone.parse", func(_ context.Context, a *App, input map[string]any) (any, error) {
		raw, _ := input["phone"].(string)
		region, _ := input["region"].(string)
		if region == "" {
			region = a.Config.String("PHONE_DEFAULT_REGION", "US")
		}
		num, err := a.ParsePhone(raw, region)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"e164":          num.E164,
			"region_iso2":   num.RegionISO2,
			"country_name":  num.CountryName,
			"type":          string(num.Type),
			"international": phone.FormatWithRegistry(num, phone.FormatInternational, a.PhoneRegistry),
			"national":      phone.FormatWithRegistry(num, phone.FormatNational, a.PhoneRegistry),
			"rfc3966":       phone.FormatWithRegistry(num, phone.FormatRFC3966, a.PhoneRegistry),
			"masked":        phone.Mask(num),
		}, nil
	})

	app.RegisterOperation("phone.verify.start", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		raw, _ := input["phone"].(string)
		region, _ := input["region"].(string)
		channelStr, _ := input["channel"].(string)
		purpose, _ := input["purpose"].(string)
		clientIP, _ := input["client_ip"].(string)
		consent, _ := input["consent_granted"].(bool)
		return a.StartPhoneVerification(ctx, phone.StartVerificationRequest{
			RawPhone:       raw,
			DefaultRegion:  region,
			Channel:        phone.VerificationChannel(channelStr),
			ClientIP:       clientIP,
			Purpose:        purpose,
			ConsentGranted: consent,
		})
	})

	app.RegisterOperation("phone.verify.check", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		challengeID, _ := input["challenge_id"].(string)
		raw, _ := input["phone"].(string)
		region, _ := input["region"].(string)
		code, _ := input["code"].(string)
		att, _, err := a.CheckPhoneVerification(ctx, phone.CheckVerificationRequest{
			ChallengeID:   challengeID,
			RawPhone:      raw,
			DefaultRegion: region,
			Code:          code,
		})
		return att, err
	})

	return nil
}

// ParsePhone parses and validates rawInput using the MVC application's configured PhoneRegistry.
func (app *App) ParsePhone(rawInput, defaultRegion string) (phone.PhoneNumber, error) {
	if strings.TrimSpace(defaultRegion) == "" {
		defaultRegion = app.Config.String("PHONE_DEFAULT_REGION", "")
	}
	return phone.ParseWithOptions(rawInput, phone.ParseOptions{
		DefaultRegion: defaultRegion,
		Registry:      app.PhoneRegistry,
	})
}

// ValidatePhone performs multi-tier phone number validation using the MVC application's PhoneRegistry.
func (app *App) ValidatePhone(rawInput, defaultRegion string) phone.ValidationResult {
	if strings.TrimSpace(defaultRegion) == "" {
		defaultRegion = app.Config.String("PHONE_DEFAULT_REGION", "")
	}
	return phone.ValidateWithOptions(rawInput, phone.ParseOptions{
		DefaultRegion: defaultRegion,
		Registry:      app.PhoneRegistry,
	})
}

// SendSMS parses the destination phone number, dispatches an SMS through app.PhoneProvider,
// increments metrics, and publishes a "phone.sms.sent" event with a privacy-masked destination.
func (app *App) SendSMS(ctx context.Context, toRaw, defaultRegion, body string, consentGranted bool) (phone.SMSReceipt, error) {
	num, err := app.ParsePhone(toRaw, defaultRegion)
	if err != nil {
		return phone.SMSReceipt{}, err
	}
	receipt, err := app.PhoneProvider.SendSMS(ctx, phone.SMSMessage{
		To:             num,
		From:           app.Config.String("APP_NAME", "RawGo"),
		Body:           body,
		ConsentGranted: consentGranted,
	})
	if err != nil {
		app.Metrics.Counter("rawgo_phone_sms_failed_total").Inc()
		return phone.SMSReceipt{}, err
	}
	app.Metrics.Counter("rawgo_phone_sms_sent_total").Inc()
	meta := map[string]any{
		"message_id": receipt.MessageID,
		"to_masked":  phone.Mask(num),
		"region":     num.RegionISO2,
		"segments":   receipt.Segments,
		"encoding":   receipt.Encoding,
	}
	_ = app.Events.Publish(ctx, event.Event{
		Name:     "phone.sms.sent",
		Source:   "phone",
		Payload:  meta,
		Metadata: meta,
	})
	return receipt, nil
}

// StartPhoneVerification initiates an OTP phone ownership challenge, records metrics, and emits a privacy-redacted event.
func (app *App) StartPhoneVerification(ctx context.Context, req phone.StartVerificationRequest) (phone.VerificationChallenge, error) {
	if strings.TrimSpace(req.DefaultRegion) == "" {
		req.DefaultRegion = app.Config.String("PHONE_DEFAULT_REGION", "US")
	}
	ch, err := app.PhoneVerifier.StartVerification(ctx, req)
	if err != nil {
		app.Metrics.Counter("rawgo_phone_verification_errors_total").Inc()
		return phone.VerificationChallenge{}, err
	}
	app.Metrics.Counter("rawgo_phone_verification_started_total").Inc()
	meta := map[string]any{
		"challenge_id":       ch.ChallengeID,
		"masked_destination": ch.MaskedDestination,
		"region_iso2":        ch.Phone.RegionISO2,
		"channel":            string(ch.Channel),
		"purpose":            ch.Purpose,
	}
	_ = app.Events.Publish(ctx, event.Event{
		Name:     "phone.verification.started",
		Source:   "phone",
		Payload:  meta,
		Metadata: meta,
	})
	return ch, nil
}

// CheckPhoneVerification validates an OTP code against an active challenge, records metrics, and emits a verification event.
func (app *App) CheckPhoneVerification(ctx context.Context, req phone.CheckVerificationRequest) (phone.OwnershipAttestation, phone.ValidationResult, error) {
	if strings.TrimSpace(req.DefaultRegion) == "" {
		req.DefaultRegion = app.Config.String("PHONE_DEFAULT_REGION", "US")
	}
	att, valRes, err := app.PhoneVerifier.CheckVerification(req)
	if err != nil {
		app.Metrics.Counter("rawgo_phone_verification_failed_total").Inc()
		return phone.OwnershipAttestation{}, phone.ValidationResult{}, err
	}
	app.Metrics.Counter("rawgo_phone_verification_verified_total").Inc()
	meta := map[string]any{
		"challenge_id": att.ChallengeID,
		"masked_e164":  phone.Mask(valRes.Number),
		"region_iso2":  att.RegionISO2,
		"channel":      string(att.Channel),
		"purpose":      att.Purpose,
	}
	_ = app.Events.Publish(ctx, event.Event{
		Name:     "phone.verification.verified",
		Source:   "phone",
		Payload:  meta,
		Metadata: meta,
	})
	return att, valRes, nil
}

// RenderPhoneInput renders a progressive-enhancement HTML phone input control bound to app.PhoneRegistry.
func (app *App) RenderPhoneInput(cfg phone.PhoneInputConfig) template.HTML {
	if cfg.Registry == nil {
		cfg.Registry = app.PhoneRegistry
	}
	if cfg.DefaultRegion == "" {
		cfg.DefaultRegion = app.Config.String("PHONE_DEFAULT_REGION", "US")
	}
	return template.HTML(phone.RenderPhoneInputHTML(cfg))
}
