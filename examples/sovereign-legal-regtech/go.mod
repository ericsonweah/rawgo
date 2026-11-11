module rawgo.local/examples/sovereign-legal-regtech

go 1.27

require (
	rawgo.local/primitives/fhe v0.1.0
	rawgo.local/primitives/journal v0.1.0
	rawgo.local/primitives/pdf v0.1.0
	rawgo.local/primitives/policy v0.1.0
	rawgo.local/primitives/privacy v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/vault v0.1.0
	rawgo.local/primitives/view v0.1.0
	rawgo.local/primitives/zkp v0.1.0
)

replace (
	rawgo.local/primitives/fhe => ../../primitives/fhe
	rawgo.local/primitives/journal => ../../primitives/journal
	rawgo.local/primitives/pdf => ../../primitives/pdf
	rawgo.local/primitives/policy => ../../primitives/policy
	rawgo.local/primitives/privacy => ../../primitives/privacy
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/vault => ../../primitives/vault
	rawgo.local/primitives/view => ../../primitives/view
	rawgo.local/primitives/zkp => ../../primitives/zkp
)
