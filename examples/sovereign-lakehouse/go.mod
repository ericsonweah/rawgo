module rawgo.local/examples/sovereign-lakehouse

go 1.27

require (
	rawgo.local/primitives/anomaly v0.1.0
	rawgo.local/primitives/datalog v0.1.0
	rawgo.local/primitives/erasure v0.1.0
	rawgo.local/primitives/nexosjs v0.2.0
	rawgo.local/primitives/olap v0.1.0
	rawgo.local/primitives/parquet v0.1.0
	rawgo.local/primitives/sim v0.1.0
	rawgo.local/primitives/tsdb v0.1.0
	rawgo.local/primitives/twopc v0.1.0
)

replace (
	rawgo.local/primitives/anomaly => ../../primitives/anomaly
	rawgo.local/primitives/datalog => ../../primitives/datalog
	rawgo.local/primitives/erasure => ../../primitives/erasure
	rawgo.local/primitives/nexosjs => ../../primitives/nexosjs
	rawgo.local/primitives/olap => ../../primitives/olap
	rawgo.local/primitives/parquet => ../../primitives/parquet
	rawgo.local/primitives/sim => ../../primitives/sim
	rawgo.local/primitives/tsdb => ../../primitives/tsdb
	rawgo.local/primitives/twopc => ../../primitives/twopc
)
