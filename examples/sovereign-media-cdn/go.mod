module github.com/ericsonweah/rawgo/examples/sovereign-media-cdn

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/cdc v0.2.1
	github.com/ericsonweah/rawgo/primitives/entropy v0.1.0
	github.com/ericsonweah/rawgo/primitives/erasure v0.2.1
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/sharding v0.2.0
	github.com/ericsonweah/rawgo/primitives/sketch v0.1.1
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
	github.com/ericsonweah/rawgo/primitives/wavelet v0.1.0
	github.com/ericsonweah/rawgo/primitives/webrtc v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/cdc => ../../primitives/cdc
	github.com/ericsonweah/rawgo/primitives/entropy => ../../primitives/entropy
	github.com/ericsonweah/rawgo/primitives/erasure => ../../primitives/erasure
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/sharding => ../../primitives/sharding
	github.com/ericsonweah/rawgo/primitives/sketch => ../../primitives/sketch
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
	github.com/ericsonweah/rawgo/primitives/wavelet => ../../primitives/wavelet
	github.com/ericsonweah/rawgo/primitives/webrtc => ../../primitives/webrtc
)
