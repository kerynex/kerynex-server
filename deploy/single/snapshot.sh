#!/usr/bin/env bash
# Pack an OFFLINE data tree or recover to a new directory only.
set -euo pipefail
# Use the system sync utility even if the service directory comes first.
export PATH=/usr/bin:/bin
umask 077
[[ $# == 4 ]] || { echo 'Usage: snapshot.sh pack OFFLINE_ROOT ARCHIVE RECIPIENT | unpack NEW_ROOT ARCHIVE IDENTITY' >&2; exit 2; }
mode=$1 root=$2 archive=$3 key=$4
[[ $root == /* && $archive == /* ]]
age=/opt/kerynex/runtime/age
[[ -x $age ]]
case "$mode" in
    pack)
        [[ ! -e $archive && ! -L $archive && ! -e $archive.sha256 && ! -L $archive.sha256 && $key =~ ^age1[a-z0-9]+$ ]]
        paths=(etc/kerynex var/lib/kxpg var/lib/kxnats)
        if [[ -f $root/etc/kerynex/rustfs.env ]]; then paths+=(var/lib/kxstore); fi
        [[ -s $root/etc/kerynex/server.yaml && -s $root/var/lib/kxpg/data/PG_VERSION && ! -e $root/var/lib/kxpg/data/postmaster.pid ]]
        for p in "${paths[@]}"; do
            [[ -d $root/$p && ! -L $root/$p ]]
            [[ -z $(find "$root/$p" -type l -print -quit) ]] || exit 1
        done
        tmp=$(mktemp "$archive.partial.XXXXXXXX")
        trap 'rm -f -- "$tmp"' EXIT
        tar -C "$root" --numeric-owner -cf - "${paths[@]}" | gzip -1 | "$age" -r "$key" >"$tmp"
        sync -f "$tmp"
        ln -T "$tmp" "$archive"
        sha256sum "$archive" | cut -d' ' -f1 >"$archive.sha256"
        sync -f "$archive.sha256"
        ;;
    unpack)
        [[ ! -e $root && ! -L $root && -s $key && -s $archive && -s $archive.sha256 ]]
        [[ $(sha256sum "$archive" | cut -d' ' -f1) == "$(cat "$archive.sha256")" ]]
        tmp=$(mktemp -d "$root.partial.XXXXXXXX")
        trap 'rm -rf -- "$tmp"' EXIT
        "$age" -d -i "$key" "$archive" | gzip -dc | tar --numeric-owner -xpf - -C "$tmp"
        [[ -s $tmp/var/lib/kxpg/data/PG_VERSION && -s $tmp/etc/kerynex/server.yaml && -d $tmp/var/lib/kxnats ]]
        if [[ -f $tmp/etc/kerynex/rustfs.env ]]; then [[ -d $tmp/var/lib/kxstore ]]; fi
        mv -T "$tmp" "$root"
        trap - EXIT
        ;;
    *) exit 2 ;;
esac
