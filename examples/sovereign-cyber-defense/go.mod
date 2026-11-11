module rawgo.local/examples/sovereign-cyber-defense

go 1.27

require (
	rawgo.local/primitives/automata v0.1.0
	rawgo.local/primitives/gossip v0.1.0
	rawgo.local/primitives/graph v0.1.0
	rawgo.local/primitives/lsm v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/sharding v0.1.0
	rawgo.local/primitives/vault v0.1.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/automata => ../../primitives/automata
	rawgo.local/primitives/gossip => ../../primitives/gossip
	rawgo.local/primitives/graph => ../../primitives/graph
	rawgo.local/primitives/lsm => ../../primitives/lsm
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/sharding => ../../primitives/sharding
	rawgo.local/primitives/vault => ../../primitives/vault
	rawgo.local/primitives/view => ../../primitives/view
)
