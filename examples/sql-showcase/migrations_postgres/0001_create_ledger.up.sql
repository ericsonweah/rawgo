CREATE TABLE ledger_accounts (
    id BIGINT PRIMARY KEY,
    owner VARCHAR(128) NOT NULL,
    balance NUMERIC(20, 4) NOT NULL,
    nickname VARCHAR(128) NULL,
    meta JSONB NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE ledger_transfers (
    id BIGSERIAL PRIMARY KEY,
    transfer_key VARCHAR(64) NOT NULL UNIQUE,
    from_account_id BIGINT NOT NULL,
    to_account_id BIGINT NOT NULL,
    amount NUMERIC(20, 4) NOT NULL,
    channel VARCHAR(32) NOT NULL,
    memo VARCHAR(255) NULL,
    created_at TIMESTAMPTZ NOT NULL
);
