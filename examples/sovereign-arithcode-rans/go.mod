module rawgo.local/examples/sovereign-arithcode-rans

go 1.27.3

require (
	rawgo.local/primitives/arithcode v0.0.0
	rawgo.local/primitives/bwt v0.0.0
	rawgo.local/primitives/entropy v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/lz77 v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/arithcode => ../../primitives/arithcode
	rawgo.local/primitives/bwt => ../../primitives/bwt
	rawgo.local/primitives/entropy => ../../primitives/entropy
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/lz77 => ../../primitives/lz77
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
