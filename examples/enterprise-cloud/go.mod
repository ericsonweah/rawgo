module github.com/ericsonweah/rawgo/examples/enterprise-cloud

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/auth v0.16.1
	github.com/ericsonweah/rawgo/primitives/bft v0.2.1
	github.com/ericsonweah/rawgo/primitives/cicd v0.2.0
	github.com/ericsonweah/rawgo/primitives/compliance v0.2.0
	github.com/ericsonweah/rawgo/primitives/disruptor v0.2.0
	github.com/ericsonweah/rawgo/primitives/geodb v0.1.0
	github.com/ericsonweah/rawgo/primitives/iam v0.2.1
	github.com/ericsonweah/rawgo/primitives/ledger v0.14.0
	github.com/ericsonweah/rawgo/primitives/nexosjs v0.2.1
	github.com/ericsonweah/rawgo/primitives/raft v0.3.1
	github.com/ericsonweah/rawgo/primitives/resilience v0.2.1
	github.com/ericsonweah/rawgo/primitives/sbom v0.2.1
	github.com/ericsonweah/rawgo/primitives/schemareg v0.2.0
	github.com/ericsonweah/rawgo/primitives/search v0.2.0
	github.com/ericsonweah/rawgo/primitives/telemetry v0.2.1
	github.com/ericsonweah/rawgo/primitives/test v0.1.0
	github.com/ericsonweah/rawgo/primitives/vector v0.2.0
	github.com/ericsonweah/rawgo/primitives/waf v0.2.1
)

replace (
	github.com/ericsonweah/rawgo/primitives/auth => ../../primitives/auth
	github.com/ericsonweah/rawgo/primitives/bft => ../../primitives/bft
	github.com/ericsonweah/rawgo/primitives/cicd => ../../primitives/cicd
	github.com/ericsonweah/rawgo/primitives/compliance => ../../primitives/compliance
	github.com/ericsonweah/rawgo/primitives/disruptor => ../../primitives/disruptor
	github.com/ericsonweah/rawgo/primitives/geodb => ../../primitives/geodb
	github.com/ericsonweah/rawgo/primitives/iam => ../../primitives/iam
	github.com/ericsonweah/rawgo/primitives/ledger => ../../primitives/ledger
	github.com/ericsonweah/rawgo/primitives/nexosjs => ../../primitives/nexosjs
	github.com/ericsonweah/rawgo/primitives/raft => ../../primitives/raft
	github.com/ericsonweah/rawgo/primitives/resilience => ../../primitives/resilience
	github.com/ericsonweah/rawgo/primitives/sbom => ../../primitives/sbom
	github.com/ericsonweah/rawgo/primitives/schemareg => ../../primitives/schemareg
	github.com/ericsonweah/rawgo/primitives/search => ../../primitives/search
	github.com/ericsonweah/rawgo/primitives/telemetry => ../../primitives/telemetry
	github.com/ericsonweah/rawgo/primitives/test => ../../primitives/test
	github.com/ericsonweah/rawgo/primitives/vector => ../../primitives/vector
	github.com/ericsonweah/rawgo/primitives/waf => ../../primitives/waf
)
