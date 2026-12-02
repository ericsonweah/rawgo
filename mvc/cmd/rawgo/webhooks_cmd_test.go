package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"testing"
)

func TestWebhooksCLI(t *testing.T) {
	var outBuf, errBuf bytes.Buffer
	if code := Run([]string{"webhooks", "--self-test", "--json"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("rawgo webhooks --self-test --json failed (%d): %s", code, errBuf.String())
	}
	var report map[string]any
	if err := json.Unmarshal(outBuf.Bytes(), &report); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, outBuf.String())
	}
	if report["ok"] != true || report["tus_1_0_0_verified"] != true {
		t.Fatalf("unexpected report: %+v", report)
	}

	sec := "whsec_" + base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	outBuf.Reset()
	errBuf.Reset()
	if code := Run([]string{"webhooks", "sign", "--secret", sec, "--id", "msg_cli_7", "--payload", `{"event":"ping"}`, "--json"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("webhooks sign failed (%d): %s", code, errBuf.String())
	}
	var hdrs map[string]string
	if err := json.Unmarshal(outBuf.Bytes(), &hdrs); err != nil {
		t.Fatal(err)
	}

	outBuf.Reset()
	errBuf.Reset()
	if code := Run([]string{
		"webhooks", "verify",
		"--secret", sec,
		"--id", hdrs["webhook-id"],
		"--timestamp", hdrs["webhook-timestamp"],
		"--signature", hdrs["webhook-signature"],
		"--payload", `{"event":"ping"}`,
	}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("webhooks verify failed (%d): %s", code, errBuf.String())
	}
}
