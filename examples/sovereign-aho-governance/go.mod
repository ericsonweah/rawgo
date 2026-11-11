module rawgo.local/examples/sovereign-aho-governance

go 1.27

require (
	rawgo.local/primitives/access v0.0.0
	rawgo.local/primitives/aho v0.0.0
	rawgo.local/primitives/fca v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/provenance v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/security v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/access => ../../primitives/access
	rawgo.local/primitives/aho => ../../primitives/aho
	rawgo.local/primitives/fca => ../../primitives/fca
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/provenance => ../../primitives/provenance
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/security => ../../primitives/security
	rawgo.local/primitives/view => ../../primitives/view
)
