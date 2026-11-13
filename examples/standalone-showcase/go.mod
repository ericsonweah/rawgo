module github.com/ericsonweah/rawgo/examples/standalone-showcase

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/cache v0.1.0
	github.com/ericsonweah/rawgo/primitives/config v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.2.0
	github.com/ericsonweah/rawgo/primitives/security v0.2.0
	github.com/ericsonweah/rawgo/primitives/store v0.1.0
	github.com/ericsonweah/rawgo/primitives/validation v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/cache => ../../primitives/cache
	github.com/ericsonweah/rawgo/primitives/config => ../../primitives/config
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/security => ../../primitives/security
	github.com/ericsonweah/rawgo/primitives/store => ../../primitives/store
	github.com/ericsonweah/rawgo/primitives/validation => ../../primitives/validation
)
