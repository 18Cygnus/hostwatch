set -uo pipefail
mkdir -p out
ZZ_SEED=$1 ZZ_RUNS=1000000 ZZ_FOR=$2 go test -count=1 -v -timeout 170m -run TestZZL8Fuzz ./internal/alert > out/fuzz.log 2>&1; code=$?
grep "SEED\|done\|KIND" out/fuzz.log | cut -c1-300 | tail -80
exit $code
