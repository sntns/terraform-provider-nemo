default: lint test

build:
	go build -v ./...

lint:
	golangci-lint run

generate:
	go generate ./...

# The race detector needs a C compiler, which Windows does not have.
test:
	go test $(if $(filter Windows_NT,$(OS)),,-race) -count=1 ./...

# They start their own Dockers on the Docker of this machine, and never use what it has.
testacc:
	TF_ACC=1 go test -v -count=1 -timeout 30m ./test/acceptance

# The bundle that the acceptance tests deploy, built with the nemo on the PATH: the one of
# go.mod, whose gill then deploys it.
testdata:
	cd testdata/bundles/hello && nemo bundle build -f compose.yaml --image busybox:1.37=docker://busybox:1.37 -o bundle.json

.PHONY: build lint generate test testacc testdata
