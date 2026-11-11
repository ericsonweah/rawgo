module rawgo.local/examples/sovereign-robotics-control

go 1.27

require (
	rawgo.local/primitives/control v0.1.0
	rawgo.local/primitives/csa v0.1.0
	rawgo.local/primitives/ipa v0.1.0
	rawgo.local/primitives/mtl v0.1.0
	rawgo.local/primitives/processmine v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/spectral v0.1.0
	rawgo.local/primitives/view v0.1.0
	rawgo.local/primitives/wavelet v0.1.0
)

replace (
	rawgo.local/primitives/control => ../../primitives/control
	rawgo.local/primitives/csa => ../../primitives/csa
	rawgo.local/primitives/ipa => ../../primitives/ipa
	rawgo.local/primitives/mtl => ../../primitives/mtl
	rawgo.local/primitives/processmine => ../../primitives/processmine
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/spectral => ../../primitives/spectral
	rawgo.local/primitives/view => ../../primitives/view
	rawgo.local/primitives/wavelet => ../../primitives/wavelet
)
