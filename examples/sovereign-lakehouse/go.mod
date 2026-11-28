module github.com/ericsonweah/rawgo/examples/sovereign-lakehouse

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/anomaly v0.1.1
	github.com/ericsonweah/rawgo/primitives/datalog v0.2.1
	github.com/ericsonweah/rawgo/primitives/erasure v0.2.1
	github.com/ericsonweah/rawgo/primitives/nexosjs v0.2.1
	github.com/ericsonweah/rawgo/primitives/olap v0.2.1
	github.com/ericsonweah/rawgo/primitives/parquet v0.2.0
	github.com/ericsonweah/rawgo/primitives/sim v0.3.1
	github.com/ericsonweah/rawgo/primitives/tsdb v0.2.0
	github.com/ericsonweah/rawgo/primitives/twopc v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/anomaly => ../../primitives/anomaly
	github.com/ericsonweah/rawgo/primitives/datalog => ../../primitives/datalog
	github.com/ericsonweah/rawgo/primitives/erasure => ../../primitives/erasure
	github.com/ericsonweah/rawgo/primitives/nexosjs => ../../primitives/nexosjs
	github.com/ericsonweah/rawgo/primitives/olap => ../../primitives/olap
	github.com/ericsonweah/rawgo/primitives/parquet => ../../primitives/parquet
	github.com/ericsonweah/rawgo/primitives/sim => ../../primitives/sim
	github.com/ericsonweah/rawgo/primitives/tsdb => ../../primitives/tsdb
	github.com/ericsonweah/rawgo/primitives/twopc => ../../primitives/twopc
)
