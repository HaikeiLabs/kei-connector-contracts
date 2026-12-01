#!/bin/sh
# LOCAL-ONLY LocalStack ready hook: stores the Postgres read-only DSN as the
# customer-held secret the e2e connector's credential_ref names. The DSN points
# at the host side of the kind port mapping (127.0.0.1:15432), because the
# harness that uses it runs on the host. The password is the testenv
# placeholder from postgres-readonly.sql.
set -eu
awslocal --region us-east-1 secretsmanager create-secret \
  --name kei-e2e/connectors/postgres/dsn \
  --secret-string 'postgres://kei_e2e_ro:testenv@127.0.0.1:15432/testenv?sslmode=disable' >/dev/null
echo "kei-e2e: postgres dsn secret created"
