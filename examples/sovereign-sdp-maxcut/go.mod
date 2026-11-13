module github.com/ericsonweah/rawgo/examples/sovereign-sdp-maxcut

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/lanczos v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.0.0
	github.com/ericsonweah/rawgo/primitives/mehrotra v0.0.0
	github.com/ericsonweah/rawgo/primitives/opt v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.0.0
	github.com/ericsonweah/rawgo/primitives/sdp v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.0.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/lanczos => ../../primitives/lanczos
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/mehrotra => ../../primitives/mehrotra
	github.com/ericsonweah/rawgo/primitives/opt => ../../primitives/opt
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/sdp => ../../primitives/sdp
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
