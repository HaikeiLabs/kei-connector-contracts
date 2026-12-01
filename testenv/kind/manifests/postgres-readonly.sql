-- LOCAL-ONLY. Runs after seed/postgres.sql (10-seed.sql) on first start.
-- The read-only role whose DSN the e2e stores in LocalStack and kei-proxy
-- releases to the harness. The password is a weak placeholder.
CREATE ROLE kei_e2e_ro LOGIN PASSWORD 'testenv';
ALTER ROLE kei_e2e_ro SET default_transaction_read_only = on;
GRANT CONNECT ON DATABASE testenv TO kei_e2e_ro;
GRANT USAGE ON SCHEMA public TO kei_e2e_ro;
GRANT SELECT ON ALL TABLES IN SCHEMA public TO kei_e2e_ro;
