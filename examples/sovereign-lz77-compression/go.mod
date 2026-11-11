module rawgo.local/examples/sovereign-lz77-compression

go 1.27.3

require (
	rawgo.local/primitives/bwt v0.0.0
	rawgo.local/primitives/entropy v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/lz77 v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/ukkonen v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/bwt => ../../primitives/bwt
	rawgo.local/primitives/entropy => ../../primitives/entropy
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/lz77 => ../../primitives/lz77
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/ukkonen => ../../primitives/ukkonen
	rawgo.local/primitives/view => ../../primitives/view
)
