module github.com/ericsonweah/rawgo/examples/sovereign-exchange

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/auth v0.16.0
	github.com/ericsonweah/rawgo/primitives/bft v0.2.0
	github.com/ericsonweah/rawgo/primitives/compliance v0.2.0
	github.com/ericsonweah/rawgo/primitives/disruptor v0.2.0
	github.com/ericsonweah/rawgo/primitives/geodb v0.1.0
	github.com/ericsonweah/rawgo/primitives/iam v0.2.0
	github.com/ericsonweah/rawgo/primitives/ledger v0.14.0
	github.com/ericsonweah/rawgo/primitives/mpc v0.2.0
	github.com/ericsonweah/rawgo/primitives/nexosjs v0.2.0
	github.com/ericsonweah/rawgo/primitives/schemareg v0.2.0
	github.com/ericsonweah/rawgo/primitives/telemetry v0.2.0
	github.com/ericsonweah/rawgo/primitives/vault v0.2.0
	github.com/ericsonweah/rawgo/primitives/waf v0.2.0
	github.com/ericsonweah/rawgo/primitives/zkp v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/auth => ../../primitives/auth
	github.com/ericsonweah/rawgo/primitives/bft => ../../primitives/bft
	github.com/ericsonweah/rawgo/primitives/compliance => ../../primitives/compliance
	github.com/ericsonweah/rawgo/primitives/disruptor => ../../primitives/disruptor
	github.com/ericsonweah/rawgo/primitives/geodb => ../../primitives/geodb
	github.com/ericsonweah/rawgo/primitives/iam => ../../primitives/iam
	github.com/ericsonweah/rawgo/primitives/ledger => ../../primitives/ledger
	github.com/ericsonweah/rawgo/primitives/mpc => ../../primitives/mpc
	github.com/ericsonweah/rawgo/primitives/nexosjs => ../../primitives/nexosjs
	github.com/ericsonweah/rawgo/primitives/schemareg => ../../primitives/schemareg
	github.com/ericsonweah/rawgo/primitives/telemetry => ../../primitives/telemetry
	github.com/ericsonweah/rawgo/primitives/vault => ../../primitives/vault
	github.com/ericsonweah/rawgo/primitives/waf => ../../primitives/waf
	github.com/ericsonweah/rawgo/primitives/zkp => ../../primitives/zkp
)
