module rawgo.local/examples/sovereign-cyk-pcfg

go 1.27

require (
	rawgo.local/primitives/cyk v0.0.0
	rawgo.local/primitives/earley v0.0.0
	rawgo.local/primitives/html v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/ukkonen v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/cyk => ../../primitives/cyk
	rawgo.local/primitives/earley => ../../primitives/earley
	rawgo.local/primitives/html => ../../primitives/html
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/ukkonen => ../../primitives/ukkonen
	rawgo.local/primitives/view => ../../primitives/view
)
