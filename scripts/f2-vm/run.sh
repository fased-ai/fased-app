#!/usr/bin/env bash
# Fedora x86-64 lab only. Supply the verified Paper pair folder.
set -euo pipefail
export LC_ALL=C
[[ $EUID != 0 && $# == 1 && -c /dev/kvm ]]
pair=$(realpath "$1")
rev=${KERNEL_RELEASE:-$(uname -r)}
export GUEST_KERNEL=/boot/vmlinuz-$rev
[[ -r $GUEST_KERNEL ]]
cd "$(dirname "$0")/../.."
src=$PWD/scripts/f2-vm
d=$(mktemp -d /tmp/f2-vm-XXXXXXXX)
replica=""
trap 'rm -rf -- "$d" "$replica"' EXIT
replica=$(mktemp -d "$HOME/.cache/f2-disk-XXXXXXXX")
export REPLICA_DIR="$replica"
cp "$src/seed.go.in" "$d/seed.go"
cp "$src/socket.go.in" "$d/socket.go"
printf '{"Replace":{"%s/internal/core/seed_paper_qa_test.go":"%s/seed.go","%s/internal/custody/socket_paper_qa_test.go":"%s/socket.go"}}' "$PWD" "$d" "$PWD" "$d" > "$d/overlay.json"
export GOPROXY=off GOSUMDB=off GOMAXPROCS=3
for p in custody core;do go test -c -mod=readonly -overlay="$d/overlay.json" -o "$d/$p.test" ./internal/$p; done
cd "$d"
mkdir -p fs/{usr/lib64,bin,dev,proc,sys,tmp,etc,mirror}
ln -s usr/lib64 fs/lib64
ln -s bin/bash fs/sh
ln -s bash fs/bin/sh
printf 'test:x:1000:1000:Paper:/tmp:/bin/bash\n' >fs/etc/passwd
printf 'test:x:1000:\n' >fs/etc/group
for u in ip bash stty insmod mount sleep python3 setpriv; do cp -L /usr/bin/$u fs/bin/; done
(cd /usr/lib64; find python3.15 -type f \( -name '*.py' -o -name '*.so' \) ! -path '*/site-packages/*' ! -path '*/test/*' -print0 | tar cf - --null -T - )|tar xf - -C fs/usr/lib64
ln -s ../bin fs/usr/bin
cp /usr/lib64/libresolv.so.2 fs/lib64/
for x in fs/bin/* fs/lib64/python3.15/lib-dynload/*.so;do ldd "$x"; done | awk '/=> \//{print $3} /^\s*\/lib64\//{print $1}'| sort -u |xargs -r cp -L -t fs/lib64/
cp -L /lib64/ld-linux-x86-64.so.2 fs/lib64/
for m in $(modprobe -S "$rev" --show-depends virtio_net|awk '{print $2}');do xz -dc "$m" >fs/$(basename "$m" .xz);done
# The authority has no Paper binaries, signer, peer network or replica mounts.
cp "$src"/{init,evidence.py} fs/
chmod 0700 fs/init
if [[ ${F2_TOTAL_LOSS:-0} == 1 ]]; then
    cp "$src/salvage.py" fs/
    (cd fs; find . -print0 | cpio -o -0 -H newc --owner=1000:1000 >../salvage-initrd)
fi
cp "$src/authority.py" fs/
chmod 0700 fs/init
(cd fs; find . -print0 | cpio -o -0 -H newc --owner=1000:1000 >../witness-initrd)
cp "$pair"/{supervisor,primary,rollback,SHA256SUMS} fs/
(cd fs;sha256sum -c SHA256SUMS)
cp core.test custody.test fs/
chmod 0500 fs/{primary,rollback,supervisor}

cp "$src"/{heartbeat.py,exercise.py} fs/
(cd fs; find . -print0|cpio -o -0 -H newc --owner=1000:1000 >../initrd)
ls -lh initrd
if [[ ${F2_TOTAL_LOSS:-0} == 1 ]]; then
    python3 -Bu "$src/total_loss.py"
else
    python3 -Bu "$src/watchdog.py"
fi
