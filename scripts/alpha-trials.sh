#!/usr/bin/env bash
# Run from the source root with a verified, extracted Linux executable
# and a source build of alpha.8. Keep the reports outside the checkout.
set -euo pipefail
if (( $# != 3 )); then
  echo "usage: bash scripts/alpha-trials.sh CURRENT PREVIOUS NEW_REPORT_DIR" >&2
  exit 2
fi
current=$(realpath -e "$1")
previous=$(realpath -e "$2")
test -x "$current" && test -x "$previous" || exit 2
umask 077
mkdir -- "$3"
reports=$(realpath "$3")
export GOPROXY=off CGO_ENABLED=0
go build -o "$reports/bench" ./cmd/lantern-bench
go test -c -o "$reports/trials" ./internal/bench
cd "$reports"
sha256sum "$current" "$previous" > binaries.sha256
export LANTERN_LIFECYCLE_BINARY="$current" LANTERN_BENCH_BINARY="$current"
unset LANTERN_LIFECYCLE_PREVIOUS LANTERN_BENCH_IDLE
unshare -Urnmpf --kill-child --mount-proc bash -e -s -- "$previous" <<'END'
ip link set lo up
ip link add lab type dummy
ip addr add 10.25.0.1/24 dev lab
ip link set lab multicast on up
status=0
for i in {1..20}; do
  timeout 4m ./bench -binary "$LANTERN_BENCH_BINARY" -out "run-$i.json" \
    -scenario-timeout 45s -poll-interval 5ms -discovery-timeout 10s \
    > /dev/null 2>"run-$i.err" || { echo "run $i failed" >&2; status=1; }
done
./trials -test.v -test.count=10 -test.timeout=10m \
  -test.run='^Test(LANRegressionRealDaemon|FetchShutdown|PushShutdown)$' \
  > recovery.log 2>&1 || status=1
LANTERN_LIFECYCLE_PREVIOUS="$1" LANTERN_LIFECYCLE_IDLE=1s \
  ./trials -test.v -test.count=3 -test.timeout=5m -test.run='^TestDeviceLifecycle$' \
  > upgrade.log 2>&1 || status=1
exit "$status"
END
