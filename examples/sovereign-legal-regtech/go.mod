module github.com/ericsonweah/rawgo/examples/sovereign-legal-regtech

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/fhe v0.1.0
	github.com/ericsonweah/rawgo/primitives/journal v0.1.0
	github.com/ericsonweah/rawgo/primitives/pdf v0.1.0
	github.com/ericsonweah/rawgo/primitives/policy v0.1.0
	github.com/ericsonweah/rawgo/primitives/privacy v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.2.0
	github.com/ericsonweah/rawgo/primitives/vault v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.1.0
	github.com/ericsonweah/rawgo/primitives/zkp v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/fhe => ../../primitives/fhe
	github.com/ericsonweah/rawgo/primitives/journal => ../../primitives/journal
	github.com/ericsonweah/rawgo/primitives/pdf => ../../primitives/pdf
	github.com/ericsonweah/rawgo/primitives/policy => ../../primitives/policy
	github.com/ericsonweah/rawgo/primitives/privacy => ../../primitives/privacy
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/vault => ../../primitives/vault
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
	github.com/ericsonweah/rawgo/primitives/zkp => ../../primitives/zkp
)
