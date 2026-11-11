module rawgo.local/examples/sovereign-ai-studio

go 1.27

require (
	rawgo.local/primitives/crdt v0.1.0
	rawgo.local/primitives/formula v0.1.0
	rawgo.local/primitives/nexosjs v0.2.0
	rawgo.local/primitives/pdf v0.1.0
	rawgo.local/primitives/search v0.1.0
	rawgo.local/primitives/vector v0.1.0
	rawgo.local/primitives/webrtc v0.1.0
)

replace (
	rawgo.local/primitives/crdt => ../../primitives/crdt
	rawgo.local/primitives/formula => ../../primitives/formula
	rawgo.local/primitives/nexosjs => ../../primitives/nexosjs
	rawgo.local/primitives/pdf => ../../primitives/pdf
	rawgo.local/primitives/search => ../../primitives/search
	rawgo.local/primitives/vector => ../../primitives/vector
	rawgo.local/primitives/webrtc => ../../primitives/webrtc
)
