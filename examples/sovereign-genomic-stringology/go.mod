module github.com/ericsonweah/rawgo/examples/sovereign-genomic-stringology

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/fca v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/search v0.1.0
	github.com/ericsonweah/rawgo/primitives/shapley v0.1.0
	github.com/ericsonweah/rawgo/primitives/ukkonen v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/fca => ../../primitives/fca
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/search => ../../primitives/search
	github.com/ericsonweah/rawgo/primitives/shapley => ../../primitives/shapley
	github.com/ericsonweah/rawgo/primitives/ukkonen => ../../primitives/ukkonen
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
