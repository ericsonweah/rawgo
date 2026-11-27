package mime_test

import (
	"bytes"
	"context"
	"fmt"
	"io"

	"github.com/ericsonweah/rawgo/primitives/mime"
)

func ExampleParseMediaType() {
	mt, err := mime.ParseMediaType(`application/problem+json; charset=UTF-8; profile="https://example.com/probs/out-of-credit"`)
	if err != nil {
		panic(err)
	}
	fmt.Println("Essence:", mt.Essence())
	fmt.Println("Suffix:", mt.Suffix)
	fmt.Println("IsStructured(+json):", mt.IsStructured("+json"))
	fmt.Println("Canonical:", mt.String())
	// Output:
	// Essence: application/problem+json
	// Suffix: json
	// IsStructured(+json): true
	// Canonical: application/problem+json; charset=UTF-8; profile="https://example.com/probs/out-of-credit"
}

func ExampleIdentifyReader() {
	stream := bytes.NewReader([]byte("\x89PNG\r\n\x1a\npayload-bytes"))
	id, replay, err := mime.IdentifyReader(stream, mime.IdentifyOptions{
		DeclaredContentType: "image/png",
		Filename:            "logo.png",
	})
	if err != nil {
		panic(err)
	}
	decision, err := mime.EvaluatePolicy(id, mime.DefaultUploadPolicy("image/png", "image/jpeg"))
	if err != nil {
		panic(err)
	}
	restored, _ := io.ReadAll(replay)
	fmt.Println("Detected:", id.DetectedType.Essence())
	fmt.Println("Status:", id.Status)
	fmt.Println("Allowed:", decision.Allowed)
	fmt.Println("Replayed bytes:", len(restored))
	// Output:
	// Detected: image/png
	// Status: exact_signature
	// Allowed: true
	// Replayed bytes: 21
}

func ExampleNegotiateAccept() {
	res, err := mime.NegotiateAccept(
		"text/html;q=0, application/json;q=0.9, application/problem+json;q=0.95, */*;q=0.8",
		[]mime.Offer{
			{MediaType: "text/html"},
			{MediaType: "application/json"},
			{MediaType: "application/problem+json"},
		},
	)
	if err != nil {
		panic(err)
	}
	fmt.Printf("Selected: %s (q=%.2f)\n", res.SelectedMediaType.Essence(), res.EffectiveQuality)
	// Output:
	// Selected: application/problem+json (q=0.95)
}

func ExampleComposeEnvelopeBody() {
	spec, err := mime.ComposeEnvelopeBody(mime.EnvelopeBody{
		TextBody:       "Plain text summary",
		HTMLBody:       "<p>Rich <strong>HTML</strong> summary</p>",
		BoundaryPrefix: "example",
	})
	if err != nil {
		panic(err)
	}
	var wire bytes.Buffer
	hdr, err := mime.WriteMIMEBody(context.Background(), &wire, spec)
	if err != nil {
		panic(err)
	}
	parsed, err := mime.ReadMIMEBody(context.Background(), &wire, hdr.Get("Content-Type"), hdr.Get("Content-Transfer-Encoding"))
	if err != nil {
		panic(err)
	}
	fmt.Println("Text:", parsed.TextBody)
	fmt.Println("HTML:", parsed.HTMLBody)
	fmt.Println("Alternatives:", len(parsed.Alternatives))
	// Output:
	// Text: Plain text summary
	// HTML: <p>Rich <strong>HTML</strong> summary</p>
	// Alternatives: 2
}
