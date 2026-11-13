module github.com/ericsonweah/rawgo/examples/sovereign-pdr-ic3

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/bdd v0.1.0
	github.com/ericsonweah/rawgo/primitives/buchi v0.1.0
	github.com/ericsonweah/rawgo/primitives/cdcl v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.10.0
	github.com/ericsonweah/rawgo/primitives/pdr v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.2.0
	github.com/ericsonweah/rawgo/primitives/view v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/bdd => ../../primitives/bdd
	github.com/ericsonweah/rawgo/primitives/buchi => ../../primitives/buchi
	github.com/ericsonweah/rawgo/primitives/cdcl => ../../primitives/cdcl
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/pdr => ../../primitives/pdr
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
