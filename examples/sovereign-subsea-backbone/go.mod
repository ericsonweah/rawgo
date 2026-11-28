module github.com/ericsonweah/rawgo/examples/sovereign-subsea-backbone

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/evt v0.2.0
	github.com/ericsonweah/rawgo/primitives/graph v0.1.0
	github.com/ericsonweah/rawgo/primitives/matroid v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/timedauto v0.2.1
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/evt => ../../primitives/evt
	github.com/ericsonweah/rawgo/primitives/graph => ../../primitives/graph
	github.com/ericsonweah/rawgo/primitives/matroid => ../../primitives/matroid
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/timedauto => ../../primitives/timedauto
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
