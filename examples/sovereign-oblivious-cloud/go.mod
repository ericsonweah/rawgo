module rawgo.local/examples/sovereign-oblivious-cloud

go 1.27

require (
	rawgo.local/primitives/absinterp v0.1.0
	rawgo.local/primitives/dkg v0.1.0
	rawgo.local/primitives/entropy v0.1.0
	rawgo.local/primitives/fountain v0.1.0
	rawgo.local/primitives/netcalc v0.1.0
	rawgo.local/primitives/nexosjs v0.2.0
	rawgo.local/primitives/oram v0.1.0
	rawgo.local/primitives/sessiontype v0.1.0
	rawgo.local/primitives/succinct v0.1.0
)

replace (
	rawgo.local/primitives/absinterp => ../../primitives/absinterp
	rawgo.local/primitives/dkg => ../../primitives/dkg
	rawgo.local/primitives/entropy => ../../primitives/entropy
	rawgo.local/primitives/fountain => ../../primitives/fountain
	rawgo.local/primitives/netcalc => ../../primitives/netcalc
	rawgo.local/primitives/nexosjs => ../../primitives/nexosjs
	rawgo.local/primitives/oram => ../../primitives/oram
	rawgo.local/primitives/sessiontype => ../../primitives/sessiontype
	rawgo.local/primitives/succinct => ../../primitives/succinct
)
