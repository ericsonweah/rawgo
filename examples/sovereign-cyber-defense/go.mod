module github.com/ericsonweah/rawgo/examples/sovereign-cyber-defense

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/automata v0.1.0
	github.com/ericsonweah/rawgo/primitives/gossip v0.2.0
	github.com/ericsonweah/rawgo/primitives/graph v0.1.0
	github.com/ericsonweah/rawgo/primitives/lsm v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/sharding v0.2.0
	github.com/ericsonweah/rawgo/primitives/vault v0.2.1
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/automata => ../../primitives/automata
	github.com/ericsonweah/rawgo/primitives/gossip => ../../primitives/gossip
	github.com/ericsonweah/rawgo/primitives/graph => ../../primitives/graph
	github.com/ericsonweah/rawgo/primitives/lsm => ../../primitives/lsm
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/sharding => ../../primitives/sharding
	github.com/ericsonweah/rawgo/primitives/vault => ../../primitives/vault
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
