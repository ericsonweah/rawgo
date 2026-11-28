module github.com/ericsonweah/rawgo/examples/sovereign-oblivious-cloud

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/absinterp v0.2.1
	github.com/ericsonweah/rawgo/primitives/dkg v0.2.0
	github.com/ericsonweah/rawgo/primitives/entropy v0.1.0
	github.com/ericsonweah/rawgo/primitives/fountain v0.2.0
	github.com/ericsonweah/rawgo/primitives/netcalc v0.2.0
	github.com/ericsonweah/rawgo/primitives/nexosjs v0.2.1
	github.com/ericsonweah/rawgo/primitives/oram v0.2.1
	github.com/ericsonweah/rawgo/primitives/sessiontype v0.2.1
	github.com/ericsonweah/rawgo/primitives/succinct v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/absinterp => ../../primitives/absinterp
	github.com/ericsonweah/rawgo/primitives/dkg => ../../primitives/dkg
	github.com/ericsonweah/rawgo/primitives/entropy => ../../primitives/entropy
	github.com/ericsonweah/rawgo/primitives/fountain => ../../primitives/fountain
	github.com/ericsonweah/rawgo/primitives/netcalc => ../../primitives/netcalc
	github.com/ericsonweah/rawgo/primitives/nexosjs => ../../primitives/nexosjs
	github.com/ericsonweah/rawgo/primitives/oram => ../../primitives/oram
	github.com/ericsonweah/rawgo/primitives/sessiontype => ../../primitives/sessiontype
	github.com/ericsonweah/rawgo/primitives/succinct => ../../primitives/succinct
)
