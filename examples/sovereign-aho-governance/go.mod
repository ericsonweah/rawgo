module github.com/ericsonweah/rawgo/examples/sovereign-aho-governance

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/access v0.0.0
	github.com/ericsonweah/rawgo/primitives/aho v0.0.0
	github.com/ericsonweah/rawgo/primitives/fca v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/provenance v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/security v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/access => ../../primitives/access
	github.com/ericsonweah/rawgo/primitives/aho => ../../primitives/aho
	github.com/ericsonweah/rawgo/primitives/fca => ../../primitives/fca
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/provenance => ../../primitives/provenance
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/security => ../../primitives/security
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
