package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/deploy"
)

func TestDeployInspectCLI(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run([]string{"deploy-inspect", "--self-test", "--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("deploy-inspect --self-test failed code=%d stderr=%s", code, stderr.String())
	}
	var rep deploy.DeploySelfTestReport
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil || !rep.OK || !rep.PathEscapeBlocked || !rep.SymlinkBlocked || !rep.CanaryRolledBack {
		t.Fatalf("unexpected deploy-inspect self-test report: %+v err=%v", rep, err)
	}

	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"deploy-inspect", "--canary-sim", "promote", "--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("deploy-inspect --canary-sim promote failed code=%d stderr=%s", code, stderr.String())
	}
	var sim deploy.CanarySimReport
	if err := json.Unmarshal(stdout.Bytes(), &sim); err != nil || sim.FinalState != deploy.CanarySplitStatePromoted || sim.FinalCanaryBps != 10000 {
		t.Fatalf("unexpected deploy-inspect canary-sim promote report: %+v err=%v", sim, err)
	}
}
