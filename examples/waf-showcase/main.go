package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/waf"
)

func RunShowcase() (string, error) {
	shield := waf.NewShield(waf.ShieldOptions{})
	shield.RegisterBPFProgram(waf.BPFProgram{
		Name: "block-env-leak",
		Instructions: []waf.BPFInstruction{
			{Op: waf.OpLoadField, Operand: "path"},
			{Op: waf.OpJumpContains, Operand: "/.env", JumpTrue: 0, JumpFalse: 1},
			{Op: waf.OpRetVerdict, Operand: "BLOCK", IntVal: 100, RuleID: "BPF-ENV-FILE"},
		},
	})

	sqli := shield.Inspect(waf.RequestPacket{
		ClientIP: "198.51.100.9",
		Method:   "GET",
		Path:     "/users",
		RawQuery: "id=1'+UNION+SELECT+1,2--",
	}, nil)
	bpf := shield.Inspect(waf.RequestPacket{
		ClientIP: "198.51.100.10",
		Method:   "GET",
		Path:     "/.env",
	}, nil)
	return fmt.Sprintf("sqli=%s bpf=%s events=%d", sqli.Verdict, bpf.Verdict, len(shield.RecentAttackEvents())), nil
}

func main() {
	out, err := RunShowcase()
	if err != nil {
		panic(err)
	}
	fmt.Println(out)
}
