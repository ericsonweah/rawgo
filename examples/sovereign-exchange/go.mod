module rawgo.local/examples/sovereign-exchange

go 1.27

require (
	rawgo.local/primitives/auth v0.3.0
	rawgo.local/primitives/bft v0.1.0
	rawgo.local/primitives/compliance v0.1.0
	rawgo.local/primitives/disruptor v0.1.0
	rawgo.local/primitives/geodb v0.1.0
	rawgo.local/primitives/iam v0.1.0
	rawgo.local/primitives/ledger v0.1.0
	rawgo.local/primitives/mpc v0.1.0
	rawgo.local/primitives/nexosjs v0.1.0
	rawgo.local/primitives/schemareg v0.1.0
	rawgo.local/primitives/telemetry v0.1.0
	rawgo.local/primitives/vault v0.1.0
	rawgo.local/primitives/waf v0.1.0
	rawgo.local/primitives/zkp v0.1.0
)

replace (
	rawgo.local/primitives/auth => ../../primitives/auth
	rawgo.local/primitives/bft => ../../primitives/bft
	rawgo.local/primitives/compliance => ../../primitives/compliance
	rawgo.local/primitives/disruptor => ../../primitives/disruptor
	rawgo.local/primitives/geodb => ../../primitives/geodb
	rawgo.local/primitives/iam => ../../primitives/iam
	rawgo.local/primitives/ledger => ../../primitives/ledger
	rawgo.local/primitives/mpc => ../../primitives/mpc
	rawgo.local/primitives/nexosjs => ../../primitives/nexosjs
	rawgo.local/primitives/schemareg => ../../primitives/schemareg
	rawgo.local/primitives/telemetry => ../../primitives/telemetry
	rawgo.local/primitives/vault => ../../primitives/vault
	rawgo.local/primitives/waf => ../../primitives/waf
	rawgo.local/primitives/zkp => ../../primitives/zkp
)
