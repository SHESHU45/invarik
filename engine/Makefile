.PHONY: build test validate testapp-up testapp-down testapp-it acceptance demo fmt vet

build:
	go build -o bin/invarik ./cmd/invarik

test: vet
	go test ./...

vet:
	go vet ./...
	@test -z "$$(gofmt -l .)" || (echo "gofmt needed:"; gofmt -l .; exit 1)

fmt:
	gofmt -w .

# Validate every example scenario (RaceBench + testapp).
validate: build
	./bin/invarik validate racebench testapp/scenarios

testapp-up:
	docker compose -f testapp/docker-compose.yml up -d --build --wait

testapp-down:
	docker compose -f testapp/docker-compose.yml down -v

# Guinea-pig self-test: bugs reproduce on :18081, never on :18082, sequential control always holds.
testapp-it: testapp-up
	TESTAPP_IT=1 go test ./testapp -run Integration -count=1 -v

# M1 acceptance: the engine itself against the guinea pig (buggy => VIOLATED, fixed => NO_VIOLATION_FOUND, ...).
acceptance: testapp-up
	TESTAPP_IT=1 go test ./internal/runner -run Acceptance -count=1 -v

# Try it by hand against the buggy instance.
demo: build testapp-up
	TESTAPP_URL=http://localhost:18081 TESTAPP_DB=postgres://testapp:testapp@localhost:55440/testapp_buggy \
	TESTAPP_API_KEY=testapp-local-key ./bin/invarik run testapp/scenarios
