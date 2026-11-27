package mvc

import (
	"bytes"
	"context"
	"io"
	"net/http"

	rawmime "github.com/ericsonweah/rawgo/primitives/mime"
)

func (a *App) configureMIMEIntegration() {
	// Each MVC App instance receives its own cloned rawgo-mime Registry so application-specific
	// custom extension/type registrations never mutate global process state.
	a.MIMERegistry = rawmime.DefaultRegistry().Clone()

	// Register reusable MVC operations callable identically from HTTP controllers, CLI commands, and background jobs.
	a.RegisterOperation("mime.identify", func(_ context.Context, app *App, input map[string]any) (any, error) {
		var sample []byte
		switch v := input["content"].(type) {
		case []byte:
			sample = v
		case string:
			sample = []byte(v)
		}
		declared, _ := input["declared_type"].(string)
		filename, _ := input["filename"].(string)
		return rawmime.IdentifyBytes(sample, rawmime.IdentifyOptions{
			DeclaredContentType: declared,
			Filename:            filename,
			Registry:            app.MIMERegistry,
		})
	})

	a.RegisterOperation("mime.negotiate", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		acceptHeader, _ := input["accept"].(string)
		var offers []rawmime.Offer
		switch v := input["offers"].(type) {
		case []rawmime.Offer:
			offers = v
		case []string:
			offers = make([]rawmime.Offer, len(v))
			for i, mt := range v {
				offers[i] = rawmime.Offer{MediaType: mt}
			}
		}
		return rawmime.NegotiateAccept(acceptHeader, offers)
	})

	a.RegisterOperation("mime.compose_envelope", func(ctx context.Context, _ *App, input map[string]any) (any, error) {
		textBody, _ := input["text"].(string)
		htmlBody, _ := input["html"].(string)
		prefix, _ := input["boundary_prefix"].(string)
		spec, err := rawmime.ComposeEnvelopeBody(rawmime.EnvelopeBody{
			TextBody:       textBody,
			HTMLBody:       htmlBody,
			BoundaryPrefix: prefix,
		})
		if err != nil {
			return nil, err
		}
		var buf bytes.Buffer
		hdr, err := rawmime.WriteMIMEBody(ctx, &buf, spec)
		if err != nil {
			return nil, err
		}
		return map[string]string{
			"content_type":              hdr.Get("Content-Type"),
			"content_transfer_encoding": hdr.Get("Content-Transfer-Encoding"),
			"body":                      buf.String(),
		}, nil
	})
}

// NegotiateResponse negotiates the best representation from offers for r's Accept header
// using rawgo-mime's NegotiateAccept and sets Content-Type, Vary: Accept, and X-Content-Type-Options: nosniff on w.
func (a *App) NegotiateResponse(w http.ResponseWriter, r *http.Request, offers []rawmime.Offer, disp *rawmime.ContentDisposition) (rawmime.NegotiationResult, error) {
	acceptHeader := ""
	if r != nil {
		acceptHeader = r.Header.Get("Accept")
	}
	res, err := rawmime.NegotiateAccept(acceptHeader, offers)
	if a.Metrics != nil {
		a.Metrics.Counter("rawgo_mime_negotiations_total").Inc()
		if err != nil {
			a.Metrics.Counter("rawgo_mime_negotiation_errors_total").Inc()
		}
	}
	if err != nil {
		return res, err
	}
	if w != nil {
		if wErr := rawmime.WriteNegotiatedHeaders(w, res.Selected.MediaType, disp, true); wErr != nil {
			return res, wErr
		}
	}
	return res, nil
}

// InspectAndAuthorizeUpload performs bounded non-destructive stream peeking via rawgo-mime's IdentifyReader
// and evaluates DefaultUploadPolicy(allowedTypes...) using the App's isolated MIMERegistry.
// It returns the IdentificationResult, PolicyDecision, and a replay io.Reader that yields 100% of the stream.
func (a *App) InspectAndAuthorizeUpload(r io.Reader, filename, declaredType string, allowedTypes ...string) (rawmime.IdentificationResult, rawmime.PolicyDecision, io.Reader, error) {
	id, replay, err := rawmime.IdentifyReader(r, rawmime.IdentifyOptions{
		DeclaredContentType: declaredType,
		Filename:            filename,
		Registry:            a.MIMERegistry,
	})
	if err != nil {
		if a.Metrics != nil {
			a.Metrics.Counter("rawgo_mime_upload_rejections_total").Inc()
		}
		return id, rawmime.PolicyDecision{}, replay, err
	}
	policy := rawmime.DefaultUploadPolicy(allowedTypes...)
	policy.Registry = a.MIMERegistry
	dec, pErr := rawmime.EvaluatePolicy(id, policy)
	if a.Metrics != nil {
		a.Metrics.Counter("rawgo_mime_upload_inspections_total").Inc()
		if pErr != nil {
			a.Metrics.Counter("rawgo_mime_upload_rejections_total").Inc()
		}
	}
	return id, dec, replay, pErr
}
