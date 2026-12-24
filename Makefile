GO_CMD=go
GO_TEST=${GO_CMD} test
GO_BUILD=${GO_CMD} build
RELEASER_CMD=goreleaser
RELEASE=${RELEASER_CMD} release
LINTER_CMD=golangci-lint
LINT=${LINTER_CMD} run
BINARY_NAME=gremlins
COVER_OUT=coverage.out
TARGET=dist
BIN=${TARGET}/bin

.PHONY: all snap
all: lint test build
snap: lint test snapshot

build: ${BIN}/${BINARY_NAME}

${BIN}/${BINARY_NAME}:
	mkdir -p ${BIN}
	${GO_BUILD} -o ${BIN}/${BINARY_NAME} cmd/gremlins/main.go

.PHONY: test
test:
	${GO_TEST} -race ./...

.PHONY: cover
cover: ${COVER_OUT}

${COVER_OUT}:
	${GO_TEST} -race -covermode=atomic -cover -coverprofile ${COVER_OUT} ./...

.PHONY: requirements
requirements:
	go install github.com/golangci/golangci-lint/cmd/golangci-lint@latest
	go install golang.org/x/tools/go/analysis/passes/fieldalignment/cmd/fieldalignment@latest

.PHONY: lint
lint:
	${LINT} ./...

.PHONY: goimports
goimports:
	goimports --local 'github.com/go-gremlins/gremlins' -v -w .

.PHONY: fieldalignment
fieldalignment:
	fieldalignment -fix ./...

# Copies the report viewer that viewer/package.json names. npm checks it against
# the hash in the lock file.
VIEWER=internal/report/viewer
.PHONY: viewer
viewer:
	npm ci --prefix ${VIEWER} --ignore-scripts --no-audit --no-fund
	cp ${VIEWER}/node_modules/mutation-testing-elements/LICENSE ${VIEWER}/
	cp ${VIEWER}/node_modules/mutation-testing-elements/dist/mutation-test-elements.js ${VIEWER}/
	rm -rf -- ${VIEWER}/node_modules
	@echo "New version? Check ${VIEWER}/THIRD_PARTY_NOTICES: see ${VIEWER}/README.md."

# Signing needs the release workflow's OIDC identity and the SBOMs need Syft, so a
# local snapshot skips both.
.PHONY: snapshot
snapshot:
	${RELEASE} --snapshot --clean --skip=sign,sbom

.PHONY: clean
clean:
	go clean
	rm -rf -- ${TARGET}
	rm -f -- coverage.out