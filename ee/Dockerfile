# The default command-control execution environment (D-028, D-039):
# ansible-core with OpenSSH and sshpass. Build your own on top of it to add
# collections and Python packages:
#
#   FROM ghcr.io/samkirsch10/command-control-ee:latest
#   RUN ansible-galaxy collection install community.general
FROM python:3.13-slim-bookworm

ARG ANSIBLE_CORE_VERSION=2.22.0

RUN apt-get update \
 && apt-get install -y --no-install-recommends openssh-client sshpass git rsync tini \
 && rm -rf /var/lib/apt/lists/* \
 && pip install --no-cache-dir "ansible-core==${ANSIBLE_CORE_VERSION}" \
 && mkdir -p /runner && chgrp 0 /runner && chmod 2775 /runner \
 # Workers run the container as their own UID with group 0; let the
 # entrypoint add that UID to /etc/passwd, which OpenSSH requires.
 && chmod g=u /etc/passwd

COPY entrypoint.sh /usr/local/bin/entrypoint.sh
ENV HOME=/runner/home ANSIBLE_HOME=/runner/home/.ansible
WORKDIR /runner/project
ENTRYPOINT ["tini", "--", "/usr/local/bin/entrypoint.sh"]
CMD ["ansible-playbook", "--version"]
