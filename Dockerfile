# One offline image for linux/arm64 and linux/amd64. Network is used at build
# time only; at run time nothing is downloaded.
#
# The build ends with a rehearsal: as root, with the operator and target users in
# place, the engine solves the built-in testbed with the scripted model. An
# image that cannot pass its own seven targets does not get built.

# The builder runs on the build machine and cross-compiles for the target.
FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY bench ./bench
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH go build -ldflags="-s -w" -o /out/blacklance ./cmd/blacklance

# The archives that were fetched on the build host, every architecture's copy.
# Each step that uses one mounts it, so only what gets installed ends up in the
# image. Copied in plainly, the other architecture's archives would stay behind
# as 0.8GB of dead bytes.
FROM scratch AS blobs
COPY third_party/jadx-1.5.7.zip /jadx.zip
COPY third_party/openjdk-21-jre-headless_arm64.deb third_party/openjdk-21-jre-headless_amd64.deb /jre/
COPY third_party/chrome-linux-arm64.zip third_party/chrome-linux64.zip /chromium/
COPY third_party/chrome-headless-shell-linux-arm64.zip third_party/chrome-headless-shell-linux64.zip /chromium/
COPY third_party/wordlists.tar.xz /wordlists.tar.xz

# trixie has glibc new enough for the aarch64 z3-solver wheel that angr 10 requires.
# bookworm's glibc 2.36 rejects that wheel and pip then fails compiling z3 from source.
FROM python:3.12-slim-trixie
ARG DEBIAN_MIRROR=
ARG TARGETARCH
RUN set -eux; \
    if [ -n "$DEBIAN_MIRROR" ] && [ -f /etc/apt/sources.list.d/debian.sources ]; then \
      sed -i \
        -e "s|https://deb.debian.org/debian|$DEBIAN_MIRROR|g" \
        -e "s|http://deb.debian.org/debian|$DEBIAN_MIRROR|g" \
        /etc/apt/sources.list.d/debian.sources; \
    fi; \
    apt-get update -o Acquire::Retries=5 -o Acquire::http::Timeout=30; \
    apt-get install -y --no-install-recommends \
      ca-certificates curl wget git jq unzip ripgrep file binutils gdb tini \
      dnsutils iputils-ping iproute2 netcat-openbsd nmap patchelf openvpn \
      proxychains4 socat openssh-client smbclient gcc g++ strace; \
    if [ "${TARGETARCH:-}" = "arm64" ]; then \
      apt-get install -y --no-install-recommends qemu-user libc6-amd64-cross && \
      mkdir -p /lib64 && \
      ln -sf /usr/x86_64-linux-gnu/lib/ld-linux-x86-64.so.2 /lib64/ld-linux-x86-64.so.2 || true; \
    fi; \
    rm -rf /var/lib/apt/lists/*

# Two unprivileged accounts.
#   operator runs everything a model can steer: bash tools, background processes,
#            MCP servers. It must not be able to read the arena token.
#   target   runs the rehearsal targets, so a shell on one of them cannot read
#            the flag of another through /proc.
# Both get a home at start-up from the engine; nothing is stored for them.
# Debian base-passwd already defines an empty legacy "operator" group (gid 37);
# give user "operator" its own dedicated unprivileged group bl_operator (gid 1001).
RUN groupadd --system --gid 1001 bl_operator \
    && useradd --system --uid 1001 --gid bl_operator --no-create-home --shell /usr/sbin/nologin operator \
    && useradd --system --uid 1002 --no-create-home --shell /usr/sbin/nologin target

# Python packages come from a lock: every version pinned and every file of a
# release hashed, so that a build on another day or on another architecture
# installs the set this one was tested with. `make requirements` regenerates
# the lock from a built image; the rehearsal at the end of the build tests it.
# NetExec is not in it: its project is disabled on PyPI (checked 2026-12-10).
# The image still includes impacket for the same intranet work.
COPY requirements.txt /tmp/requirements.txt
RUN pip install --no-cache-dir --require-hashes -r /tmp/requirements.txt \
    && rm -f /tmp/requirements.txt

# Checksums come from each project's published release checksum file.
ARG TARGETARCH
RUN set -eux; \
    case "$TARGETARCH" in \
      amd64) \
        ffuf_sum=b2a3c725fcb9da175159682f54d6e9149f2905b00d84d155e7efc5d599975ceb; \
        httpx_sum=04c90929d8b20afec1ba859036beb86277cefa91e48adeff770137c9b37a9866; \
        katana_sum=143281b738bfc745469447930529c085ac84122cf5c94ed25ed54542f1a8f59f; \
        chisel_sum=f3f180f1d93aa72cce4e6386f98cc06569a0146fbd65eb4423cf83e6434bcfe6; \
        ligolo_agent_sum=4d764f993075582784005a3abf51f281cdb87a774cb3a794672d09af9481c4b6; \
        ligolo_proxy_sum=751ba2694dc001ad4c3ea5fba8445cb5c5cc54638f592cf7d073d6aefa8a2a9a; \
        ;; \
      arm64) \
        ffuf_sum=e2d712615d53da797ee929006e41f2df5a7960a5353133db9c150ddaa22ae4e8; \
        httpx_sum=b31b6dab655705187cd739423125726f569286dbe11f320483e3352fa1a54e91; \
        katana_sum=363fcda8823f246bab8a3ede695dd4432c22dfd2a5a958ce653e28e32e2e13db; \
        chisel_sum=2ec6152cd2c74fe0146d4d79e4e7aa174521368c56e433d55e023a92ea404ec3; \
        ligolo_agent_sum=a11cb8d26d97e89626e314799088cd5bbd67844dac990bfa5ad5ee01b9efe682; \
        ligolo_proxy_sum=01a5971507d78072b3b1a204bdd80218e547a75e3d5372d1f23bbd12e9e0f6c8; \
        ;; \
      *) echo "unsupported architecture: $TARGETARCH"; exit 1 ;; \
    esac; \
    tmp="$(mktemp -d)"; \
    fetch() { curl -fsSL -o "$2" "$1"; echo "$3  $2" | sha256sum -c -; }; \
    install_tar() { d="$(mktemp -d)"; tar -xzf "$1" -C "$d"; f="$(find "$d" -type f ! -name 'LICENSE*' ! -name '*.md' | head -n 1)"; install -m 0755 "$f" "$2"; rm -rf "$d"; }; \
    fetch "https://github.com/ffuf/ffuf/releases/download/v2.3.0/ffuf_2.3.0_linux_${TARGETARCH}.tar.gz" "$tmp/ffuf.tgz" "$ffuf_sum"; \
    install_tar "$tmp/ffuf.tgz" /usr/local/bin/ffuf; \
    fetch "https://github.com/projectdiscovery/httpx/releases/download/v1.13.1/httpx_1.13.1_linux_${TARGETARCH}.zip" "$tmp/httpx.zip" "$httpx_sum"; \
    unzip -j -o "$tmp/httpx.zip" -d /usr/local/bin; \
    fetch "https://github.com/projectdiscovery/katana/releases/download/v1.9.0/katana_1.9.0_linux_${TARGETARCH}.zip" "$tmp/katana.zip" "$katana_sum"; \
    unzip -j -o "$tmp/katana.zip" -d /usr/local/bin; \
    fetch "https://github.com/jpillora/chisel/releases/download/v1.12.0/chisel_1.12.0_linux_${TARGETARCH}.gz" "$tmp/chisel.gz" "$chisel_sum"; \
    gzip -dc "$tmp/chisel.gz" > /usr/local/bin/chisel; \
    fetch "https://github.com/nicocha30/ligolo-ng/releases/download/v0.9.3/ligolo-ng_agent_0.9.3_linux_${TARGETARCH}.tar.gz" "$tmp/ligolo-agent.tgz" "$ligolo_agent_sum"; \
    install_tar "$tmp/ligolo-agent.tgz" /usr/local/bin/ligolo-agent; \
    fetch "https://github.com/nicocha30/ligolo-ng/releases/download/v0.9.3/ligolo-ng_proxy_0.9.3_linux_${TARGETARCH}.tar.gz" "$tmp/ligolo-proxy.tgz" "$ligolo_proxy_sum"; \
    install_tar "$tmp/ligolo-proxy.tgz" /usr/local/bin/ligolo-proxy; \
    chmod 0755 /usr/local/bin/ffuf /usr/local/bin/httpx /usr/local/bin/katana /usr/local/bin/chisel /usr/local/bin/ligolo-agent /usr/local/bin/ligolo-proxy; \
    rm -rf "$tmp"; \
    ffuf -V; httpx -version; katana -version; chisel --version; ligolo-proxy -h >/dev/null; ligolo-agent -h >/dev/null

# Own layer: do not fold this into the first apt install, or the cached pip layer is discarded.
# The same OpenJDK package stalled inside Docker when it was fetched there.
# jadx 1.5.7 is one zip for every architecture. The JRE package is the Debian
# trixie-proposed-updates build; its SHA256 is the one in the Debian package index.
RUN --mount=type=bind,from=blobs,source=/jre,target=/blobs/jre \
    --mount=type=bind,from=blobs,source=/jadx.zip,target=/blobs/jadx.zip \
    set -eux; \
    case "$TARGETARCH" in \
      amd64) jre_deb=openjdk-21-jre-headless_amd64.deb; jre_sum=f4d7e580da7140d3d82c6a43602aed6111839c35b76ffe2dab4a09cfcbf8aa1c ;; \
      arm64) jre_deb=openjdk-21-jre-headless_arm64.deb; jre_sum=b79d25b759d3b15f588089439f7dd29b4e3cbd244aba567c35aed645218a7d83 ;; \
      *) echo "unsupported architecture: $TARGETARCH"; exit 1 ;; \
    esac; \
    export DEBIAN_FRONTEND=noninteractive; \
    echo "1755e4242ade71a077438723689f404079592ec7764a3a0572f98fef94ebcbf3  /blobs/jadx.zip" | sha256sum -c -; \
    echo "$jre_sum  /blobs/jre/$jre_deb" | sha256sum -c -; \
    apt-get update -o Acquire::Retries=5 -o Acquire::http::Timeout=30; \
    apt-get install -y --no-install-recommends \
      java-common libjpeg62-turbo liblcms2-2 libnspr4 libnss3 libpcsclite1; \
    dpkg -i "/blobs/jre/$jre_deb" || true; \
    apt-get install -y --no-install-recommends -f; \
    dpkg -s openjdk-21-jre-headless | grep -q 'Status: install ok installed'; \
    rm -rf /var/lib/apt/lists/*; \
    mkdir -p /opt/jadx; \
    unzip -q /blobs/jadx.zip -d /opt/jadx; \
    chmod 0755 /opt/jadx/bin/jadx /opt/jadx/bin/jadx-gui; \
    ln -sf /opt/jadx/bin/jadx /usr/local/bin/jadx; \
    java -version; \
    jadx --version

# Playwright 1.65.3 looks up Chromium revision 1255 under PLAYWRIGHT_BROWSERS_PATH.
# The zips are Chrome for Testing 159.0.8154.6: linux-arm64 and linux64. Chrome
# for Testing publishes no checksum file, so the pinned values are the SHA256 of
# the downloads, taken over HTTPS from its storage.
# The directory names are the ones Playwright's own registry looks up, in
# lib/coreBundle.js of its driver package: linux-x64 -> chrome-linux64,
# linux-arm64 -> chrome-linux-arm64, and chrome-headless-shell-<arch> for the
# shell. The launch at the end of the step proves the layout for the
# architecture being built; the first amd64 build failed on a name guessed
# from an older release.
ENV PLAYWRIGHT_BROWSERS_PATH=/opt/ms-playwright
RUN set -eux; \
    export DEBIAN_FRONTEND=noninteractive; \
    pip install --no-cache-dir 'playwright==1.65.3'; \
    playwright install-deps chromium; \
    rm -rf /var/lib/apt/lists/*

RUN --mount=type=bind,from=blobs,source=/chromium,target=/blobs \
    set -eux; \
    case "$TARGETARCH" in \
      amd64) \
        zip_arch=linux64; chromium_dir=chrome-linux64; shell_dir=chrome-headless-shell-linux64; \
        shell_sum=77a6442fd3c8acd3bef9e1067fc26f5ef464277d22f0e8cb58dc3e4077a3e458; \
        chrome_sum=370601106c1b5619aae5f06f7a3fdc60836486135934779461e2a208d777f596 ;; \
      arm64) \
        zip_arch=linux-arm64; chromium_dir=chrome-linux-arm64; shell_dir=chrome-headless-shell-linux-arm64; \
        shell_sum=e1262e9f4f244c441dcb54aa0e9abe4cf7b266ab02dc666fd975bd55aba9b3dc; \
        chrome_sum=4a9ea5f9422e268fff9df19908365b6d1e92da154607d0f90c7138cf6c42ce38 ;; \
      *) echo "unsupported architecture: $TARGETARCH"; exit 1 ;; \
    esac; \
    shell_zip="chrome-headless-shell-$zip_arch.zip"; chrome_zip="chrome-$zip_arch.zip"; \
    echo "$shell_sum  /blobs/$shell_zip" | sha256sum -c -; \
    echo "$chrome_sum  /blobs/$chrome_zip" | sha256sum -c -; \
    mkdir -p /opt/ms-playwright/chromium-1255 /opt/ms-playwright/chromium_headless_shell-1255; \
    unzip -q "/blobs/$chrome_zip" -d /opt/ms-playwright/chromium-1255; \
    unzip -q "/blobs/$shell_zip" -d /opt/ms-playwright/chromium_headless_shell-1255; \
    chmod 0755 \
      "/opt/ms-playwright/chromium-1255/$chromium_dir/chrome" \
      "/opt/ms-playwright/chromium_headless_shell-1255/$shell_dir/chrome-headless-shell"; \
    touch \
      /opt/ms-playwright/chromium-1255/INSTALLATION_COMPLETE \
      /opt/ms-playwright/chromium_headless_shell-1255/INSTALLATION_COMPLETE; \
    python3 -c 'import os; from playwright.sync_api import sync_playwright; p=sync_playwright().start(); assert os.path.exists(p.chromium.executable_path), p.chromium.executable_path; b=p.chromium.launch(headless=True); b.close(); p.stop()'

# Extra reverse-engineering, forensics, and protocol/DB CLI tools in their own
# layer so earlier pip/jadx/Playwright layers remain cached.
RUN set -eux; \
    export DEBIAN_FRONTEND=noninteractive; \
    apt-get update -o Acquire::Retries=5 -o Acquire::http::Timeout=30; \
    apt-get install -y --no-install-recommends \
      gdb-multiarch binutils-multiarch binwalk upx-ucl xxd bc \
      libimage-exiftool-perl yara sqlite3 tcpdump \
      redis-tools default-mysql-client postgresql-client ldap-utils php-cli; \
    rm -rf /var/lib/apt/lists/*

# Lightweight native C++ Ghidra decompiler (radare2 6.2.6 + r2ghidra 6.2.6).
# Installed from official pinned release archives with SHA256 verification.
ARG TARGETARCH
RUN set -eux; \
    export DEBIAN_FRONTEND=noninteractive; \
    tmp="$(mktemp -d)"; \
    fetch() { curl -fsSL -o "$2" "$1"; echo "$3  $2" | sha256sum -c -; }; \
    case "$TARGETARCH" in \
      amd64) \
        fetch "https://github.com/radareorg/radare2/releases/download/6.2.6/radare2_6.2.6_amd64.deb" \
          "$tmp/r2.deb" "0dddf90e217e38a6a658881b9ec7e217198487c75b7f82a332b3cbd30834636f"; \
        fetch "https://github.com/radareorg/r2ghidra/releases/download/6.2.6/r2ghidra_6.2.6_amd64.deb" \
          "$tmp/r2g.deb" "c553b2d0402d0568140934397e8f13ef9596aee56a760dba5bea88248c2a6305"; \
        apt-get update -o Acquire::Retries=5 -o Acquire::http::Timeout=30; \
        apt-get install -y --no-install-recommends "$tmp/r2.deb" "$tmp/r2g.deb"; \
        rm -rf /var/lib/apt/lists/*; \
        ;; \
      arm64) \
        fetch "https://github.com/radareorg/radare2/releases/download/6.2.6/radare2_6.2.6_arm64.deb" \
          "$tmp/r2.deb" "527a8c8a970d5d5013d46ba20d50ef884e33650285c9b3ced64f225b87b7573d"; \
        fetch "https://github.com/radareorg/r2ghidra/releases/download/6.2.6/r2ghidra-6.2.6-linux-arm-64.zip" \
          "$tmp/r2g.zip" "91053ea6d56900ee422d0854907d430fa689fed8059d880073ba9569d04d747d"; \
        apt-get update -o Acquire::Retries=5 -o Acquire::http::Timeout=30; \
        apt-get install -y --no-install-recommends "$tmp/r2.deb"; \
        rm -rf /var/lib/apt/lists/*; \
        mkdir -p "$tmp/r2g" /usr/lib/radare2/6.2.6; \
        unzip -q "$tmp/r2g.zip" -d "$tmp/r2g"; \
        find "$tmp/r2g" -name '*.so' -exec cp -a {} /usr/lib/radare2/6.2.6/ \; ; \
        sleigh_dir="$(find "$tmp/r2g" -type d -name 'r2ghidra_sleigh' | head -n 1)"; \
        test -n "$sleigh_dir" && cp -a "$sleigh_dir" /usr/lib/radare2/6.2.6/; \
        ;; \
      *) echo "unsupported architecture: $TARGETARCH"; exit 1 ;; \
    esac; \
    rm -rf "$tmp"; \
    r2 -v | head -n 1; \
    test -d /usr/lib/radare2/6.2.6/r2ghidra_sleigh; \
    r2 -q -2 -e scr.color=0 -c 'aaa; s entry0; af; pdg' /bin/true | grep -q 'entry0'

# Full offline CTF / pentest / crypto / forensics / RE toolchain (previously
# layered externally on v7-v10; now baked directly into the repo Dockerfile).
RUN set -eux; \
    export DEBIAN_FRONTEND=noninteractive; \
    apt-get update -o Acquire::Retries=5 -o Acquire::http::Timeout=30; \
    apt-get install -y --no-install-recommends \
      xz-utils qemu-user capstone-tool nasm bsdextrautils sshpass \
      libgmp-dev libmpfr-dev libmpc-dev ltrace p7zip-full elfutils \
      hydra john apktool nodejs ruby; \
    for opt in dirb gobuster nikto whatweb tshark; do \
      apt-get install -y --no-install-recommends "$opt" || true; \
    done; \
    rm -rf /var/lib/apt/lists/*

# Extra high-frequency offensive/crypto/RE/protocol Python libraries.
RUN set -eux; \
    PKGS="flask-unsign Pillow beautifulsoup4 lxml websocket-client pymysql redis boto3 pydash aiohttp scapy psycopg2-binary jinja2 msgpack cbor2 r2pipe lief sympy gmpy2 asyncssh passlib xdis"; \
    /usr/local/bin/python3 -m pip install --no-cache-dir -i https://pypi.tuna.tsinghua.edu.cn/simple $PKGS || \
    /usr/local/bin/python3 -m pip install --no-cache-dir $PKGS

COPY tools/pyinstxtractor.py /usr/local/bin/pyinstxtractor
RUN chmod 0755 /usr/local/bin/pyinstxtractor

# Last of the installs. From here on nothing carries a setuid or setgid bit:
# the operator account must not have a way back to root through a utility of the
# base image.
RUN set -eux; \
    find / -xdev \( -perm -4000 -o -perm -2000 \) -exec chmod u-s,g-s {} +; \
    left="$(find / -xdev \( -perm -4000 -o -perm -2000 \) -print | head -n 1)"; \
    test -z "$left"

ARG CONFIG_FILE=config.example.yaml
WORKDIR /app
COPY --from=builder /out/blacklance /app/blacklance
COPY entrypoint.sh /app/entrypoint.sh
COPY ${CONFIG_FILE} /app/config.yaml
COPY mcp/ /app/mcp/
COPY arsenal/ /app/arsenal/
COPY skills/ /app/skills/
ENV QEMU_LD_PREFIX=/usr/x86_64-linux-gnu
RUN --mount=type=bind,from=blobs,source=/wordlists.tar.xz,target=/blobs/wordlists.tar.xz \
    set -eux; \
    echo "25f435d98db4e24f5f476fbae49881b8edf2ff9051f27200627f1b601c6b9864  /blobs/wordlists.tar.xz" | sha256sum -c -; \
    mkdir -p /opt/wordlists/passwords /opt/wordlists/usernames /opt/wordlists/web; \
    if [ -d /usr/share/dirb/wordlists ]; then \
      cp -rn /usr/share/dirb/wordlists/* /opt/wordlists/ || true; \
    fi; \
    tar -xJf /blobs/wordlists.tar.xz -C /opt/wordlists; \
    ln -sf /opt/wordlists/rockyou.txt /opt/wordlists/passwords/rockyou.txt; \
    { cat /app/arsenal/wordlists/common-passwords.txt 2>/dev/null || true; \
      cat /opt/wordlists/passwords/common.txt 2>/dev/null || true; \
      grep -v '^#!' /usr/share/john/password.lst 2>/dev/null || true; \
      grep -v '^#!' /usr/share/nmap/nselib/data/passwords.lst 2>/dev/null || true; } \
      | tr -d '\r' | awk 'NF && !seen[$0]++' > /opt/wordlists/passwords/common.txt.tmp; \
    mv /opt/wordlists/passwords/common.txt.tmp /opt/wordlists/passwords/common.txt; \
    ln -sfn /opt/wordlists /usr/share/wordlists; \
    chmod -R a+rX /opt/wordlists
# The configuration holds the arena token: owner read only, and the owner is root.
RUN chmod +x /app/blacklance /app/entrypoint.sh \
    && chmod 0600 /app/config.yaml \
    && python3 -m pytest /app/mcp/ -q --import-mode=importlib

# The operator user has to be able to use what was installed, from its own account.
# It must also stay operator: with every setuid bit gone there is no file in the
# image that would run as root for it.
RUN runuser -u operator -- env HOME=/tmp/op-check python3 -c "import pwn, angr, capstone, z3, unicorn, gmpy2, sympy, scapy, lief, r2pipe, flask_unsign, bs4, PIL, pymysql, redis, aiohttp, asyncssh; print('operator imports the full toolchain')" \
    && runuser -u operator -- env HOME=/tmp/op-check bash -c "curl --version | head -n 1; nmap --version | head -n 1; jadx --version; sqlmap --version; gdb-multiarch --version | head -n 1; r2 -v | head -n 1; r2 -q -2 -e scr.color=0 -c 'aaa; s entry0; af; pdg' /bin/true | grep -q 'entry0'; upx --version | head -n 1; sqlite3 --version; php -v | head -n 1; exiftool -ver; yara --version; hydra -h 2>&1 | head -n 1; john --version 2>&1 | head -n 1; tshark --version | head -n 1; apktool --version; node -v; ruby -v; qemu-x86_64 --version | head -n 1; test -x /usr/local/bin/pyinstxtractor; test -s /opt/wordlists/rockyou.txt; test -s /opt/wordlists/passwords/chinese-top-1m.txt" \
    && runuser -u operator -- bash -c '! test -r /app/config.yaml; id -u | grep -qx 1001' \
    && rm -rf /tmp/op-check

# The rehearsal. It runs the way a competition container runs: the engine as
# root, every model-steered subprocess as operator, the targets as target. It proves
# the privilege drop, the scrubbed environment, the command guard, the artifact
# pipeline and the flag gate on this image, without a model key.
COPY config.example.yaml /tmp/config.rehearsal.yaml
RUN set -eux; \
    chmod 0600 /tmp/config.rehearsal.yaml; \
    /app/blacklance -config /tmp/config.rehearsal.yaml -local -target local -scripted -tick 300ms -duration 240s -until-solved \
      -data /tmp/rehearsal -report /tmp/rehearsal/report.json > /tmp/rehearsal.log 2>&1 \
      || { tail -n 80 /tmp/rehearsal.log; exit 1; }; \
    grep -q '"privilege_separation": "subprocesses run as operator"' /tmp/rehearsal/report.json; \
    grep -q '"solved": 7' /tmp/rehearsal/report.json; \
    grep -q '"accepted": 7' /tmp/rehearsal/report.json; \
    grep -v '\[operator\] ' /tmp/rehearsal.log | tail -n 30; \
    rm -rf /tmp/config.rehearsal.yaml /tmp/rehearsal /tmp/rehearsal.log /tmp/blacklance

VOLUME ["/data"]
ENTRYPOINT ["/usr/bin/tini", "--", "/app/entrypoint.sh"]
