-- rawgo:transaction=false
CREATE INDEX CONCURRENTLY idx_ledger_transfers_channel ON ledger_transfers (channel);
