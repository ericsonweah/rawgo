module rawgo.local/examples/sovereign-kripke-ctl

go 1.27

require (
	rawgo.local/primitives/cdcl v0.0.0
	rawgo.local/primitives/kripke v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
	rawgo.local/primitives/workflow v0.0.0
)

replace (
	rawgo.local/primitives/cdcl => ../../primitives/cdcl
	rawgo.local/primitives/kripke => ../../primitives/kripke
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
	rawgo.local/primitives/workflow => ../../primitives/workflow
)
