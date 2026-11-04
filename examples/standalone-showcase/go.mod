module rawgo.local/examples/standalone-showcase

go 1.27

require (
	rawgo.local/primitives/cache v0.1.0
	rawgo.local/primitives/config v0.1.0
	rawgo.local/primitives/router v0.1.0
	rawgo.local/primitives/security v0.2.0
	rawgo.local/primitives/store v0.1.0
	rawgo.local/primitives/validation v0.2.0
)

replace (
	rawgo.local/primitives/cache => ../../primitives/cache
	rawgo.local/primitives/config => ../../primitives/config
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/security => ../../primitives/security
	rawgo.local/primitives/store => ../../primitives/store
	rawgo.local/primitives/validation => ../../primitives/validation
)
