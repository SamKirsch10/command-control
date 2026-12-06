#!/usr/bin/env bash

if [[ -z "$1" ]]; then
    echo "expecting tag as argument!"
    exit 1
fi

git tag $1 && git push origin $1

