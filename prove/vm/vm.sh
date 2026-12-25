set -u
export DEBIAN_FRONTEND=noninteractive
sudo apt-get install -y -q jq xfsprogs e2fsprogs >/dev/null 2>&1 || { sudo apt-get update -q >/dev/null; sudo apt-get install -y -q jq xfsprogs; }
cd prove/vm; mkdir -p ../../out
sudo env HOME=/root PATH="$PATH" MINUTES=${MINUTES:-44} unshare -nm python3 disks.py ../../hw-old ../../hw-new 2>&1 | tee ../../out/vm.log; code=${PIPESTATUS[0]}
sudo cp -f samples.jsonl incident-*.json rules-*.json hub-*.log ../../out/; sudo chmod -R a+rX ../../out
exit $code
