module rawgo.local/examples/rawx-ops

go 1.27

require (
	rawgo.local/primitives/access v0.2.0
	rawgo.local/primitives/concurrency v0.1.0
	rawgo.local/primitives/console v0.1.0
	rawgo.local/primitives/journal v0.1.0
	rawgo.local/primitives/observe v0.1.0
	rawgo.local/primitives/pm v0.1.0
	rawgo.local/primitives/queue v0.2.0
	rawgo.local/primitives/store v0.1.0
	rawgo.local/primitives/vault v0.1.0
)

replace (
	rawgo.local/primitives/access => ../../primitives/access
	rawgo.local/primitives/concurrency => ../../primitives/concurrency
	rawgo.local/primitives/console => ../../primitives/console
	rawgo.local/primitives/journal => ../../primitives/journal
	rawgo.local/primitives/observe => ../../primitives/observe
	rawgo.local/primitives/pm => ../../primitives/pm
	rawgo.local/primitives/queue => ../../primitives/queue
	rawgo.local/primitives/store => ../../primitives/store
	rawgo.local/primitives/vault => ../../primitives/vault
)
