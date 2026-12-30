FROM spydemon/claude:1.0

# SSH client so that Claude can connect to the other dev containers, the tools the
# GitHub App token script relies on, and Python for the scripts Claude runs while working.
RUN apt-get update \
    && apt-get install -y --no-install-recommends openssh-client openssl jq curl python3 \
    && rm -rf /var/lib/apt/lists/*

# Gitleaks, required by the pre-commit hook to block commits containing secrets.
# The archive is checked against the checksum published with the release.
ARG GITLEAKS_VERSION=8.30.1
ARG GITLEAKS_SHA256_X64=551f6fc83ea457d62a0d98237cbad105af8d557003051f41f3e7ca7b3f2470eb
ARG GITLEAKS_SHA256_ARM64=e4a487ee7ccd7d3a7f7ec08657610aa3606637dab924210b3aee62570fb4b080
ARG TARGETARCH
RUN set -e; \
    case "$TARGETARCH" in \
        amd64) arch=x64; sha256="$GITLEAKS_SHA256_X64" ;; \
        arm64) arch=arm64; sha256="$GITLEAKS_SHA256_ARM64" ;; \
        *) echo "Unsupported architecture: $TARGETARCH" >&2; exit 1 ;; \
    esac; \
    archive="gitleaks_${GITLEAKS_VERSION}_linux_${arch}.tar.gz"; \
    curl -fsSL -o "/tmp/$archive" "https://github.com/gitleaks/gitleaks/releases/download/v${GITLEAKS_VERSION}/$archive"; \
    echo "$sha256  /tmp/$archive" | sha256sum -c -; \
    tar -xzf "/tmp/$archive" -C /usr/local/bin gitleaks; \
    rm "/tmp/$archive"; \
    gitleaks version

# GitHub CLI, used to work with pull requests, issues and releases on the repository.
# The archive is checked against the checksum published with the release. The binary goes
# to /opt/gh, and /usr/local/bin/gh is a wrapper that authenticates it as the GitHub App.
ARG GH_VERSION=2.108.0
ARG GH_SHA256_AMD64=09e70fd99387e52be0194131aafbac111d3404970ccc0a936f77654bba5f691e
ARG GH_SHA256_ARM64=46bb1b078dc84ce817b6a14dc1eeb3e1d7c7e6c16f61a84b73ed8a2f4466df02
RUN set -e; \
    case "$TARGETARCH" in \
        amd64) sha256="$GH_SHA256_AMD64" ;; \
        arm64) sha256="$GH_SHA256_ARM64" ;; \
        *) echo "Unsupported architecture: $TARGETARCH" >&2; exit 1 ;; \
    esac; \
    name="gh_${GH_VERSION}_linux_${TARGETARCH}"; \
    curl -fsSL -o "/tmp/$name.tar.gz" "https://github.com/cli/cli/releases/download/v${GH_VERSION}/$name.tar.gz"; \
    echo "$sha256  /tmp/$name.tar.gz" | sha256sum -c -; \
    mkdir -p /opt/gh/bin; \
    tar -xzf "/tmp/$name.tar.gz" -C /opt/gh/bin --strip-components=2 "$name/bin/gh"; \
    rm "/tmp/$name.tar.gz"; \
    /opt/gh/bin/gh --version

COPY entrypoint.sh /usr/local/bin/entrypoint-ssh.sh
COPY github-app-token.sh /usr/local/bin/github-app-token
COPY gh-wrapper.sh /usr/local/bin/gh
RUN chmod +x /usr/local/bin/entrypoint-ssh.sh /usr/local/bin/github-app-token /usr/local/bin/gh

# Overriding ENTRYPOINT resets the CMD inherited from the base image, so both are restated.
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/entrypoint-ssh.sh"]
CMD ["sleep", "infinity"]
