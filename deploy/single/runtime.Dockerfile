# Isolated compiler only. Nothing from the base OS is installed on the server.
FROM debian:bullseye-slim@sha256:e5b6442dd2e9684cf5e87d8338b5968f3b348636fc0be6d7850a381e3731a2bd
RUN echo 'deb http://deb.debian.org/debian bullseye main' > /etc/apt/sources.list \
 && apt-get update -qq \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
    --allow-downgrades libc6=2.31-13+deb11u11 gcc make libc6-dev bzip2 zlib1g-dev \
 && rm -rf /var/lib/apt/lists/*
