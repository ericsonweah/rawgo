module rawgo.local/examples/sovereign-baumwelch-regime

go 1.27

require (
	rawgo.local/primitives/baumwelch v0.0.0
	rawgo.local/primitives/belief v0.0.0
	rawgo.local/primitives/changepoint v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/telemetry v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/baumwelch => ../../primitives/baumwelch
	rawgo.local/primitives/belief => ../../primitives/belief
	rawgo.local/primitives/changepoint => ../../primitives/changepoint
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/telemetry => ../../primitives/telemetry
	rawgo.local/primitives/view => ../../primitives/view
)
