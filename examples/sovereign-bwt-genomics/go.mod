module github.com/ericsonweah/rawgo/examples/sovereign-bwt-genomics

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/bwt v0.1.0
	github.com/ericsonweah/rawgo/primitives/fmindex v0.2.0
	github.com/ericsonweah/rawgo/primitives/glushkov v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.1
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/ukkonen v0.2.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/bwt => ../../primitives/bwt
	github.com/ericsonweah/rawgo/primitives/fmindex => ../../primitives/fmindex
	github.com/ericsonweah/rawgo/primitives/glushkov => ../../primitives/glushkov
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/ukkonen => ../../primitives/ukkonen
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
