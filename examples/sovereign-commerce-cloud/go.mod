module rawgo.local/examples/sovereign-commerce-cloud

go 1.27

require (
	rawgo.local/primitives/feature v0.1.0
	rawgo.local/primitives/graphql v0.1.0
	rawgo.local/primitives/i18n v0.1.0
	rawgo.local/primitives/image v0.1.0
	rawgo.local/primitives/payment v0.1.0
	rawgo.local/primitives/push v0.1.0
	rawgo.local/primitives/pwa v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/feature => ../../primitives/feature
	rawgo.local/primitives/graphql => ../../primitives/graphql
	rawgo.local/primitives/i18n => ../../primitives/i18n
	rawgo.local/primitives/image => ../../primitives/image
	rawgo.local/primitives/payment => ../../primitives/payment
	rawgo.local/primitives/push => ../../primitives/push
	rawgo.local/primitives/pwa => ../../primitives/pwa
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
