/**
 * The shell snippet that sets RUNTIME to the remote daemon's node or bun.
 * Mirrored byte for byte by server-go/internal/remotehosts/daemon.go
 * (findRuntime; TestFindRuntimeMatchesNode checks it).
 *
 * The daemon is started with `sh -lc`, and a login `sh` (dash, or bash in
 * POSIX mode) reads /etc/profile and ~/.profile only: a node put on PATH by
 * .bashrc/.zshrc (nvm, fnm, …) or by .bash_profile/.zprofile (Homebrew on
 * Linux, a hand-set PATH) was invisible, and the host was reported as having
 * no runtime although Bash in it ran node fine (Discord: soulz). So, in order:
 * - PATH as the login sh sees it (node, Debian's old `nodejs`, bun);
 * - the usual install places (for nvm/fnm/asdf/mise the newest-sorting
 *   version comes last and wins);
 * - the user's own shell, interactive and then interactive-login, asked to
 *   RUN node and print process.execPath: `command -v node` answered "node"
 *   for a lazy-loading nvm function or an alias and was thrown away, and a
 *   version-manager shim may not run outside that shell. The marker skips
 *   whatever the rc files print first.
 *
 * Quoting: no backslashes, and only single quotes the outer shq() can wrap,
 * so the snippet survives a fish or zsh login shell on the far side.
 */
export const FIND_RUNTIME = `RUNTIME=$(command -v node || command -v nodejs || command -v bun); if [ -z "$RUNTIME" ]; then for c in "$HOME"/.cache/astra-app/node/bin/node /usr/local/bin/node /opt/homebrew/bin/node /home/linuxbrew/.linuxbrew/bin/node /snap/bin/node "$HOME"/.linuxbrew/bin/node "$HOME"/.local/bin/node "$HOME"/n/bin/node "$HOME"/.volta/bin/node "$HOME"/.bun/bin/bun "$HOME"/.nodenv/shims/node "$HOME"/.asdf/shims/node "$HOME"/.local/share/mise/shims/node "$HOME"/.asdf/installs/nodejs/*/bin/node "$HOME"/.local/share/mise/installs/node/*/bin/node "$HOME"/.local/share/fnm/node-versions/*/installation/bin/node "$HOME"/.fnm/node-versions/*/installation/bin/node "$HOME"/.config/nvm/versions/node/*/bin/node "$HOME"/.nvm/versions/node/*/bin/node; do [ -x "$c" ] && RUNTIME=$c; done; fi; if [ -z "$RUNTIME" ] && [ -n "$SHELL" ]; then for f in -ic -lic; do RUNTIME=$("$SHELL" $f 'printf __ALMA_RT__; node -p process.execPath || bun -p process.execPath' </dev/null 2>/dev/null | sed -n 's/^.*__ALMA_RT__//p' | tail -n 1); case "$RUNTIME" in /*) [ -x "$RUNTIME" ] && break ;; esac; RUNTIME=; done; fi`;

/**
 * Installs a private Node into ~/.cache/astra-app/node on a host that has none
 * (FIND_RUNTIME looks there first, so any node of the user's own still wins),
 * the way VS Code puts its server on a remote: nothing system-wide, no root.
 * A fresh cloud box (Discord: Lifesign, an Aliyun ECS) had no node, and the
 * file panel and every file tool failed until one was installed by hand.
 * nodejs.org first, then npmmirror for hosts in mainland China; Node 16 for a
 * glibc too old for 22 (CentOS 7). Each copy must run before it is kept, so a
 * musl host (Alpine) ends with exit 97 and the no-runtime message stands.
 * Mirrored byte for byte by server-go (provisionRuntime). Quoting as above.
 */
export const PROVISION_RUNTIME = `D="$HOME"/.cache/astra-app; "$D"/node/bin/node -v >/dev/null 2>&1 && exit 0; case "$(uname -s)-$(uname -m)" in Linux-x86_64) P=linux-x64 ;; Linux-aarch64|Linux-arm64) P=linux-arm64 ;; Darwin-arm64) P=darwin-arm64 ;; Darwin-x86_64) P=darwin-x64 ;; *) exit 96 ;; esac; mkdir -p "$D" || exit 97; T="$D"/node.tmp.$$; for V in v22.12.0 v16.20.2; do for B in https://nodejs.org/dist https://npmmirror.com/mirrors/node; do U=$B/$V/node-$V-$P.tar.gz; rm -rf "$T"; mkdir -p "$T"; if { curl -fsSL --connect-timeout 15 --max-time 240 "$U" 2>/dev/null || wget -qO- -T 60 "$U" 2>/dev/null; } | tar -xzf - -C "$T" --strip-components=1 2>/dev/null && "$T"/bin/node -v >/dev/null 2>&1; then rm -rf "$D"/node; mv "$T" "$D"/node && exit 0; fi; done; done; rm -rf "$T"; exit 97`;
