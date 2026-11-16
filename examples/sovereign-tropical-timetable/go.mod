module github.com/ericsonweah/rawgo/examples/sovereign-tropical-timetable

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/copula v0.2.0
	github.com/ericsonweah/rawgo/primitives/matching v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/timedauto v0.2.0
	github.com/ericsonweah/rawgo/primitives/tropical v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
	github.com/ericsonweah/rawgo/primitives/workflow v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/copula => ../../primitives/copula
	github.com/ericsonweah/rawgo/primitives/matching => ../../primitives/matching
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/timedauto => ../../primitives/timedauto
	github.com/ericsonweah/rawgo/primitives/tropical => ../../primitives/tropical
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
	github.com/ericsonweah/rawgo/primitives/workflow => ../../primitives/workflow
)
