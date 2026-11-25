FROM debian:bookworm-slim@sha256:734a72b3d6142a71993b4bc580ca01d8ca687f77a2c422d96a961d3376b179bc AS download

# saint passes the host's exact Claude version and the sha512 the npm registry
# publishes for that version's native Linux package. The tarball must match it
# before anything is unpacked.
ARG CLAUDE_VERSION
ARG CLAUDE_SHA512

RUN test -n "$CLAUDE_VERSION" && test -n "$CLAUDE_SHA512" \
    && apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl \
    && case "$(dpkg --print-architecture)" in \
        arm64) arch=arm64 ;; \
        amd64) arch=x64 ;; \
        *) exit 1 ;; \
    esac \
    && curl -fsSL "https://registry.npmjs.org/@anthropic-ai/claude-code-linux-${arch}/-/claude-code-linux-${arch}-${CLAUDE_VERSION}.tgz" -o /tmp/claude.tgz \
    && printf '%s  /tmp/claude.tgz\n' "$CLAUDE_SHA512" | sha512sum -c - \
    && mkdir -p /out \
    && tar -xzf /tmp/claude.tgz -C /out --strip-components=1 package/claude

FROM debian:bookworm-slim@sha256:734a72b3d6142a71993b4bc580ca01d8ca687f77a2c422d96a961d3376b179bc

ARG CLAUDE_VERSION

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl git openssh-client ripgrep less python3 tmux \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --create-home --shell /bin/bash agent

COPY --from=download /out/claude /usr/local/bin/claude

RUN test "$(/usr/local/bin/claude --version)" = "${CLAUDE_VERSION} (Claude Code)"

# The root-owned binary is pinned at build time to the host's version, so the
# agent must not replace it at runtime. DISABLE_UPDATES blocks every update
# path, not just the background check: an agent that can fetch and execute new
# code inside its own sandbox is a supply-chain route into the guest, and it
# silently undoes the pin.
ENV DISABLE_UPDATES=1

USER agent
WORKDIR /home/agent
