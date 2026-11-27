module github.com/ericsonweah/rawgo/examples/sovereign-pegger-packrat

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/analyzer v0.1.0
	github.com/ericsonweah/rawgo/primitives/earley v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/pegger v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/ukkonen v0.2.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/analyzer => ../../primitives/analyzer
	github.com/ericsonweah/rawgo/primitives/earley => ../../primitives/earley
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/pegger => ../../primitives/pegger
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/ukkonen => ../../primitives/ukkonen
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
