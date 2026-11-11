module rawgo.local/examples/sovereign-devsecops

go 1.27

require (
	rawgo.local/primitives/analyzer v0.1.0
	rawgo.local/primitives/bdd v0.1.0
	rawgo.local/primitives/cdc v0.1.0
	rawgo.local/primitives/nexosjs v0.2.0
	rawgo.local/primitives/sbom v0.1.0
	rawgo.local/primitives/vcs v0.1.0
	rawgo.local/primitives/wasi v0.1.0
)

replace (
	rawgo.local/primitives/analyzer => ../../primitives/analyzer
	rawgo.local/primitives/bdd => ../../primitives/bdd
	rawgo.local/primitives/cdc => ../../primitives/cdc
	rawgo.local/primitives/nexosjs => ../../primitives/nexosjs
	rawgo.local/primitives/sbom => ../../primitives/sbom
	rawgo.local/primitives/vcs => ../../primitives/vcs
	rawgo.local/primitives/wasi => ../../primitives/wasi
)
