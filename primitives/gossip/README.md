# github.com/ericsonweah/rawgo/primitives/gossip

Zero-dependency SWIM epidemic membership protocol, Hayashibara $\Phi$-accrual adaptive heartbeat failure detector, and bucketed Merkle-tree anti-entropy state synchronization.

## Capabilities
- Hayashibara `PhiAccrualDetector` (`RecordHeartbeat`, `Phi`, Gaussian `math.Erfc` survival tail)
- SWIM protocol (`ClusterNode`, incarnation-based suspicion refutation, infection-style piggyback dissemination)
- Bucketed SHA-256 Merkle anti-entropy state store (`AntiEntropyStore`, `ComputeDigest`, `DiffBuckets`, LWW `Merge`)
