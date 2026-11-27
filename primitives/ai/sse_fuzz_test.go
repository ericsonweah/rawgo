package ai

import (
	"bytes"
	"io"
	"testing"
)

func FuzzSSEDecoder(f *testing.F) {
	f.Add([]byte("event: interaction.created\ndata: {\"type\":\"interaction.created\",\"interaction\":{\"id\":\"int_1\",\"model\":\"gemini-3.8-flash\"}}\n\nevent: step.delta\ndata: {\"type\":\"step.delta\",\"delta\":{\"type\":\"text\",\"text\":\"hi\"}}\n\ndata: [DONE]\n\n"))
	f.Add([]byte(": heartbeat\nevent: step.delta\ndata: line1\ndata: line2\nid: 42\n\n"))
	f.Add([]byte("data: partial-without-newline"))

	f.Fuzz(func(t *testing.T, raw []byte) {
		gs := &geminiSSEStream{
			body:  io.NopCloser(bytes.NewReader(raw)),
			dec:   newSSEDecoder(bytes.NewReader(raw)),
			model: DefaultGeminiModel,
		}
		defer gs.Close()
		for range 128 {
			if _, err := gs.Next(); err != nil {
				break
			}
		}
	})
}
