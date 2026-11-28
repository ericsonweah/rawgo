module github.com/ericsonweah/rawgo/examples/sovereign-ai-studio

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/crdt v0.3.1
	github.com/ericsonweah/rawgo/primitives/formula v0.2.0
	github.com/ericsonweah/rawgo/primitives/nexosjs v0.2.1
	github.com/ericsonweah/rawgo/primitives/pdf v0.1.1
	github.com/ericsonweah/rawgo/primitives/search v0.2.0
	github.com/ericsonweah/rawgo/primitives/vector v0.2.0
	github.com/ericsonweah/rawgo/primitives/webrtc v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/crdt => ../../primitives/crdt
	github.com/ericsonweah/rawgo/primitives/formula => ../../primitives/formula
	github.com/ericsonweah/rawgo/primitives/nexosjs => ../../primitives/nexosjs
	github.com/ericsonweah/rawgo/primitives/pdf => ../../primitives/pdf
	github.com/ericsonweah/rawgo/primitives/search => ../../primitives/search
	github.com/ericsonweah/rawgo/primitives/vector => ../../primitives/vector
	github.com/ericsonweah/rawgo/primitives/webrtc => ../../primitives/webrtc
)
