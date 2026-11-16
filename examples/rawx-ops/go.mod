module github.com/ericsonweah/rawgo/examples/rawx-ops

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/access v0.2.0
	github.com/ericsonweah/rawgo/primitives/concurrency v0.1.0
	github.com/ericsonweah/rawgo/primitives/console v0.1.0
	github.com/ericsonweah/rawgo/primitives/journal v0.1.0
	github.com/ericsonweah/rawgo/primitives/observe v0.2.0
	github.com/ericsonweah/rawgo/primitives/pm v0.1.0
	github.com/ericsonweah/rawgo/primitives/queue v0.2.0
	github.com/ericsonweah/rawgo/primitives/store v0.2.0
	github.com/ericsonweah/rawgo/primitives/vault v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/access => ../../primitives/access
	github.com/ericsonweah/rawgo/primitives/concurrency => ../../primitives/concurrency
	github.com/ericsonweah/rawgo/primitives/console => ../../primitives/console
	github.com/ericsonweah/rawgo/primitives/journal => ../../primitives/journal
	github.com/ericsonweah/rawgo/primitives/observe => ../../primitives/observe
	github.com/ericsonweah/rawgo/primitives/pm => ../../primitives/pm
	github.com/ericsonweah/rawgo/primitives/queue => ../../primitives/queue
	github.com/ericsonweah/rawgo/primitives/store => ../../primitives/store
	github.com/ericsonweah/rawgo/primitives/vault => ../../primitives/vault
)
