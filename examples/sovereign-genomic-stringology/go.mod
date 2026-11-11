module rawgo.local/examples/sovereign-genomic-stringology

go 1.27

require (
	rawgo.local/primitives/fca v0.1.0
	rawgo.local/primitives/router v0.1.0
	rawgo.local/primitives/search v0.1.0
	rawgo.local/primitives/shapley v0.1.0
	rawgo.local/primitives/ukkonen v0.1.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/fca => ../../primitives/fca
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/search => ../../primitives/search
	rawgo.local/primitives/shapley => ../../primitives/shapley
	rawgo.local/primitives/ukkonen => ../../primitives/ukkonen
	rawgo.local/primitives/view => ../../primitives/view
)
