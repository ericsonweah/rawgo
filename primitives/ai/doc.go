// Package ai provides RawGo's standalone, 100% zero-third-party-dependency multi-provider
// AI and LLM interactions primitive. It unifies synchronous generation, incremental SSE
// streaming, reflection-driven structured JSON Schema outputs, bounded multi-turn tool
// execution, multi-target failover routing (with circuit breakers, complexity tiering &
// microdollar CostLedger), singleflight exact + cosine-semantic response caching,
// reversible PII vaulting & prompt-injection/SSRF guardrails, concurrent evaluation
// suites (EvalCase / Grader / RunEvalSuite), embeddings, token/request budget governance,
// uncertain-outcome classification, and secret redaction across Gemini Interactions
// (v1beta/interactions, defaulting to gemini-3.8-flash), OpenAI Responses (/v1/responses),
// Anthropic Messages (/v1/messages), and deterministic local/mock protocol providers.
package ai
