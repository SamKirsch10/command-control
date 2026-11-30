#!/bin/sh
# Give an arbitrary UID a passwd entry (OpenSSH refuses to run without one).
if ! whoami >/dev/null 2>&1 && [ -w /etc/passwd ]; then
  echo "runner:x:$(id -u):0:command-control runner:${HOME:-/runner/home}:/bin/sh" >> /etc/passwd
fi
mkdir -p "${HOME:-/runner/home}" 2>/dev/null
exec "$@"
