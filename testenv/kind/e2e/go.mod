module github.com/HaikeiLabs/kei-connector-contracts/testenv/kind/e2e

go 1.27

require (
	github.com/HaikeiLabs/kei-connector-contracts v0.0.0
	github.com/HaikeiLabs/kei-connector-contracts/gen/go v0.0.0
	github.com/lib/pq v1.12.3
	google.golang.org/protobuf v1.36.10
)

replace (
	github.com/HaikeiLabs/kei-connector-contracts => ../../..
	github.com/HaikeiLabs/kei-connector-contracts/gen/go => ../../../gen/go
)
