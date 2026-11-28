module github.com/ericsonweah/rawgo/examples/sovereign-commerce-cloud

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/feature v0.1.1
	github.com/ericsonweah/rawgo/primitives/graphql v0.3.0
	github.com/ericsonweah/rawgo/primitives/i18n v0.1.0
	github.com/ericsonweah/rawgo/primitives/image v0.1.0
	github.com/ericsonweah/rawgo/primitives/payment v0.1.1
	github.com/ericsonweah/rawgo/primitives/push v0.1.1
	github.com/ericsonweah/rawgo/primitives/pwa v0.1.1
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/feature => ../../primitives/feature
	github.com/ericsonweah/rawgo/primitives/graphql => ../../primitives/graphql
	github.com/ericsonweah/rawgo/primitives/i18n => ../../primitives/i18n
	github.com/ericsonweah/rawgo/primitives/image => ../../primitives/image
	github.com/ericsonweah/rawgo/primitives/payment => ../../primitives/payment
	github.com/ericsonweah/rawgo/primitives/push => ../../primitives/push
	github.com/ericsonweah/rawgo/primitives/pwa => ../../primitives/pwa
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
