module rawgo.local/examples/sovereign-pdhg-primaldual

go 1.27

require (
	rawgo.local/primitives/admm v0.0.0
	rawgo.local/primitives/fista v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/opt v0.0.0
	rawgo.local/primitives/pdhg v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/sdp v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/admm => ../../primitives/admm
	rawgo.local/primitives/fista => ../../primitives/fista
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/opt => ../../primitives/opt
	rawgo.local/primitives/pdhg => ../../primitives/pdhg
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/sdp => ../../primitives/sdp
	rawgo.local/primitives/view => ../../primitives/view
)
