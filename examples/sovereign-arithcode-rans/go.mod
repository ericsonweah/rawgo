module github.com/ericsonweah/rawgo/examples/sovereign-arithcode-rans

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/arithcode v0.0.0
	github.com/ericsonweah/rawgo/primitives/bwt v0.0.0
	github.com/ericsonweah/rawgo/primitives/entropy v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/lz77 v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/arithcode => ../../primitives/arithcode
	github.com/ericsonweah/rawgo/primitives/bwt => ../../primitives/bwt
	github.com/ericsonweah/rawgo/primitives/entropy => ../../primitives/entropy
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/lz77 => ../../primitives/lz77
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
