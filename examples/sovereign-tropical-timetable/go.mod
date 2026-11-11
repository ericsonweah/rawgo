module rawgo.local/examples/sovereign-tropical-timetable

go 1.27

require (
	rawgo.local/primitives/copula v0.0.0
	rawgo.local/primitives/matching v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/timedauto v0.0.0
	rawgo.local/primitives/tropical v0.0.0
	rawgo.local/primitives/view v0.0.0
	rawgo.local/primitives/workflow v0.0.0
)

replace (
	rawgo.local/primitives/copula => ../../primitives/copula
	rawgo.local/primitives/matching => ../../primitives/matching
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/timedauto => ../../primitives/timedauto
	rawgo.local/primitives/tropical => ../../primitives/tropical
	rawgo.local/primitives/view => ../../primitives/view
	rawgo.local/primitives/workflow => ../../primitives/workflow
)
