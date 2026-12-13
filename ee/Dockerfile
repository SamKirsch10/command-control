# The default command-control execution environment (D-028, D-039):
# ansible-core with OpenSSH and sshpass. Build your own on top of it to add
# collections and Python packages:
#
#   FROM ghcr.io/samkirsch10/command-control-ee:latest
#   USER 0
#   RUN ansible-galaxy collection install -p /usr/share/ansible/collections community.proxmox
#   USER 10001:0
#
# Install collections into a system path like that one: the container runs as
# the worker's user, so a collection under /root/.ansible isn't found.
#
# Build it from the repo root so LICENSE and NOTICE are in the context:
#
#   docker build -f ee/Dockerfile .
FROM python:3.13-slim-bookworm

ARG ANSIBLE_CORE_VERSION=2.22.0
ARG REQUESTS_VERSION=2.32.3

RUN apt-get update \
 && apt-get install -y --no-install-recommends openssh-client sshpass git rsync tini \
 && rm -rf /var/lib/apt/lists/* \
 # requests is what most inventory plugins and cloud modules need.
 && pip install --no-cache-dir "ansible-core==${ANSIBLE_CORE_VERSION}" "requests==${REQUESTS_VERSION}" \
 && mkdir -p /runner && chgrp 0 /runner && chmod 2775 /runner \
 # Workers run the container as their own UID with group 0; let the
 # entrypoint add that UID to /etc/passwd, which OpenSSH requires.
 && chmod g=u /etc/passwd

LABEL org.opencontainers.image.licenses="Apache-2.0"
COPY LICENSE NOTICE /usr/share/doc/command-control-ee/
COPY ee/entrypoint.sh /usr/local/bin/entrypoint.sh
ENV HOME=/runner/home ANSIBLE_HOME=/runner/home/.ansible
USER 10001:0
WORKDIR /runner/project
ENTRYPOINT ["tini", "--", "/usr/local/bin/entrypoint.sh"]
CMD ["ansible-playbook", "--version"]
