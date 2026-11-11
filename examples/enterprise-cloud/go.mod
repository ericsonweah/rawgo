module rawgo.local/examples/enterprise-cloud

go 1.27

require (
	rawgo.local/primitives/auth v0.3.0
	rawgo.local/primitives/bft v0.1.0
	rawgo.local/primitives/cicd v0.2.0
	rawgo.local/primitives/compliance v0.1.0
	rawgo.local/primitives/disruptor v0.1.0
	rawgo.local/primitives/geodb v0.1.0
	rawgo.local/primitives/iam v0.1.0
	rawgo.local/primitives/ledger v0.1.0
	rawgo.local/primitives/nexosjs v0.1.0
	rawgo.local/primitives/raft v0.1.0
	rawgo.local/primitives/resilience v0.1.0
	rawgo.local/primitives/sbom v0.1.0
	rawgo.local/primitives/schemareg v0.1.0
	rawgo.local/primitives/search v0.1.0
	rawgo.local/primitives/telemetry v0.1.0
	rawgo.local/primitives/test v0.1.0
	rawgo.local/primitives/vector v0.1.0
	rawgo.local/primitives/waf v0.1.0
)

replace (
	rawgo.local/primitives/auth => ../../primitives/auth
	rawgo.local/primitives/bft => ../../primitives/bft
	rawgo.local/primitives/cicd => ../../primitives/cicd
	rawgo.local/primitives/compliance => ../../primitives/compliance
	rawgo.local/primitives/disruptor => ../../primitives/disruptor
	rawgo.local/primitives/geodb => ../../primitives/geodb
	rawgo.local/primitives/iam => ../../primitives/iam
	rawgo.local/primitives/ledger => ../../primitives/ledger
	rawgo.local/primitives/nexosjs => ../../primitives/nexosjs
	rawgo.local/primitives/raft => ../../primitives/raft
	rawgo.local/primitives/resilience => ../../primitives/resilience
	rawgo.local/primitives/sbom => ../../primitives/sbom
	rawgo.local/primitives/schemareg => ../../primitives/schemareg
	rawgo.local/primitives/search => ../../primitives/search
	rawgo.local/primitives/telemetry => ../../primitives/telemetry
	rawgo.local/primitives/test => ../../primitives/test
	rawgo.local/primitives/vector => ../../primitives/vector
	rawgo.local/primitives/waf => ../../primitives/waf
)
