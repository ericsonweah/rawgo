module rawgo.local/examples/sovereign-subsea-backbone

go 1.27

require (
	rawgo.local/primitives/evt v0.1.0
	rawgo.local/primitives/graph v0.1.0
	rawgo.local/primitives/matroid v0.1.0
	rawgo.local/primitives/router v0.1.0
	rawgo.local/primitives/timedauto v0.1.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/evt => ../../primitives/evt
	rawgo.local/primitives/graph => ../../primitives/graph
	rawgo.local/primitives/matroid => ../../primitives/matroid
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/timedauto => ../../primitives/timedauto
	rawgo.local/primitives/view => ../../primitives/view
)
