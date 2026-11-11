module rawgo.local/examples/sovereign-grobner-kinematics

go 1.27

require (
	rawgo.local/primitives/cas v0.0.0
	rawgo.local/primitives/chordal v0.0.0
	rawgo.local/primitives/grobner v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/cas => ../../primitives/cas
	rawgo.local/primitives/chordal => ../../primitives/chordal
	rawgo.local/primitives/grobner => ../../primitives/grobner
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
