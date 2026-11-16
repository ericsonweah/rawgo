module github.com/ericsonweah/rawgo/examples/sovereign-lr1-compiler

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/analyzer v0.1.0
	github.com/ericsonweah/rawgo/primitives/cdcl v0.2.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/lr1 v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/ukkonen v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/analyzer => ../../primitives/analyzer
	github.com/ericsonweah/rawgo/primitives/cdcl => ../../primitives/cdcl
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/lr1 => ../../primitives/lr1
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/ukkonen => ../../primitives/ukkonen
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
