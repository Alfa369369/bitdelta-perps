-- BitDelta Perpetual Futures: Ledger Schema
-- This script initializes the PostgreSQL database for the ledger service.

CREATE EXTENSION IF NOT EXISTS "uuid-ossp";

-- Accounts table: each row represents a distinct ledger account.
CREATE TABLE accounts (
    id              TEXT PRIMARY KEY,
    account_type    TEXT NOT NULL,
    currency        TEXT NOT NULL DEFAULT 'USDT',
    user_id         TEXT NOT NULL DEFAULT '',
    symbol          TEXT NOT NULL DEFAULT '',
    balance         NUMERIC(36, 18) NOT NULL DEFAULT 0,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_accounts_user_id ON accounts (user_id) WHERE user_id != '';
CREATE INDEX idx_accounts_type ON accounts (account_type);

-- Transactions table: groups one or more balanced ledger entries.
CREATE TABLE transactions (
    id              UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    tx_type         TEXT NOT NULL,
    reference_id    TEXT NOT NULL DEFAULT '',
    metadata        JSONB NOT NULL DEFAULT '{}',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_transactions_reference ON transactions (reference_id) WHERE reference_id != '';
CREATE INDEX idx_transactions_type ON transactions (tx_type);
CREATE INDEX idx_transactions_created ON transactions (created_at);

-- Ledger entries table: individual postings within a transaction.
CREATE TABLE ledger_entries (
    id              UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    tx_id           UUID NOT NULL REFERENCES transactions(id),
    account_id      TEXT NOT NULL REFERENCES accounts(id),
    entry_type      TEXT NOT NULL,
    currency        TEXT NOT NULL DEFAULT 'USDT',
    debit           NUMERIC(36, 18) NOT NULL DEFAULT 0,
    credit          NUMERIC(36, 18) NOT NULL DEFAULT 0,
    balance_after   NUMERIC(36, 18) NOT NULL,
    reference_id    TEXT NOT NULL DEFAULT '',
    reference_type  TEXT NOT NULL DEFAULT '',
    sequence        BIGSERIAL NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    CONSTRAINT chk_debit_non_negative CHECK (debit >= 0),
    CONSTRAINT chk_credit_non_negative CHECK (credit >= 0),
    CONSTRAINT chk_debit_or_credit CHECK (debit > 0 OR credit > 0)
);

CREATE INDEX idx_entries_account ON ledger_entries (account_id, sequence);
CREATE INDEX idx_entries_tx ON ledger_entries (tx_id);
CREATE INDEX idx_entries_reference ON ledger_entries (reference_id) WHERE reference_id != '';
CREATE INDEX idx_entries_type ON ledger_entries (entry_type);
CREATE INDEX idx_entries_created ON ledger_entries (created_at);

-- Symbol configuration table.
CREATE TABLE symbol_configs (
    symbol          TEXT PRIMARY KEY,
    quote_currency  TEXT NOT NULL DEFAULT 'USDT',
    tick_size       NUMERIC(36, 18) NOT NULL DEFAULT 0.01,
    lot_size        NUMERIC(36, 18) NOT NULL DEFAULT 0.001,
    min_quantity    NUMERIC(36, 18) NOT NULL DEFAULT 0.001,
    max_order_qty   NUMERIC(36, 18) NOT NULL DEFAULT 1000,
    max_order_notional  NUMERIC(36, 18) NOT NULL DEFAULT 500000,
    max_position_notional NUMERIC(36, 18) NOT NULL DEFAULT 10000000,
    max_leverage    INT NOT NULL DEFAULT 125,
    maker_fee_rate  NUMERIC(18, 8) NOT NULL DEFAULT 0.0002,
    taker_fee_rate  NUMERIC(18, 8) NOT NULL DEFAULT 0.0004,
    liquidation_fee_rate NUMERIC(18, 8) NOT NULL DEFAULT 0.005,
    trading_enabled BOOLEAN NOT NULL DEFAULT true,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Leverage tiers table.
CREATE TABLE leverage_tiers (
    id              SERIAL PRIMARY KEY,
    symbol          TEXT NOT NULL REFERENCES symbol_configs(symbol),
    tier            INT NOT NULL,
    max_notional    NUMERIC(36, 18) NOT NULL,
    max_leverage    INT NOT NULL,
    mm_rate         NUMERIC(18, 8) NOT NULL,
    mm_amount       NUMERIC(36, 18) NOT NULL DEFAULT 0,
    UNIQUE (symbol, tier)
);

CREATE INDEX idx_tiers_symbol ON leverage_tiers (symbol);

-- Insert default symbol configs.
INSERT INTO symbol_configs (symbol, tick_size, lot_size, max_leverage) VALUES
    ('BTCUSDT', 0.01, 0.001, 125),
    ('ETHUSDT', 0.01, 0.01, 100);

-- Insert default leverage tiers for BTCUSDT.
INSERT INTO leverage_tiers (symbol, tier, max_notional, max_leverage, mm_rate, mm_amount) VALUES
    ('BTCUSDT', 1, 50000,    125, 0.004,  0),
    ('BTCUSDT', 2, 250000,   100, 0.005,  50),
    ('BTCUSDT', 3, 1000000,  50,  0.01,   1300),
    ('BTCUSDT', 4, 5000000,  20,  0.025,  11300),
    ('BTCUSDT', 5, 25000000, 10,  0.05,   36300),
    ('BTCUSDT', 6, 100000000, 5,  0.10,   161300);

-- Insert default leverage tiers for ETHUSDT.
INSERT INTO leverage_tiers (symbol, tier, max_notional, max_leverage, mm_rate, mm_amount) VALUES
    ('ETHUSDT', 1, 10000,    100, 0.005,  0),
    ('ETHUSDT', 2, 100000,   75,  0.0065, 15),
    ('ETHUSDT', 3, 500000,   50,  0.01,   350),
    ('ETHUSDT', 4, 2000000,  25,  0.025,  3850),
    ('ETHUSDT', 5, 10000000, 10,  0.05,   18850);

-- Invariant check function: sum of debits must equal sum of credits.
CREATE OR REPLACE FUNCTION check_ledger_invariant()
RETURNS TABLE(total_debits NUMERIC, total_credits NUMERIC, is_balanced BOOLEAN) AS $$
BEGIN
    RETURN QUERY
    SELECT
        SUM(debit) AS total_debits,
        SUM(credit) AS total_credits,
        SUM(debit) = SUM(credit) AS is_balanced
    FROM ledger_entries;
END;
$$ LANGUAGE plpgsql;
