# Copyright 2026 Haikei Labs
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# Local connector e2e on kind (docs/e2e.md). LOCAL DEVELOPMENT ONLY.
#
#   make e2e KEI_PROXY_PATH=/path/to/kei-proxy   # up, test, down (always)
#   make up / make test / make down              # the same steps one at a time
#   make unit                                    # the e2e module's unit tests (no cluster)
#
# kind uses podman when it is installed (KIND_EXPERIMENTAL_PROVIDER=podman);
# set KIND_EXPERIMENTAL_PROVIDER= to use docker.

CLUSTER ?= kei-connector-e2e
NAMESPACE := kei-e2e
KIND_CONTEXT := kind-$(CLUSTER)
KUBECTL := kubectl --context $(KIND_CONTEXT)
SEED := ../seed/postgres.sql
export KIND_EXPERIMENTAL_PROVIDER ?= $(if $(shell command -v podman 2>/dev/null),podman,)

.PHONY: e2e up test unit down

e2e:
	@status=0; $(MAKE) up && $(MAKE) test || status=$$?; $(MAKE) down; exit $$status

up:
	kind create cluster --name $(CLUSTER) --config cluster.yaml --wait 120s
	$(KUBECTL) apply -f manifests/namespace.yaml
	$(KUBECTL) -n $(NAMESPACE) create configmap postgres-seed \
		--from-file=postgres.sql=$(SEED) --from-file=postgres-readonly.sql=manifests/postgres-readonly.sql
	$(KUBECTL) -n $(NAMESPACE) create configmap localstack-init --from-file=init.sh=manifests/localstack-init.sh
	$(KUBECTL) apply -f manifests/postgres.yaml -f manifests/localstack.yaml
	$(KUBECTL) -n $(NAMESPACE) rollout status deployment/postgres --timeout=300s
	$(KUBECTL) -n $(NAMESPACE) rollout status deployment/localstack --timeout=300s

test:
	cd e2e && KIND_E2E=1 go test -count=1 -v ./...

unit:
	cd e2e && go test -count=1 ./...

down:
	kind delete cluster --name $(CLUSTER)
