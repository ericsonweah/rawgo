module github.com/ericsonweah/rawgo/examples/sovereign-cyk-pcfg

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/cyk v0.0.0
	github.com/ericsonweah/rawgo/primitives/earley v0.0.0
	github.com/ericsonweah/rawgo/primitives/html v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/ukkonen v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/cyk => ../../primitives/cyk
	github.com/ericsonweah/rawgo/primitives/earley => ../../primitives/earley
	github.com/ericsonweah/rawgo/primitives/html => ../../primitives/html
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/ukkonen => ../../primitives/ukkonen
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
