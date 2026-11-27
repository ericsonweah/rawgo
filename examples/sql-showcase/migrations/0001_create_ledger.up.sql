CREATE TABLE ledger_accounts (
    id BIGINT PRIMARY KEY,
    owner VARCHAR(128) NOT NULL,
    balance DECIMAL(20, 4) NOT NULL,
    nickname VARCHAR(128) NULL,
    meta JSON NULL,
    updated_at DATETIME(6) NOT NULL
) ENGINE=InnoDB;

CREATE TABLE ledger_transfers (
    id BIGINT AUTO_INCREMENT PRIMARY KEY,
    transfer_key VARCHAR(64) NOT NULL UNIQUE,
    from_account_id BIGINT NOT NULL,
    to_account_id BIGINT NOT NULL,
    amount DECIMAL(20, 4) NOT NULL,
    channel VARCHAR(32) NOT NULL,
    memo VARCHAR(255) NULL,
    created_at DATETIME(6) NOT NULL
) ENGINE=InnoDB;
