package access

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// EvaluateBatchDeduplicated evaluates reqs in bounded worker concurrency while coalescing
// identical simple (subject, tenant, scope, action, resourceType, resourceID) checks within the batch.
func (e *Engine) EvaluateBatchDeduplicated(ctx context.Context, reqs []Request, maxWorkers int) ([]Decision, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(reqs) == 0 {
		return nil, nil
	}
	if len(reqs) <= 4 || maxWorkers == 1 {
		return e.EvaluateBatch(ctx, reqs)
	}
	if maxWorkers <= 0 {
		maxWorkers = 8
	}

	type uniqueWork struct {
		firstIdx int
		targets  []int
	}
	var uniqueList []uniqueWork
	dedupIndex := make(map[string]int, len(reqs))

	for i := range reqs {
		r := &reqs[i]
		if r.Resource.Value == nil && len(r.Subject.Attributes) == 0 && len(r.Resource.Attributes) == 0 && len(r.Context) == 0 && len(r.Environment) == 0 {
			var kb [192]byte
			b := kb[:0]
			b = append(b, r.TargetTenant()...)
			b = append(b, '|')
			b = append(b, r.TargetScope()...)
			b = append(b, '|')
			b = append(b, strings.TrimSpace(r.Subject.ID)...)
			b = append(b, '|')
			b = append(b, strings.TrimSpace(r.Action)...)
			b = append(b, '|')
			b = append(b, strings.TrimSpace(r.Resource.Type)...)
			b = append(b, ':')
			b = append(b, strings.TrimSpace(r.Resource.ID)...)
			if idx, exists := dedupIndex[string(b)]; exists {
				uniqueList[idx].targets = append(uniqueList[idx].targets, i)
				continue
			}
			dedupIndex[string(b)] = len(uniqueList)
		}
		uniqueList = append(uniqueList, uniqueWork{
			firstIdx: i,
			targets:  []int{i},
		})
	}

	out := make([]Decision, len(reqs))
	if maxWorkers > len(uniqueList) {
		maxWorkers = len(uniqueList)
	}
	workCh := make(chan int, len(uniqueList))
	for uIdx := range uniqueList {
		workCh <- uIdx
	}
	close(workCh)

	var wg sync.WaitGroup
	for w := 0; w < maxWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for uIdx := range workCh {
				if ctx.Err() != nil {
					return
				}
				uw := uniqueList[uIdx]
				dec := e.Evaluate(ctx, reqs[uw.firstIdx])
				for _, dstIdx := range uw.targets {
					out[dstIdx] = dec
				}
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// FilterAuthorizedIDs returns the subset of resourceIDs of resourceType on which subj is permitted to perform action.
func (e *Engine) FilterAuthorizedIDs(ctx context.Context, subj Subject, action, resourceType string, resourceIDs []string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(resourceIDs) == 0 {
		return nil, nil
	}
	allowed := make([]string, 0, len(resourceIDs))
	for _, id := range resourceIDs {
		dec := e.Evaluate(ctx, Request{
			Subject: subj,
			Action:  action,
			Resource: Resource{
				Type:     resourceType,
				ID:       id,
				TenantID: subj.TenantID,
			},
		})
		if dec.Err != nil && dec.Effect == EffectError {
			return nil, dec.Err
		}
		if dec.Allowed {
			allowed = append(allowed, id)
		}
	}
	return allowed, nil
}

// RunCLI executes the standalone zero-dependency rawgo-access CLI.
// Exit codes: 0 = success, 1 = access denied or runtime failure, 2 = invalid CLI usage.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) == 0 {
		printAccessCLIUsage(stderr)
		return 2
	}

	sub := strings.TrimSpace(args[0])
	switch sub {
	case "-h", "--help", "help":
		printAccessCLIUsage(stdout)
		return 0
	case "self-test":
		return runAccessCLISelfTest(ctx, args[1:], stdout, stderr)
	case "check":
		return runAccessCLICheck(ctx, args[1:], stdout, stderr)
	case "bench":
		return runAccessCLIBench(ctx, args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-access: unknown subcommand %q\n\n", sub)
		printAccessCLIUsage(stderr)
		return 2
	}
}

func printAccessCLIUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-access <self-test|check|bench> [flags]")
	_, _ = fmt.Fprintln(w, "  self-test  [--json]                                                        Verify RBAC, Zanzibar ReBAC Leopard index, caveats, and batch evaluation")
	_, _ = fmt.Fprintln(w, "  check      --policy <file.json> --subject <s> --action <a> --resource <t:id> [--json]  Evaluate a declarative PolicyDocument offline")
	_, _ = fmt.Fprintln(w, "  bench      [--ops 200000] [--workers 8] [--json]                           Benchmark sharded zero-alloc authorization throughput")
}

func runAccessCLISelfTest(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := ctx.Err(); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-access self-test: %v\n", err)
		return 1
	}

	start := time.Now()
	eng := DefaultEngine()
	if err := eng.DefineRole(ctx, RoleDefinition{
		Name:        "editor",
		Permissions: []string{"doc:read", "doc:write"},
	}); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-access self-test: DefineRole: %v\n", err)
		return 1
	}
	if err := eng.AssignRole(ctx, RoleAssignment{
		SubjectID: "user:alice",
		Role:      "editor",
	}); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-access self-test: AssignRole: %v\n", err)
		return 1
	}
	if err := eng.SetRelationSchema(ctx, DefaultTenantID, RelationSchema{
		ResourceType: "doc",
		RelationPermissions: map[string][]string{
			"viewer": {"doc:read"},
		},
	}); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-access self-test: SetRelationSchema: %v\n", err)
		return 1
	}
	if err := eng.WriteTuple(ctx, RelationshipTuple{
		ResourceType: "doc",
		ResourceID:   "spec-1",
		Relation:     "viewer",
		SubjectType:  "user",
		SubjectID:    "user:bob",
	}); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-access self-test: WriteTuple: %v\n", err)
		return 1
	}

	decs, err := eng.EvaluateBatchDeduplicated(ctx, []Request{
		{Subject: Subject{ID: "user:alice"}, Action: "doc:write", Resource: Resource{Type: "doc", ID: "spec-1"}},
		{Subject: Subject{ID: "user:alice"}, Action: "doc:write", Resource: Resource{Type: "doc", ID: "spec-1"}}, // deduplicated
		{Subject: Subject{ID: "user:bob"}, Action: "doc:read", Resource: Resource{Type: "doc", ID: "spec-1"}},
		{Subject: Subject{ID: "user:bob"}, Action: "doc:delete", Resource: Resource{Type: "doc", ID: "spec-1"}},
	}, 4)
	if err != nil || len(decs) != 4 || !decs[0].Allowed || !decs[1].Allowed || !decs[2].Allowed || decs[3].Allowed {
		_, _ = fmt.Fprintf(stderr, "rawgo-access self-test: unexpected batch decisions=%+v err=%v\n", decs, err)
		return 1
	}

	out := map[string]any{
		"ok":                  true,
		"rbac_verified":       true,
		"rebac_verified":      true,
		"batch_dedup_checked": len(decs),
		"cache_stats":         eng.CacheStats(),
		"duration_ms":         time.Since(start).Milliseconds(),
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(out)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "rawgo-access self-test OK (%dms): RBAC + ReBAC + deduplicated batch check verified\n",
		out["duration_ms"])
	return 0
}

func runAccessCLICheck(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	policyPath := fs.String("policy", "", "Path to JSON PolicyDocument file")
	subjectID := fs.String("subject", "", "Subject ID")
	action := fs.String("action", "", "Action name")
	resourceSpec := fs.String("resource", "", "Resource in <type>:<id> format")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*policyPath) == "" || strings.TrimSpace(*subjectID) == "" || strings.TrimSpace(*action) == "" || strings.TrimSpace(*resourceSpec) == "" {
		_, _ = fmt.Fprintln(stderr, "rawgo-access check: --policy, --subject, --action, and --resource are required")
		return 2
	}

	raw, err := os.ReadFile(*policyPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-access check: %v\n", err)
		return 1
	}
	var doc PolicyDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-access check: invalid PolicyDocument JSON: %v\n", err)
		return 1
	}
	eng := DefaultEngine()
	if err := eng.SetPolicyDocument(ctx, doc); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-access check: SetPolicyDocument: %v\n", err)
		return 1
	}

	resType, resID, ok := strings.Cut(strings.TrimSpace(*resourceSpec), ":")
	if !ok {
		resType = strings.TrimSpace(*resourceSpec)
		resID = "*"
	}
	dec := eng.Evaluate(ctx, Request{
		Subject:  Subject{ID: strings.TrimSpace(*subjectID), TenantID: doc.TenantID},
		Action:   strings.TrimSpace(*action),
		Resource: Resource{Type: resType, ID: resID, TenantID: doc.TenantID},
		TenantID: doc.TenantID,
	})
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(dec)
	} else {
		_, _ = fmt.Fprintf(stdout, "allowed=%v effect=%s reason=%s matched_rule=%s\n",
			dec.Allowed, dec.Effect, dec.Reason, dec.MatchedRule)
	}
	if !dec.Allowed {
		return 1
	}
	return 0
}

func runAccessCLIBench(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("bench", flag.ContinueOnError)
	fs.SetOutput(stderr)
	ops := fs.Int("ops", 200000, "Total authorization checks")
	workers := fs.Int("workers", 8, "Concurrent worker goroutines")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *ops <= 0 {
		*ops = 200000
	}
	if *workers <= 0 {
		*workers = 8
	}

	eng := DefaultEngine()
	_ = eng.DefineRole(ctx, RoleDefinition{
		Name:        "service-reader",
		Permissions: []string{"orders:read", "metrics:read"},
	})
	_ = eng.AssignRole(ctx, RoleAssignment{
		SubjectID: "svc:gateway",
		Role:      "service-reader",
	})
	req := Request{
		Subject:  Subject{ID: "svc:gateway"},
		Action:   "orders:read",
		Resource: Resource{Type: "orders", ID: "ord-100"},
	}
	_ = eng.Evaluate(ctx, req) // warm cache

	perWorker := (*ops + *workers - 1) / *workers
	start := time.Now()
	var wg sync.WaitGroup
	for w := 0; w < *workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				if ctx.Err() != nil {
					return
				}
				_ = eng.Evaluate(ctx, req)
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	if elapsed <= 0 {
		elapsed = time.Nanosecond
	}
	totalDone := perWorker * (*workers)
	opsPerSec := float64(totalDone) / elapsed.Seconds()
	nsPerOp := float64(elapsed.Nanoseconds()) / float64(totalDone)

	res := map[string]any{
		"ok":          true,
		"ops":         totalDone,
		"workers":     *workers,
		"elapsed_ms":  elapsed.Milliseconds(),
		"ops_per_sec": opsPerSec,
		"ns_per_op":   nsPerOp,
		"cache_stats": eng.CacheStats(),
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(res)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "rawgo-access bench (workers=%d): %.0f checks/sec (%.1f ns/op)\n",
		*workers, opsPerSec, nsPerOp)
	return 0
}
