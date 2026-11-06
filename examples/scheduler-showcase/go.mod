module rawgo.local/examples/scheduler-showcase

go 1.27

require (
	rawgo.local/primitives/queue v0.2.0
	rawgo.local/primitives/scheduler v0.1.0
)

replace (
	rawgo.local/primitives/queue => ../../primitives/queue
	rawgo.local/primitives/scheduler => ../../primitives/scheduler
)
