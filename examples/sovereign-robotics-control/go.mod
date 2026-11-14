module github.com/ericsonweah/rawgo/examples/sovereign-robotics-control

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/control v0.1.0
	github.com/ericsonweah/rawgo/primitives/csa v0.1.0
	github.com/ericsonweah/rawgo/primitives/ipa v0.1.0
	github.com/ericsonweah/rawgo/primitives/mtl v0.1.0
	github.com/ericsonweah/rawgo/primitives/processmine v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/spectral v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
	github.com/ericsonweah/rawgo/primitives/wavelet v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/control => ../../primitives/control
	github.com/ericsonweah/rawgo/primitives/csa => ../../primitives/csa
	github.com/ericsonweah/rawgo/primitives/ipa => ../../primitives/ipa
	github.com/ericsonweah/rawgo/primitives/mtl => ../../primitives/mtl
	github.com/ericsonweah/rawgo/primitives/processmine => ../../primitives/processmine
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/spectral => ../../primitives/spectral
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
	github.com/ericsonweah/rawgo/primitives/wavelet => ../../primitives/wavelet
)
