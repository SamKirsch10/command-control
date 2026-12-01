#!/bin/sh
# Runs the S3 log store tests against a throwaway SeaweedFS container
# (S3-compatible, Apache-2.0). Needs Docker. Used by `make test-s3`.
set -eu

image=chrislusf/seaweedfs:3.80
name="cc-test-s3-$$"
config='{"identities":[{"name":"cctest","credentials":[{"accessKey":"cctest","secretKey":"cctest-secret"}],"actions":["Admin","Read","Write","List"]}]}'

docker run -d --rm --name "$name" -p 127.0.0.1::8333 --entrypoint sh "$image" \
	-c "echo '$config' > /s3.json && exec weed server -s3 -s3.config=/s3.json -dir=/data" >/dev/null
trap 'docker stop "$name" >/dev/null 2>&1 || true' EXIT

port=$(docker port "$name" 8333 | head -1 | sed 's/.*://')
ready=
for _ in $(seq 120); do
	if echo "s3.bucket.create -name cc-logs" | docker exec -i "$name" weed shell >/dev/null 2>&1 &&
		curl -s -o /dev/null "http://127.0.0.1:$port/"; then
		ready=1
		break
	fi
	sleep 0.5
done
[ -n "$ready" ] || { echo "SeaweedFS did not become ready" >&2; docker logs "$name" | tail -20 >&2; exit 1; }

COMMAND_CONTROL_TEST_S3="http://127.0.0.1:$port cctest cctest-secret cc-logs" \
	go test -count=1 -v -run 'TestS3' ./internal/logstore/
