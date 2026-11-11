module rawgo.local/examples/sovereign-healthcare

go 1.27

require (
	rawgo.local/primitives/auth v0.1.0
	rawgo.local/primitives/compliance v0.1.0
	rawgo.local/primitives/fhe v0.1.0
	rawgo.local/primitives/fmindex v0.1.0
	rawgo.local/primitives/geodb v0.1.0
	rawgo.local/primitives/iam v0.1.0
	rawgo.local/primitives/nexosjs v0.2.0
	rawgo.local/primitives/privacy v0.1.0
	rawgo.local/primitives/roaring v0.1.0
	rawgo.local/primitives/tensor v0.1.0
)

replace (
	rawgo.local/primitives/auth => ../../primitives/auth
	rawgo.local/primitives/compliance => ../../primitives/compliance
	rawgo.local/primitives/fhe => ../../primitives/fhe
	rawgo.local/primitives/fmindex => ../../primitives/fmindex
	rawgo.local/primitives/geodb => ../../primitives/geodb
	rawgo.local/primitives/iam => ../../primitives/iam
	rawgo.local/primitives/nexosjs => ../../primitives/nexosjs
	rawgo.local/primitives/privacy => ../../primitives/privacy
	rawgo.local/primitives/roaring => ../../primitives/roaring
	rawgo.local/primitives/tensor => ../../primitives/tensor
)
