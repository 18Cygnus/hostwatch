set -euo pipefail
for n in 1 2 3; do gunzip -c prove/t$n.gz > /tmp/t$n.txt; done
case $1 in
alert) go test -count=1 -timeout 50m -run L2_02_TheEngineFollows ./internal/alert -args -oracle /tmp/t1.txt,/tmp/t3.txt ;;
alertfail) python3 prove/hook.py; go test -count=1 -timeout 50m -run L2_02_TheEngineFollows ./internal/alert -args -oracle /tmp/t2.txt ;;
disk) python3 prove/hook.py; python3 prove/disk.py; go test -count=1 -timeout 50m -run L2_02_TheEngineFollows ./internal/alert -args -oracle /tmp/t1.txt,/tmp/t2.txt,/tmp/t3.txt ;;
api) python3 prove/hook.py; cp prove/oracle_api_test.go.txt internal/api/zz_l3_oracle_test.go; ZZ_TRACES=/tmp/t1.txt,/tmp/t2.txt,/tmp/t3.txt go test -count=1 -v -timeout 60m -run TestZZL2TheHub ./internal/api | tail -40 ;;
esac
