module rawgo.local/examples/sovereign-pegger-packrat

go 1.27

require (
	rawgo.local/primitives/analyzer v0.0.0
	rawgo.local/primitives/earley v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/pegger v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/ukkonen v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/analyzer => ../../primitives/analyzer
	rawgo.local/primitives/earley => ../../primitives/earley
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/pegger => ../../primitives/pegger
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/ukkonen => ../../primitives/ukkonen
	rawgo.local/primitives/view => ../../primitives/view
)
