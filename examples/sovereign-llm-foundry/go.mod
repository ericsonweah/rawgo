module github.com/ericsonweah/rawgo/examples/sovereign-llm-foundry

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/infogeo v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/search v0.2.0
	github.com/ericsonweah/rawgo/primitives/succinct v0.2.0
	github.com/ericsonweah/rawgo/primitives/tensor v0.3.0
	github.com/ericsonweah/rawgo/primitives/vector v0.2.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/infogeo => ../../primitives/infogeo
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/search => ../../primitives/search
	github.com/ericsonweah/rawgo/primitives/succinct => ../../primitives/succinct
	github.com/ericsonweah/rawgo/primitives/tensor => ../../primitives/tensor
	github.com/ericsonweah/rawgo/primitives/vector => ../../primitives/vector
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
