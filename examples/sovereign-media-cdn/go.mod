module rawgo.local/examples/sovereign-media-cdn

go 1.27

require (
	rawgo.local/primitives/cdc v0.1.0
	rawgo.local/primitives/entropy v0.1.0
	rawgo.local/primitives/erasure v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/sharding v0.1.0
	rawgo.local/primitives/sketch v0.1.0
	rawgo.local/primitives/view v0.1.0
	rawgo.local/primitives/wavelet v0.1.0
	rawgo.local/primitives/webrtc v0.1.0
)

replace (
	rawgo.local/primitives/cdc => ../../primitives/cdc
	rawgo.local/primitives/entropy => ../../primitives/entropy
	rawgo.local/primitives/erasure => ../../primitives/erasure
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/sharding => ../../primitives/sharding
	rawgo.local/primitives/sketch => ../../primitives/sketch
	rawgo.local/primitives/view => ../../primitives/view
	rawgo.local/primitives/wavelet => ../../primitives/wavelet
	rawgo.local/primitives/webrtc => ../../primitives/webrtc
)
