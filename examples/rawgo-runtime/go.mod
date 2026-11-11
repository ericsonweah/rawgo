module rawgo.local/examples/rawgo-runtime

go 1.27

require (
	rawgo.local/primitives/bridge v0.1.0
	rawgo.local/primitives/discovery v0.1.0
	rawgo.local/primitives/pm v0.1.0
	rawgo.local/primitives/unified v0.2.0
)

replace (
	rawgo.local/primitives/bridge => ../../primitives/bridge
	rawgo.local/primitives/discovery => ../../primitives/discovery
	rawgo.local/primitives/pm => ../../primitives/pm
	rawgo.local/primitives/unified => ../../primitives/unified
)
