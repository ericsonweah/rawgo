module github.com/ericsonweah/rawgo/examples/sovereign-pdhg-primaldual

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/admm v0.1.0
	github.com/ericsonweah/rawgo/primitives/fista v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/opt v0.1.0
	github.com/ericsonweah/rawgo/primitives/pdhg v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/sdp v0.2.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/admm => ../../primitives/admm
	github.com/ericsonweah/rawgo/primitives/fista => ../../primitives/fista
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/opt => ../../primitives/opt
	github.com/ericsonweah/rawgo/primitives/pdhg => ../../primitives/pdhg
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/sdp => ../../primitives/sdp
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
