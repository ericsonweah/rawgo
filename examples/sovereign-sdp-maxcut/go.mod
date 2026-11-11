module rawgo.local/examples/sovereign-sdp-maxcut

go 1.27

require (
	rawgo.local/primitives/lanczos v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/mehrotra v0.0.0
	rawgo.local/primitives/opt v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/sdp v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/lanczos => ../../primitives/lanczos
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/mehrotra => ../../primitives/mehrotra
	rawgo.local/primitives/opt => ../../primitives/opt
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/sdp => ../../primitives/sdp
	rawgo.local/primitives/view => ../../primitives/view
)
