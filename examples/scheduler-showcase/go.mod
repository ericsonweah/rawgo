module github.com/ericsonweah/rawgo/examples/scheduler-showcase

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/queue v0.3.0
	github.com/ericsonweah/rawgo/primitives/scheduler v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/queue => ../../primitives/queue
	github.com/ericsonweah/rawgo/primitives/scheduler => ../../primitives/scheduler
)
