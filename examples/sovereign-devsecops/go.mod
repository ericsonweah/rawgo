module github.com/ericsonweah/rawgo/examples/sovereign-devsecops

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/analyzer v0.1.0
	github.com/ericsonweah/rawgo/primitives/bdd v0.1.0
	github.com/ericsonweah/rawgo/primitives/cdc v0.1.0
	github.com/ericsonweah/rawgo/primitives/nexosjs v0.2.0
	github.com/ericsonweah/rawgo/primitives/sbom v0.1.0
	github.com/ericsonweah/rawgo/primitives/vcs v0.1.0
	github.com/ericsonweah/rawgo/primitives/wasi v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/analyzer => ../../primitives/analyzer
	github.com/ericsonweah/rawgo/primitives/bdd => ../../primitives/bdd
	github.com/ericsonweah/rawgo/primitives/cdc => ../../primitives/cdc
	github.com/ericsonweah/rawgo/primitives/nexosjs => ../../primitives/nexosjs
	github.com/ericsonweah/rawgo/primitives/sbom => ../../primitives/sbom
	github.com/ericsonweah/rawgo/primitives/vcs => ../../primitives/vcs
	github.com/ericsonweah/rawgo/primitives/wasi => ../../primitives/wasi
)
