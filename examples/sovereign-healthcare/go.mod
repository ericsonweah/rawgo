module github.com/ericsonweah/rawgo/examples/sovereign-healthcare

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/auth v0.15.0
	github.com/ericsonweah/rawgo/primitives/compliance v0.2.0
	github.com/ericsonweah/rawgo/primitives/fhe v0.2.0
	github.com/ericsonweah/rawgo/primitives/fmindex v0.2.0
	github.com/ericsonweah/rawgo/primitives/geodb v0.1.0
	github.com/ericsonweah/rawgo/primitives/iam v0.2.0
	github.com/ericsonweah/rawgo/primitives/nexosjs v0.2.0
	github.com/ericsonweah/rawgo/primitives/privacy v0.2.0
	github.com/ericsonweah/rawgo/primitives/roaring v0.2.0
	github.com/ericsonweah/rawgo/primitives/tensor v0.3.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/auth => ../../primitives/auth
	github.com/ericsonweah/rawgo/primitives/compliance => ../../primitives/compliance
	github.com/ericsonweah/rawgo/primitives/fhe => ../../primitives/fhe
	github.com/ericsonweah/rawgo/primitives/fmindex => ../../primitives/fmindex
	github.com/ericsonweah/rawgo/primitives/geodb => ../../primitives/geodb
	github.com/ericsonweah/rawgo/primitives/iam => ../../primitives/iam
	github.com/ericsonweah/rawgo/primitives/nexosjs => ../../primitives/nexosjs
	github.com/ericsonweah/rawgo/primitives/privacy => ../../primitives/privacy
	github.com/ericsonweah/rawgo/primitives/roaring => ../../primitives/roaring
	github.com/ericsonweah/rawgo/primitives/tensor => ../../primitives/tensor
)
