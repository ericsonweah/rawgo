module rawgo.local/examples/sovereign-llm-foundry

go 1.27

require (
	rawgo.local/primitives/infogeo v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/search v0.0.0
	rawgo.local/primitives/succinct v0.0.0
	rawgo.local/primitives/tensor v0.0.0
	rawgo.local/primitives/vector v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/infogeo => ../../primitives/infogeo
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/search => ../../primitives/search
	rawgo.local/primitives/succinct => ../../primitives/succinct
	rawgo.local/primitives/tensor => ../../primitives/tensor
	rawgo.local/primitives/vector => ../../primitives/vector
	rawgo.local/primitives/view => ../../primitives/view
)
