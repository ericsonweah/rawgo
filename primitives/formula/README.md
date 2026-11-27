# RawGo `primitives/formula`

Zero-dependency reactive dataflow spreadsheet, topological formula DAG evaluator, cycle detector, and financial modeling engine (`SUM`, `AVG`, `MIN`, `MAX`, `IF`, `NPV`, `IRR`, `PMT`).

## Capabilities

- **Incremental Dependency DAG (`Sheet`)**: Tracks upstream/downstream cell edges, detects circular references (`ErrCircularReference`), and recomputes only transitive downstream dependents in topological order.
- **Range & Expression Parser**: Supports A1-style coordinates, rectangular ranges (`A1:B4`), arithmetic/comparison operators, and nested function calls.
- **Financial & Statistical Functions**: `SUM`, `AVG`, `MIN`, `MAX`, `IF`, `NPV` (Net Present Value), `IRR` (Newton-Raphson Internal Rate of Return), and `PMT` (periodic annuity payment).
