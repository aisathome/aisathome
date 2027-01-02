#!/usr/bin/env bash
# The installer-to-agent handoff, end to end: the real install.sh installs the real aisathome-node
# (built from this repository) against stand-in gateways, and the tests check what it leaves in
# /etc/aisathome-node, what the node service was told to do and in which order, which gateway got
# which token, and that the agent itself accepts what was written. Scenarios: a fresh install that
# links, a same-gateway upgrade, a gateway change, a token without its issuer record, an interrupted
# link, the moved-aside token given again, --anonymous over a token, the update the one-line install runs
# (no account option, at a terminal) over a linked node, one without an account and one from before
# v0.6.0, a dry run, the node binary override (one older than the installer is refused), and an engine
# check that fails after the files are installed (speed test, no GPU) on a first install and on updates.
#
# It runs in a sandbox that cannot touch this machine's node: a user namespace (root inside, this
# user outside), a private mount namespace (/etc is a copy made of links with its own empty
# aisathome-node and systemd/system folders; /opt, /var/lib, /usr/local and /run are empty tmpfs)
# and a network namespace with only its own loopback (the stand-in llama-server on 127.0.0.1:8000
# is not this machine's). systemctl, nvidia-smi and the account commands are stand-ins first on PATH.
#
#   ./node/packaging/linux/handoff_test.sh
#
# Needs Go (to build aisathome-node), unshare (util-linux), ip (iproute2) and python3. Without
# unprivileged user namespaces it skips, unless AISATHOME_HANDOFF_REQUIRED=1 (CI).
#
# SPDX-License-Identifier: Apache-2.0
set -uo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
repo="$(cd "$here/../../.." && pwd)"

if [[ "${AISATHOME_HANDOFF_NS:-}" != 1 ]]; then
  skip() {
    if [[ "${AISATHOME_HANDOFF_REQUIRED:-}" = 1 ]]; then echo "handoff_test: $1" >&2; exit 1; fi
    echo "handoff_test: skipped: $1"; exit 0
  }
  command -v unshare >/dev/null || skip "no unshare"
  command -v ip >/dev/null || skip "no ip (iproute2)"
  command -v go >/dev/null || skip "no go"
  unshare -rmn true 2>/dev/null || skip "no unprivileged user namespaces (unshare -rmn)"
  tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT
  mkdir -p "$tmp/bin"
  (cd "$repo" && CGO_ENABLED=0 go build -o "$tmp/bin/aisathome-node" ./node/cmd/aisathome-node) || { echo "handoff_test: go build failed" >&2; exit 1; }
  AISATHOME_HANDOFF_NS=1 HANDOFF_TMP="$tmp" unshare -rmn --propagation private bash "$0"
  exit $?
fi

# ---- Inside the sandbox ------------------------------------------------------------------------
tmp="$HANDOFF_TMP"
exec </dev/null # no test reads this terminal by accident: input is given per call
die() { echo "handoff_test: $1" >&2; exit 1; }
[[ $EUID -eq 0 ]] || die "not root inside the user namespace"
ip link set lo up || die "cannot bring up the sandbox's loopback"
[[ -z "$(ip route show default 2>/dev/null)" ]] || die "the sandbox has a default route"

# /etc: links to this machine's entries (through a read-only view of the real /etc at $tmp/host-etc),
# except aisathome-node (absent: a fresh machine) and systemd (its own, with an empty system/ for the
# units). Then the folders the installer writes.
sandbox_etc() {
  local h="$tmp/host-etc" e="$tmp/etc" f
  mkdir -p "$h"
  # shellcheck disable=SC2015 # die if either mount fails
  mount --bind /etc "$h" && mount -o remount,bind,ro "$h" || die "cannot mount a view of /etc"
  rm -rf "$e"; mkdir -p "$e/systemd/system"
  for f in "$h"/* "$h"/.[!.]*; do
    [[ -e "$f" || -L "$f" ]] || continue
    case "${f##*/}" in aisathome-node|systemd) continue ;; esac
    ln -s "$f" "$e/${f##*/}"
  done
  for f in "$h"/systemd/*; do [[ "${f##*/}" = system ]] || ln -s "$f" "$e/systemd/${f##*/}"; done
  touch "$e/.handoff-sandbox"
}
sandbox_etc
mount --bind "$tmp/etc" /etc || die "cannot mount the sandbox's /etc"
for d in /opt /var/lib /usr/local /run; do mount -t tmpfs tmpfs "$d" || die "cannot mount a tmpfs on $d"; done
[[ -e /etc/.handoff-sandbox && ! -e /etc/aisathome-node && -z "$(ls -A /etc/systemd/system)" && ! -e /run/dbus ]] ||
  die "the sandbox's folders are not in place"

# ---- Stand-ins -----------------------------------------------------------------------------------
st="$tmp/state"; mkdir -p "$st" "$tmp/stubs"
# systemctl: the node's and llama's ActiveState in $st/<unit>.state. stop/start/restart of the node are
# logged with where the token and the gateway are at that moment. A start of the node honours the unit's
# ConditionFileNotEmpty=token.env and its Requires= (llama starts with it). enable/disable are logged in $st/enable.log; disable --now also stops.
cat > "$tmp/stubs/systemctl" <<'SH'
#!/usr/bin/env bash
st="$HANDOFF_STATE"
gw() { python3 -c 'import json,sys
try: print(json.load(open(sys.argv[1])).get("gateway_url",""))
except Exception: print("")' /etc/aisathome-node/node.json; }
where() { echo "token.env:$([[ -s /etc/aisathome-node/token.env ]] && echo here || echo none) gw:$(gw)"; }
now=0; [[ " $* " != *" --now "* ]] || now=1
args=(); for a in "$@"; do [[ $a == --* ]] || args+=("$a"); done
set -- "${args[@]}"
case "$1" in
  show)
    unit="${*: -1}"
    case "$*" in
      *MainPID*) echo 0 ;;
      *ActiveState*) cat "$st/$unit.state" 2>/dev/null || echo inactive ;;
      *LoadState*) [[ -e /etc/systemd/system/$unit.service ]] && echo loaded || echo not-found ;;
    esac ;;
  stop|start|restart)
    verb="$1"; shift
    # $st/start-fails: systemd refuses a start of the node (its start limit, say).
    if [[ $verb = start && " $* " == *" aisathome-node "* && -e "$st/start-fails" ]]; then
      echo "start refused aisathome-node" >> "$st/systemctl.log"; exit 1
    fi
    for u in "$@"; do
      u="${u%.service}"
      case "$u" in aisathome-node|aisathome-llama) ;; *) continue ;; esac
      [[ $u = aisathome-node ]] && echo "$verb $u $(where)" >> "$st/systemctl.log"
      if [[ $u = aisathome-llama && $verb = restart ]]; then
        flock -n /etc/aisathome-node/node.lock true && echo "llama-restart free" >> "$st/lock.log" || echo "llama-restart held" >> "$st/lock.log"
      fi
      if [[ $verb = stop ]]; then echo inactive > "$st/$u.state"
      elif [[ $u = aisathome-node && ! -s /etc/aisathome-node/token.env ]]; then echo inactive > "$st/$u.state"
      else
        echo active > "$st/$u.state"
        [[ $u != aisathome-node ]] || echo active > "$st/aisathome-llama.state" # Requires=aisathome-llama
      fi
    done ;;
  enable|disable)
    echo "$*" >> "$st/enable.log"
    if [[ $1 = disable && $now = 1 ]]; then
      for u in "${@:2}"; do
        u="${u%.service}"
        [[ $u = aisathome-node ]] && echo "stop $u $(where)" >> "$st/systemctl.log"
        echo inactive > "$st/$u.state"
      done
    fi ;;
  is-active) [[ "$(cat "$st/${2%.service}.state" 2>/dev/null)" = active ]] ;;
  is-enabled) exit 1 ;;
  status) echo "status $2: $(cat "$st/$2.state" 2>/dev/null)" ;;
  *) ;;
esac
exit 0
SH
cat > "$tmp/stubs/nvidia-smi" <<'SH'
#!/bin/sh
case "$*" in
  *memory.total*) echo "0, GPU-fake-0, NVIDIA GeForce RTX 3090, 24576, 24126" ;;
  *query-compute-apps*) ;;
  *) echo "0, NVIDIA GeForce RTX 3090, 535.183.01, 8.6" ;;
esac
SH
# journalctl: llama-server's log as $st/journal has it (none: a clean start).
# shellcheck disable=SC2016 # a stub script: its $ are for the stub
printf '#!/bin/sh\ncat "$HANDOFF_STATE/journal" 2>/dev/null\nexit 0\n' > "$tmp/stubs/journalctl"
# sleep: a twentieth of a second, whatever the installer asks (its 3-minute wait for an engine that never
# answers /health, the seconds after a restart): no check here depends on the wait.
printf '#!/bin/sh\nexec /bin/sleep 0.05\n' > "$tmp/stubs/sleep"
printf '#!/bin/sh\nexit 0\n' > "$tmp/stubs/useradd"
printf '#!/bin/sh\nexit 0\n' > "$tmp/stubs/userdel"
printf '#!/bin/sh\nexit 0\n' > "$tmp/stubs/chown"
# The service users do not exist in the sandbox (only root is mapped): id says they are root, and setpriv
# runs the command as it is. So the tests below check what the installer does about links it finds, not the
# privilege drop itself (which stops a link swapped in during the install from doing harm).
cat > "$tmp/stubs/id" <<'SH'
#!/bin/sh
case "$*" in *aisathome*) case "$1" in -u|-g) echo 0 ;; esac; exit 0 ;; esac
exec /usr/bin/id "$@"
SH
cat > "$tmp/stubs/setpriv" <<'SH'
#!/bin/sh
while [ $# -gt 0 ] && [ "$1" != "--" ]; do shift; done
shift
exec "$@"
SH
# install -o/-g: the aisathome user does not exist in the sandbox; everything else is the real install.
cat > "$tmp/stubs/install" <<'SH'
#!/usr/bin/env bash
a=(); while [[ $# -gt 0 ]]; do case "$1" in -o|-g) shift 2 ;; *) a+=("$1"); shift ;; esac; done
exec /usr/bin/install "${a[@]}"
SH
chmod +x "$tmp/stubs/"*
export PATH="$tmp/stubs:$PATH" HANDOFF_STATE="$st"

# A llama.cpp build whose llama-server says it is build 1 (so no speculation), and the model.
mkdir -p "$tmp/llama/bin"
printf '#!/bin/sh\necho "version: 1 (0000000)" >&2\n' > "$tmp/llama/bin/llama-server"; chmod +x "$tmp/llama/bin/llama-server"
head -c 200000 /dev/urandom > "$tmp/model.gguf"
model_env=(MODEL_URL="file://$tmp/model.gguf" MODEL_SHA256="$(sha256sum "$tmp/model.gguf" | cut -d' ' -f1)" MODEL_SIZE=200000)

# The stand-in llama-server on 127.0.0.1:8000: /health, and the speed test (tokens/s from $st/tps).
cat > "$tmp/llama.py" <<'PY'
import json, os, sys
from http.server import BaseHTTPRequestHandler, HTTPServer
class H(BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def reply(self, obj):
        b = json.dumps(obj).encode(); self.send_response(200); self.send_header("Content-Type", "application/json"); self.end_headers(); self.wfile.write(b)
    def do_GET(self):
        # $st/health: "bad" answers 503 (an engine that never comes up).
        try: bad = open(os.path.join(sys.argv[1], "health")).read().strip() == "bad"
        except OSError: bad = False
        if bad: self.send_response(503); self.end_headers(); return
        self.reply({"status": "ok"})
    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if self.path == "/tokenize": return self.reply({"tokens": list(range(len(body["content"].split())))})
        tps = float(open(os.path.join(sys.argv[1], "tps")).read())
        if tps < 0: self.send_response(500); self.end_headers(); return  # a generation that fails
        self.reply({"timings": {"prompt_n": len(body["prompt"]), "prompt_ms": 1000.0, "predicted_per_second": tps}})
HTTPServer(("127.0.0.1", 8000), H).serve_forever()
PY
echo 30 > "$st/tps"
python3 "$tmp/llama.py" "$st" & llama_pid=$!

# Stand-in gateways: link (approved or denied, from $st/<name>.link), register, and /v1/node/self. Each
# issues tokens of its own (nt-n-<tag>0001.<43 x tag letter>) and logs every request with its token.
cat > "$tmp/gateway.py" <<'PY'
import json, os, sys
from http.server import BaseHTTPRequestHandler, HTTPServer
name, port, st = sys.argv[1], int(sys.argv[2]), sys.argv[3]
tag = {"a": "a", "b": "b"}[name]
issued = {"nt-n-0000" + tag + "001." + tag.upper() * 43: ("n-0000" + tag + "001", False),
          "nt-a-0000" + tag + "0a1." + tag.upper() * 43: ("a-0000" + tag + "0a1", True)}
def mode(what):
    try: return open(os.path.join(st, name + "." + what)).read().strip()
    except OSError: return ""
class H(BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def reply(self, code, obj):
        b = json.dumps(obj).encode(); self.send_response(code); self.send_header("Content-Type", "application/json"); self.end_headers(); self.wfile.write(b)
    def log(self):
        tok = self.headers.get("Authorization", "").removeprefix("Bearer ")
        open(os.path.join(st, name + ".log"), "a").write(f"{self.command} {self.path} {tok or '-'}\n")
        return tok
    def do_GET(self):
        tok = self.log()
        if self.path != "/v1/node/self": return self.reply(404, {})
        if tok not in issued or mode("revoked") == tok: return self.reply(401, {"error": {"message": "unknown node token"}})
        nid, anon = issued[tok]
        self.reply(200, {"node_id": nid, "anonymous": anon, "state": "held" if anon and mode("held") else "admitted"})
    def do_POST(self):
        self.log()
        self.rfile.read(int(self.headers.get("Content-Length") or 0))
        base = f"http://127.0.0.1:{port}/link"
        if self.path == "/v1/node/link":
            return self.reply(200, {"device_code": "dev", "user_code": "ABCD-EFGH", "verification_uri": base,
                                    "verification_uri_complete": base + "?code=ABCD-EFGH", "expires_in": 60, "interval": 1})
        if self.path == "/v1/node/link/poll":
            if mode("link") == "deny": return self.reply(200, {"status": "denied"})
            return self.reply(200, {"status": "approved", "token": "nt-n-0000" + tag + "001." + tag.upper() * 43, "node_id": "n-0000" + tag + "001"})
        if self.path == "/v1/node/register":
            if mode("register") == "full": return self.reply(503, {"error": {"message": "the network takes no more nodes without an account for now"}})
            return self.reply(200, {"token": "nt-a-0000" + tag + "0a1." + tag.upper() * 43, "node_id": "a-0000" + tag + "0a1"})
        self.reply(404, {})
HTTPServer(("127.0.0.1", port), H).serve_forever()
PY
python3 "$tmp/gateway.py" a 18081 "$st" & gwa_pid=$!
python3 "$tmp/gateway.py" b 18082 "$st" & gwb_pid=$!
trap 'kill $llama_pid $gwa_pid $gwb_pid 2>/dev/null' EXIT
gwa=ws://127.0.0.1:18081/v1/node/connect gwb=ws://127.0.0.1:18082/v1/node/connect
toka="nt-n-0000a001.$(printf 'A%.0s' {1..43})" tokb="nt-n-0000b001.$(printf 'B%.0s' {1..43})"
anona="nt-a-0000a0a1.$(printf 'A%.0s' {1..43})" anonb="nt-a-0000b0a1.$(printf 'B%.0s' {1..43})"
for _ in $(seq 50); do
  curl -fs -o /dev/null http://127.0.0.1:8000/health && curl -s -o /dev/null http://127.0.0.1:18081/ && curl -s -o /dev/null http://127.0.0.1:18082/ && break
  /bin/sleep 0.1 # the real one: the stand-ins above are on PATH
done

# ---- Helpers -------------------------------------------------------------------------------------
fails=0 out="" code=0
fail() { echo "FAIL: $1"; echo "$out" | sed 's/^/    /' | tail -n 40; fails=$((fails + 1)); }
has() { [[ "$out" == *"$2"* ]] || fail "$1: missing '$2'"; }
lacks() { [[ "$out" != *"$2"* ]] || fail "$1: unexpected '$2'"; }
want_code() { [[ $code -eq $2 ]] || fail "$1: exit $code, want $2"; }
conf=/etc/aisathome-node models_dir=/var/lib/aisathome-node/models
node_bin="$tmp/bin/aisathome-node"

# fresh: a machine with nothing installed.
fresh() {
  rm -rf "$conf" /opt/aisathome-node /var/lib/aisathome-node /etc/systemd/system/aisathome-* /usr/local/bin/aisathome-node
  rm -f "$st"/*.state "$st"/*.log "$st"/*.link "$st"/*.revoked "$st"/*.held "$st"/*.register "$st/journal" "$st/health" "$st/start-fails"
  echo 30 > "$st/tps"; : > "$st/systemctl.log"
}
# seed <gateway> [<token> [<record>|-]]: an earlier install: node.json for gateway (node id box-1),
# token.env with the token recorded for <record> (default: gateway; "-": no record), units in place and
# the node running.
seed() {
  fresh
  mkdir -p "$conf" /etc/systemd/system
  printf '{\n  "node_id": "box-1",\n  "gateway_url": "%s",\n  "upstream": "http://127.0.0.1:8000"\n}\n' "$1" > "$conf/node.json"
  if [[ -n "${2:-}" ]]; then
    if [[ "${3:-}" = - ]]; then printf 'AISATHOME_NODE_TOKEN=%s\n' "$2" > "$conf/token.env"
    else printf 'AISATHOME_NODE_TOKEN=%s\nAISATHOME_TOKEN_GATEWAY=%s\n' "$2" "${3:-$1}" > "$conf/token.env"; fi
    chmod 600 "$conf/token.env"
  fi
  : > /etc/systemd/system/aisathome-node.service
  echo active > "$st/aisathome-node.state"; echo active > "$st/aisathome-llama.state"
}
# inst [VAR=value...] -- <args>: runs the installer (stdin: none unless the caller redirects it).
inst() {
  local env=()
  while [[ $# -gt 0 && "$1" != "--" ]]; do env+=("$1"); shift; done
  shift
  out="$(env UI_PORT=off "${env[@]}" "${model_env[@]}" bash "$here/install.sh" --llama-build "$tmp/llama" --node-bin "${NODE_BIN:-$node_bin}" "$@" 2>&1)"; code=$?
}
# tty_inst [<prompt> <input>]... -- <args>: the same at a terminal (a pty), typing each <input> once its
# <prompt> has appeared (after the previous one's). An input whose prompt never appears is never typed. The
# installer prints a question only once the terminal no longer echoes, so $out shows what was echoed.
cat > "$tmp/pty_run.py" <<'PY'
import os, pty, select, sys, time
args = sys.argv[1:]
cut = args.index("--")
pairs = [(args[i].encode(), args[i + 1].encode()) for i in range(0, cut, 2)]
cmd = args[cut + 1:]
pid, fd = pty.fork()
if pid == 0:
    os.execvp(cmd[0], cmd)
out, seen, status, deadline = b"", 0, None, time.time() + 600
while time.time() < deadline:
    if status is None:
        done, st = os.waitpid(pid, os.WNOHANG)
        if done:
            status = st
    ready, _, _ = select.select([fd], [], [], 0.2 if status is not None else 1)
    if not ready:
        if status is not None:
            break  # exited, and nothing more to read
        continue
    try:
        chunk = os.read(fd, 4096)
    except OSError:
        chunk = b""
    if not chunk:
        if status is None:
            status = os.waitpid(pid, 0)[1]
        break
    out += chunk
    while pairs and out.find(pairs[0][0], seen) >= 0:
        seen = out.find(pairs[0][0], seen) + len(pairs[0][0])
        os.write(fd, pairs.pop(0)[1])
sys.stdout.buffer.write(out)
if status is None:
    os.kill(pid, 9)
    print("\npty_run: timed out", flush=True)
    sys.exit(124)
sys.exit(os.waitstatus_to_exitcode(status))
PY
tty_inst() {
  local pairs=()
  while [[ $# -gt 0 && "$1" != "--" ]]; do pairs+=("$1"); shift; done
  shift
  out="$(python3 "$tmp/pty_run.py" "${pairs[@]}" -- env "${model_env[@]}" UI_PORT=off bash "$here/install.sh" --llama-build "$tmp/llama" --node-bin "$node_bin" "$@" 2>&1)"; code=$?
}
tok_env() { cat "$conf/token.env" 2>/dev/null; }
json() { python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get(sys.argv[2], ""))' "$1" "$2" 2>/dev/null; }
# token_is <name> <token> <gateway>: token.env holds exactly that token, recorded for that gateway, and
# node.json names that gateway.
token_is() {
  [[ "$(tok_env)" = "AISATHOME_NODE_TOKEN=$2"$'\n'"AISATHOME_TOKEN_GATEWAY=$3" ]] || fail "$1: token.env is $(tok_env | sed 's/=nt-\(.\{6\}\).*/=nt-\1…/' | tr '\n' ' ')"
  [[ "$(json "$conf/node.json" gateway_url)" = "$3" ]] || fail "$1: node.json names $(json "$conf/node.json" gateway_url), want $3"
  [[ "$(stat -c %a "$conf/token.env" 2>/dev/null)" = 600 ]] || fail "$1: token.env mode $(stat -c %a "$conf/token.env" 2>/dev/null)"
}
# never_sent <name> <gateway name> <token>: that gateway never saw the token.
never_sent() { ! grep -qF -- "$3" "$st/$2.log" 2>/dev/null || fail "$1: gateway $2 got a token it did not issue"; }
# agent_accepts <name>: the agent starts with the installed files (still running after 2 s, no config
# error), as its systemd unit runs it.
agent_accepts() {
  local log="$tmp/agent.log" rc
  # shellcheck disable=SC1091 # the token file the install wrote
  ( set -a; . "$conf/token.env"; set +a; AISATHOME_UI_PORT=off timeout 2 "$node_bin" -config "$conf/node.json" ) > "$log" 2>&1; rc=$?
  [[ $rc -eq 124 ]] || { out="$(cat "$log")"; fail "$1: the agent did not start with the installed files (exit $rc)"; }
}
# node_json_canonical <name>: lower-case keys, no token in node.json.
node_json_canonical() {
  python3 - "$conf/node.json" <<'PY' || fail "$1: node.json is not canonical: $(cat "$conf/node.json")"
import json, sys
def walk(v):
    if isinstance(v, dict):
        for k, x in v.items():
            assert k == k.lower(), k
            walk(x)
    elif isinstance(v, list):
        for x in v: walk(x)
c = json.load(open(sys.argv[1])); walk(c); assert "token" not in c
PY
}

# ---- Scenarios -----------------------------------------------------------------------------------

# A fresh install that links: the token from the link, recorded for its gateway; the node starts.
fresh
inst -- --link --gateway-url "$gwa" --node-id fresh-1
want_code "fresh --link" 0; has "fresh --link" "Linked: this is node n-0000a001"
token_is "fresh --link" "$toka" "$gwa"; node_json_canonical "fresh --link"
[[ "$(json "$conf/node.json" node_id)" = n-0000a001 ]] || fail "fresh --link: node id $(json "$conf/node.json" node_id)"
[[ "$(tail -n 1 "$st/systemctl.log")" = "restart aisathome-node token.env:here gw:$gwa" ]] || fail "fresh --link: node not started: $(cat "$st/systemctl.log")"
agent_accepts "fresh --link"

# A same-gateway upgrade keeps the token and gateway (--keep-token, as scripts update); the node id is the
# one the token carries.
seed "$gwa" "$toka"
inst -- --keep-token
want_code "upgrade --keep-token" 0; has "upgrade --keep-token" "keeping the installed one"
token_is "upgrade --keep-token" "$toka" "$gwa"; node_json_canonical "upgrade --keep-token"
[[ "$(json "$conf/node.json" node_id)" = n-0000a001 ]] || fail "upgrade --keep-token: node id $(json "$conf/node.json" node_id)"
[[ ! -e "$conf/token.env.unlinked" ]] || fail "upgrade --keep-token: a token was moved aside"
agent_accepts "upgrade --keep-token"
# The same at a terminal: kept without a question.
seed "$gwa" "$toka"
tty_inst "[Y/n]" $'n\r' --
want_code "upgrade at a terminal" 0; token_is "upgrade at a terminal" "$toka" "$gwa"; lacks "upgrade at a terminal" "[Y/n]"

# The update the one-line install runs on a machine with a node (site/public/node.sh: no account option, at
# a terminal; scripts/node_sh_test.sh checks that it passes exactly that). A node without an account keeps
# its token without a question, and is not registered again.
seed "$gwa" "$anona"
tty_inst "[Y/n]" $'y\r' --
want_code "node.sh update, no account" 0; token_is "node.sh update, no account" "$anona" "$gwa"
lacks "node.sh update, no account" "[Y/n]"; [[ ! -e "$conf/token.env.unlinked" ]] || fail "node.sh update, no account: a token was moved aside"
grep -q "^POST /v1/node/register" "$st/a.log" 2>/dev/null && fail "node.sh update, no account: registered again"
# A node from before v0.6.0 (a token without its record): moved aside, never sent, and the installer asks
# the link question; y links the node again.
seed "$gwa" "$toka" -
tty_inst "[Y/n]" $'y\r' --
want_code "node.sh update, before v0.6.0" 0; has "node.sh update, before v0.6.0" "Link this node to your account? [Y/n]"
token_is "node.sh update, before v0.6.0" "$toka" "$gwa"; [[ -s "$conf/token.env.unlinked" ]] || fail "node.sh update, before v0.6.0: the old token was not moved aside"
grep -q "^POST /v1/node/register" "$st/a.log" 2>/dev/null && fail "node.sh update, before v0.6.0: registered without an account"
# (The linked node, kept without a question, is "upgrade at a terminal" above.)
# A node without an account that its gateway deleted (not seen for 90 days): its token no longer works, so the
# update registers it again instead of keeping the token.
seed "$gwa" "$anona"; echo "$anona" > "$st/a.revoked"
tty_inst "[Y/n]" $'y\r' --
want_code "node.sh update, deleted" 0; has "node.sh update, deleted" "registers again without an account"
grep -q "^POST /v1/node/register" "$st/a.log" 2>/dev/null || fail "node.sh update, deleted: not registered again"
token_is "node.sh update, deleted" "$anona" "$gwa"; lacks "node.sh update, deleted" "[Y/n]"
# An update keeps what the node was installed with: the local UI turned off (UI_PORT=off at the install) and an
# engine address of its own in node.json.
seed "$gwa" "$toka"
mkdir -p /etc/systemd/system/aisathome-node.service.d
printf '[Service]\nEnvironment=AISATHOME_UI_PORT=off\n' > /etc/systemd/system/aisathome-node.service.d/local-ui.conf
python3 - "$conf/node.json" <<'PY'
import json, sys
c = json.load(open(sys.argv[1])); c["upstream"] = "http://127.0.0.1:8080"; json.dump(c, open(sys.argv[1], "w"))
PY
inst UI_PORT= -- --keep-token
want_code "update keeps the UI and upstream" 0
grep -qx "Environment=AISATHOME_UI_PORT=off" /etc/systemd/system/aisathome-node.service.d/local-ui.conf || fail "update keeps the UI and upstream: the local UI came back"
[[ ! -e /etc/systemd/system/aisathome-node-restart.path ]] || fail "update keeps the UI and upstream: the UI's units were installed"
[[ "$(json "$conf/node.json" upstream)" = http://127.0.0.1:8080 ]] || fail "update keeps the UI and upstream: upstream $(json "$conf/node.json" upstream)"
token_is "update keeps the UI and upstream" "$toka" "$gwa"
# Start at boot (--enable-at-boot, as the one-line install gives a new node): turned on only once the node has
# its token; a registration that fails leaves it off (the engine would load at every boot for nothing).
fresh
inst -- --anonymous --enable-at-boot --gateway-url "$gwa"
want_code "boot, registered" 0; grep -q "aisathome-gpu-init aisathome-llama aisathome-node" "$st/enable.log" 2>/dev/null || fail "boot, registered: not enabled: $(cat "$st/enable.log" 2>/dev/null)"
fresh; echo full > "$st/a.register"
inst -- --anonymous --enable-at-boot --gateway-url "$gwa"
want_code "boot, registration failed" 1; has "boot, registration failed" "Start at boot: not turned on"
grep -q "aisathome-llama" "$st/enable.log" 2>/dev/null && fail "boot, registration failed: enabled anyway: $(cat "$st/enable.log")"

# A fresh install at a terminal: "Link this node to your account? [Y/n]". y links in the browser, n runs the
# node without an account.
fresh
tty_inst "[Y/n]" $'y\r' -- --gateway-url "$gwa"
want_code "fresh, y at a terminal" 0; has "fresh, y at a terminal" "Link this node to your account? [Y/n]"
has "fresh, y at a terminal" "Linked: this is node n-0000a001"; has "fresh, y at a terminal" "model.gguf: 0.0 of 0.0 GB (100%)"; token_is "fresh, y at a terminal" "$toka" "$gwa"
fresh
tty_inst "[Y/n]" $'n\r' -- --gateway-url "$gwa"
want_code "fresh, n at a terminal" 0; has "fresh, n at a terminal" "You must be 18 or older"
has "fresh, n at a terminal" "This node runs without an account"; token_is "fresh, n at a terminal" "$anona" "$gwa"
# --token-stdin at a terminal: pasted, not echoed.
fresh
tty_inst "Paste the node token (input hidden):" "$tokb"$'\r' -- --gateway-url "$gwb" --token-stdin
want_code "--token-stdin at a terminal" 0; has "--token-stdin at a terminal" "Paste the node token (input hidden)"
token_is "--token-stdin at a terminal" "$tokb" "$gwb"; [[ "$out" != *"$tokb"* ]] || fail "--token-stdin at a terminal: the token was echoed"
# A token pasted at the question (the older installer asked for one there): not echoed, not kept, and the
# question comes again.
fresh
tty_inst "[Y/n]" "$tokb"$'\r' "[Y/n]" $'n\r' -- --gateway-url "$gwa"
want_code "token at the question" 0; has "token at the question" "It was not stored, and it was not shown"
[[ "$out" != *"$tokb"* && "$out" != *"${tokb#nt-?-}"* ]] || fail "token at the question: the token was echoed"
token_is "token at the question" "$anona" "$gwa"; never_sent "token at the question" a "$tokb"

# An installed node.json with two keys equal in any case: refused, as the agent refuses it.
seed "$gwa" "$toka"
printf '{"node_id": "box-1", "gateway_url": "%s", "Gateway_URL": "%s"}\n' "$gwa" "$gwb" > "$conf/node.json"
inst -- --keep-token
want_code "case-variant keys" 2; has "case-variant keys" "appears more than once"
[[ ! -s "$st/systemctl.log" && ! -e /opt/aisathome-node ]] || fail "case-variant keys: something was installed"

# A script that pipes a new token for the same gateway: it replaces the installed one.
seed "$gwa" "$toka"
inst -- <<<"$anona"
want_code "piped token" 0; token_is "piped token" "$anona" "$gwa"

# A gateway change with --link: the old token is moved aside and the node stopped before the new
# node.json; the new gateway never sees the old token; the link's token is recorded for the new gateway.
seed "$gwa" "$toka"
inst -- --link --gateway-url "$gwb"
want_code "gateway change --link" 0
token_is "gateway change --link" "$tokb" "$gwb"
[[ "$(tok_env_unlinked=$(cat "$conf/token.env.unlinked" 2>/dev/null); echo "$tok_env_unlinked")" == *"$toka"* ]] || fail "gateway change --link: the old token is not in token.env.unlinked"
[[ "$(json "$conf/node.json.unlinked" gateway_url)" = "$gwa" ]] || fail "gateway change --link: no copy of the old node.json"
[[ "$(head -n 1 "$st/systemctl.log")" = "stop aisathome-node token.env:none gw:$gwa" ]] || fail "gateway change --link: not stopped before the new node.json: $(cat "$st/systemctl.log")"
never_sent "gateway change --link" b "$toka"
agent_accepts "gateway change --link"
# --keep-token over a gateway change: refused before anything changes.
seed "$gwa" "$toka"
inst -- --keep-token --gateway-url "$gwb"
want_code "gateway change --keep-token" 2; has "gateway change --keep-token" "never sent there"
token_is "gateway change --keep-token" "$toka" "$gwa"; [[ ! -s "$st/systemctl.log" ]] || fail "gateway change --keep-token: the node was touched"

# A token without its issuer record (v0.5 and older): never kept, never sent.
seed "$gwa" "$toka" -
inst -- --keep-token
want_code "no record --keep-token" 2; has "no record --keep-token" "unrecorded gateway"
[[ "$(tok_env)" = "AISATHOME_NODE_TOKEN=$toka" && ! -e "$conf/token.env.unlinked" ]] || fail "no record --keep-token: token.env changed"
seed "$gwa" "$toka" -
inst -- --link
want_code "no record --link" 0; token_is "no record --link" "$toka" "$gwa"
[[ -s "$conf/token.env.unlinked" ]] || fail "no record --link: the unrecorded token was not moved aside"
grep -q "^GET /v1/node/self" "$st/a.log" 2>/dev/null && fail "no record --link: the gateway was asked about the unrecorded token"

# An interrupted link (denied) on a gateway change: the old token stays aside, the node stays off.
seed "$gwa" "$toka"; echo deny > "$st/b.link"
inst -- --link --gateway-url "$gwb"
want_code "denied link" 1; has "denied link" "Not linked yet, so the node is off"
[[ ! -e "$conf/token.env" && -s "$conf/token.env.unlinked" ]] || fail "denied link: the old token came back beside the new gateway"
[[ "$(json "$conf/node.json" gateway_url)" = "$gwb" ]] || fail "denied link: node.json $(json "$conf/node.json" gateway_url)"
never_sent "denied link" b "$toka"
# Stopped before its link step (the speed test fails): the old token and node.json come back, and the
# node that was on starts again.
seed "$gwa" "$toka"; echo 1 > "$st/tps"
inst MIN_DECODE_TPS=20 -- --link --gateway-url "$gwb"
want_code "stopped before linking" 1; has "stopped before linking" "the installed token and its node.json are back"
token_is "stopped before linking" "$toka" "$gwa"
[[ ! -e "$conf/token.env.unlinked" ]] || fail "stopped before linking: token.env.unlinked left"
[[ "$(tail -n 1 "$st/systemctl.log")" = "start aisathome-node token.env:here gw:$gwa" ]] || fail "stopped before linking: the node did not start again: $(cat "$st/systemctl.log")"

# The moved-aside token given again (an upgrade script piping it over a gateway change): refused.
seed "$gwa" "$toka"
inst -- --gateway-url "$gwb" <<<"$toka "
want_code "moved-aside token piped" 2; has "moved-aside token piped" "never sent there"
token_is "moved-aside token piped" "$toka" "$gwa"; never_sent "moved-aside token piped" b "$toka"

# --anonymous over a token recorded for this gateway: kept (the gateway still knows it), node updated.
seed "$gwa" "$toka"
inst -- --anonymous
want_code "--anonymous over a token" 0; has "--anonymous over a token" "keeps its token"
token_is "--anonymous over a token" "$toka" "$gwa"
grep -q "^POST /v1/node/register" "$st/a.log" 2>/dev/null && fail "--anonymous over a token: registered anyway"
# ... one the gateway no longer knows: moved aside, and the node registers.
seed "$gwa" "$toka"; echo "$toka" > "$st/a.revoked"
inst -- --anonymous
want_code "--anonymous over a revoked token" 0; has "--anonymous over a revoked token" "no longer knows"
token_is "--anonymous over a revoked token" "$anona" "$gwa"
# ... one recorded for another gateway: never asked about or sent there; the node registers.
seed "$gwb" "$toka" "$gwa"
inst -- --anonymous
want_code "--anonymous, another gateway's token" 0; token_is "--anonymous, another gateway's token" "$anonb" "$gwb"
never_sent "--anonymous, another gateway's token" b "$toka"

# A dry run changes nothing and says what the install would do.
seed "$gwa" "$toka"; cp -a "$conf" "$tmp/conf.before"
inst -- --dry-run --anonymous
want_code "dry run" 0; has "dry run" '"gateway_url": "'"$gwa"'"'; has "dry run" "account: none"
diff -r "$conf" "$tmp/conf.before" >/dev/null || fail "dry run: /etc/aisathome-node changed"
[[ ! -s "$st/systemctl.log" && ! -e /opt/aisathome-node ]] || fail "dry run: something was installed"
rm -rf "$tmp/conf.before"

# The node binary override: the given one is what is installed and what links.
fresh
inst -- --link --gateway-url "$gwa"
want_code "--node-bin" 0
cmp -s /opt/aisathome-node/bin/aisathome-node "$node_bin" || fail "--node-bin: another binary was installed"

# The writers' lock (node.lock, which aisathome-node link takes too): held from the installer's decision
# (config preflight) through its writes and the speed test, and free for the link step.
cat > "$tmp/locked-node" <<SH
#!/bin/sh
lock=/etc/aisathome-node/node.lock
if [ ! -e \$lock ]; then s=none; elif flock -n \$lock true; then s=free; else s=held; fi
echo "\$1 \$s" >> "$st/lock.log"
exec "$node_bin" "\$@"
SH
chmod +x "$tmp/locked-node"
seed "$gwa" "$toka"; rm -f "$st/lock.log"
NODE_BIN="$tmp/locked-node" inst -- --link --gateway-url "$gwb"
want_code "the writers' lock" 0
[[ "$(grep -v -e '^-features' -e '^-version' "$st/lock.log" | paste -sd, -)" = "config held,llama-restart held,link free" ]] || fail "the writers' lock: $(paste -sd, - < "$st/lock.log")"

# A retry after a link that did not finish (node.json, no token.env): it links now.
seed "$gwa"
inst -- --link
want_code "retry an unfinished link" 0; token_is "retry an unfinished link" "$toka" "$gwa"

# The permanent uninstaller and the local UI's stop and uninstall: the installer puts the uninstaller at
# /usr/local/sbin (the bundle's folder may be gone after a reboot) and a root control unit that does what
# the agent writes to its trigger (aisathome-node's ControlNode): stop, uninstall or uninstall-purge, and
# nothing else.
ctl=/var/lib/aisathome-node/node-control
fresh
inst UI_PORT=7381 -- --link --gateway-url "$gwa"
want_code "with the local UI" 0; has "with the local UI" "sudo aisathome-node-uninstall"
[[ -x /usr/local/sbin/aisathome-node-uninstall && -x /usr/local/libexec/aisathome-node-control && -s /etc/systemd/system/aisathome-node-control.path ]] ||
  fail "with the local UI: the uninstaller or the control unit is missing"
grep -qx "Environment=AISATHOME_CONTROL_TRIGGER=$ctl" /etc/systemd/system/aisathome-node.service.d/local-ui.conf || fail "with the local UI: no control trigger for the agent"
grep -qx "PathChanged=$ctl" /etc/systemd/system/aisathome-node-control.path || fail "with the local UI: the control unit watches another file"
control() { : > "$st/systemctl.log"; out="$(/usr/local/libexec/aisathome-node-control 2>&1)"; code=$?; }
echo stop > "$ctl"; control
want_code "control: stop" 0; grep -q "^stop aisathome-node " "$st/systemctl.log" || fail "control: stop did not stop the node: $(cat "$st/systemctl.log")"
for junk in "restart" "rm -rf /" "stopp" ""; do
  printf '%s\n' "$junk" > "$ctl"; control
  [[ ! -s "$st/systemctl.log" && -e /opt/aisathome-node ]] || fail "control: '$junk' did something"
done
rm -f "$ctl"; echo uninstall > "$tmp/elsewhere"; ln -s "$tmp/elsewhere" "$ctl"; control
[[ ! -s "$st/systemctl.log" && -e /opt/aisathome-node ]] || fail "control: a link to a file was followed"
rm -f "$ctl"; echo uninstall > "$ctl"; control
want_code "control: uninstall" 0; has "control: uninstall" "kept /var/lib/aisathome-node"
for f in /opt/aisathome-node "$conf" /etc/systemd/system/aisathome-node.service /etc/systemd/system/aisathome-node-control.path \
         /usr/local/libexec/aisathome-node-control /usr/local/sbin/aisathome-node-uninstall /usr/local/bin/aisathome-node; do
  [[ ! -e "$f" ]] || fail "control: uninstall left $f"
done
[[ -s /var/lib/aisathome-node/models/model.gguf ]] || fail "control: uninstall removed the model"
fresh
inst UI_PORT=7381 -- --link --gateway-url "$gwa"
echo uninstall-purge > "$ctl"; control
want_code "control: uninstall-purge" 0; [[ ! -e /var/lib/aisathome-node && ! -e /usr/local/sbin/aisathome-node-uninstall ]] || fail "control: uninstall-purge left files"

# The models folder belongs to the engine's user, which could put links in it: the installer, as root, never
# follows one. Links planted in place of the model's and the draft model's download (.part) and of the files
# themselves are deleted, and the files they point at keep their content and mode; the model ends up a
# plain file, mode 0640. --model is moved in by a rename (same filesystem) or copied (another one), which
# replaces a link and never writes through it.
victims() { for v in 1 2 3 4; do printf 'system file %s\n' "$v" > "$tmp/victim$v"; chmod 0600 "$tmp/victim$v"; done; }
victims_intact() {
  local v
  for v in 1 2 3 4; do
    [[ "$(cat "$tmp/victim$v")" = "system file $v" && "$(stat -c %a "$tmp/victim$v")" = 600 ]] || fail "$1: a link was followed (victim$v: $(stat -c %a "$tmp/victim$v"), $(head -c 40 "$tmp/victim$v"))"
  done
}
plain_0640() { [[ -f "$2" && ! -L "$2" && "$(stat -c %a "$2")" = 640 ]] || fail "$1: $2 is not a plain file with mode 0640: $(ls -l "$2" 2>&1)"; }
mkdir -p "$tmp/llama-new/bin"
printf '#!/bin/sh\necho "version: 0.9.0-dev (build 12342, commit 0fb8f1577)" >&2\n' > "$tmp/llama-new/bin/llama-server"; chmod +x "$tmp/llama-new/bin/llama-server"
head -c 50000 /dev/urandom > "$tmp/draft.gguf"
draft_env=(DRAFT_URL="file://$tmp/draft.gguf" DRAFT_SHA256="$(sha256sum "$tmp/draft.gguf" | cut -d' ' -f1)" DRAFT_SIZE=50000)
fresh; victims; mkdir -p "$models_dir"
ln -s "$tmp/victim1" "$models_dir/model.gguf.part"; ln -s "$tmp/victim2" "$models_dir/model.gguf"
ln -s "$tmp/victim3" "$models_dir/draft.gguf.part"; ln -s "$tmp/victim4" "$models_dir/draft.gguf"
out="$(env UI_PORT=off "${model_env[@]}" "${draft_env[@]}" bash "$here/install.sh" --llama-build "$tmp/llama-new" --node-bin "$node_bin" --link --gateway-url "$gwa" 2>&1)"; code=$?
want_code "planted links, download" 0; has "planted links, download" "speculation: mtp (the default"
victims_intact "planted links, download"
plain_0640 "planted links, download" "$models_dir/model.gguf"; plain_0640 "planted links, download" "$models_dir/draft.gguf"
cmp -s "$models_dir/model.gguf" "$tmp/model.gguf" || fail "planted links, download: not the model"
# --model on the same filesystem (a rename) and from another one (a copy), over a planted link.
for where in /var/lib/handoff-src "$tmp/src"; do
  fresh; victims; mkdir -p "$models_dir" "$where"
  ln -s "$tmp/victim2" "$models_dir/model.gguf"; ln -s "$tmp/victim1" "$models_dir/model.gguf.part"
  cp "$tmp/model.gguf" "$where/own.gguf"
  inst -- --link --gateway-url "$gwa" --model "$where/own.gguf"
  want_code "planted link, --model from $where" 0; victims_intact "planted link, --model from $where"
  plain_0640 "planted link, --model from $where" "$models_dir/model.gguf"
  [[ ! -e "$where/own.gguf" ]] || fail "planted link, --model from $where: the file was not moved"
done
# The state folder is the agent's (0751: the engine passes through to models/ only), models/ the engine's,
# and llama-server runs as its own user.
[[ "$(stat -c %a /var/lib/aisathome-node)" = 751 && "$(stat -c %a "$models_dir")" = 750 ]] || fail "folder modes: $(stat -c '%n %a' /var/lib/aisathome-node "$models_dir")"
# shellcheck disable=SC2015 # fail unless both lines are there
grep -qx "User=aisathome-llama" /etc/systemd/system/aisathome-llama.service && grep -qx "User=aisathome" /etc/systemd/system/aisathome-node.service ||
  fail "the engine does not run as its own user"

# The muse family (--family muse): the tier's model name and roles in node.json, the tier's engine with its own
# drafter, and the family kept in /etc/aisathome-node/model-family (readable) through an update that does not
# name one; --family qwen moves the node back, and a node that never chose one has no such file.
mkdir -p "$tmp/llama-muse/bin"
printf '#!/bin/sh\necho "version: 1.2.0-dev (build 13681, commit 5a1d2c3)" >&2\n' > "$tmp/llama-muse/bin/llama-server"; chmod +x "$tmp/llama-muse/bin/llama-server"
minst() { out="$(env UI_PORT=off "${model_env[@]}" "${draft_env[@]}" bash "$here/install.sh" --llama-build "$tmp/llama-muse" --node-bin "$node_bin" "$@" 2>&1)"; code=$?; }
models_entry() { python3 -c 'import json,sys; m=json.load(open(sys.argv[1]))["models"][0]; print(m["name"], ",".join(m["roles"]), m["ctx"])' "$conf/node.json" 2>&1; }
fresh
minst --link --gateway-url "$gwa" --family muse
want_code "muse install" 0; has "muse install" "the muse-big tier (INT4-Q4_K, 192k context)"
[[ "$(cat "$conf/model-family" 2>&1)" = muse && "$(stat -c %a "$conf/model-family")" = 644 ]] || fail "muse install: model-family $(ls -l "$conf/model-family" 2>&1)"
[[ "$(models_entry)" = "muse-glimmer-1.5-30b agent-muse 196608" ]] || fail "muse install: node.json models: $(models_entry)"
grep -q -- "--alias muse-glimmer-1.5-30b .*-ctk q8_0 .*--spec-type draft-dflash -md $models_dir/draft.gguf --spec-draft-n-max 7" <(tr -d '\\\n' < /etc/systemd/system/aisathome-llama.service) ||
  fail "muse install: engine: $(grep -A4 '^ExecStart' /etc/systemd/system/aisathome-llama.service)"
cmp -s "$models_dir/draft.gguf" "$tmp/draft.gguf" || fail "muse install: the drafter was not downloaded"
agent_accepts "muse install"
minst --keep-token
want_code "muse update" 0; [[ "$(models_entry)" = "muse-glimmer-1.5-30b agent-muse 196608" && "$(cat "$conf/model-family")" = muse ]] || fail "muse update: family not kept: $(models_entry)"
minst --keep-token --family qwen
want_code "muse to qwen" 0; [[ "$(models_entry)" = "qwen3.8-27b deep,agent 196608" && "$(cat "$conf/model-family")" = qwen ]] || fail "muse to qwen: $(models_entry), $(cat "$conf/model-family")"
grep -q -- "--spec-type draft-dflash" /etc/systemd/system/aisathome-llama.service && fail "muse to qwen: still the Muse drafter"
fresh
inst -- --link --gateway-url "$gwa"
want_code "qwen install" 0; [[ ! -e "$conf/model-family" ]] || fail "qwen install without --family: a model-family file"
[[ "$(models_entry)" = "qwen3.8-27b deep,agent 196608" ]] || fail "qwen install: $(models_entry)"
inst -- --keep-token --family muse
want_code "qwen to muse, old engine" 1; has "qwen to muse, old engine" "the muse family needs llama.cpp b13681 or newer"
[[ ! -e "$conf/model-family" ]] || fail "qwen to muse, old engine: the family was recorded"
# A switch to muse whose drafter cannot be downloaded leaves the running Qwen model in place: the drafter comes
# first, so the engine never restarts on the other family's file with the old settings.
head -c 100000 /dev/urandom > "$tmp/muse-model.gguf"
out="$(env UI_PORT=off MODEL_URL="file://$tmp/muse-model.gguf" MODEL_SHA256="$(sha256sum "$tmp/muse-model.gguf" | cut -d' ' -f1)" MODEL_SIZE=100000 \
  DRAFT_URL="file://$tmp/gone-draft.gguf" DRAFT_SHA256="$(printf 'a%.0s' {1..64})" DRAFT_SIZE=1000 \
  bash "$here/install.sh" --llama-build "$tmp/llama-muse" --node-bin "$node_bin" --keep-token --family muse 2>&1)"; code=$?
want_code "qwen to muse, drafter download fails" 1; has "qwen to muse, drafter download fails" "download failed"
cmp -s "$models_dir/model.gguf" "$tmp/model.gguf" || fail "qwen to muse, drafter download fails: the Qwen model was replaced"
[[ ! -e "$conf/model-family" ]] || fail "qwen to muse, drafter download fails: the family was recorded"
# An install that read the family before another install changed it (while it waited for the writers' lock)
# stops instead of switching the node back.
fresh
minst --link --gateway-url "$gwa" --family muse
want_code "muse, for the lock" 0
( exec 9>"$conf/node.lock"; flock 9; /bin/sleep 1.5; echo qwen > "$conf/model-family" ) &
holder=$!
/bin/sleep 0.5
minst --keep-token
wait "$holder"
want_code "family changed during the wait" 1; has "family changed during the wait" "the node's model family changed while this install waited"

# A node binary older than the installer (no config preflight): refused before anything changes, and never
# run with arguments it does not know (an old binary would start the agent on "config ..."). It stands in
# as Go's flag package does: an unknown flag is exit 2; anything else would run the agent.
cat > "$tmp/old-node" <<'SH'
#!/bin/sh
case "$1" in -version) echo "aisathome-node v0.6.0"; exit 0 ;; -features) echo "flag provided but not defined: -features" >&2; exit 2 ;; esac
echo "$*" >> "$HANDOFF_STATE/old-node.ran"; exit 0
SH
chmod +x "$tmp/old-node"
seed "$gwa" "$toka"
NODE_BIN="$tmp/old-node" inst -- --keep-token
want_code "an older --node-bin" 2; has "an older --node-bin" "has no 'config preflight'"
[[ ! -e "$st/old-node.ran" ]] || fail "an older --node-bin: it was run with: $(cat "$st/old-node.ran")"
token_is "an older --node-bin" "$toka" "$gwa"; [[ ! -s "$st/systemctl.log" && ! -e /opt/aisathome-node ]] || fail "an older --node-bin: something was installed"
NODE_BIN="$tmp/old-node" inst -- --dry-run
want_code "an older --node-bin, dry run" 2

# ---- An engine check that fails after the install ---------------------------------------------------
# The files are installed by then (no rollback of them). A first install ends stopped and disabled. An update
# keeps the node's start at boot as it was; after a slow speed test (most often another program on the GPU)
# each service is put back as it was. With no GPU (llama-server on the CPU) it ends stopped and disabled on
# an update too, so nothing runs on the CPU at the next boot. A token moved aside for the install (a gateway
# change, a token from before v0.6.0) comes back, and the node ends as it would without that.
# booted <name>: start at boot was not changed (no disable; enabling waits for the speed test).
booted() { ! grep -q "^disable" "$st/enable.log" 2>/dev/null || fail "$1: start at boot turned off: $(cat "$st/enable.log")"; }
# unbooted <name>: both services stopped and disabled.
unbooted() {
  grep -qx "disable aisathome-node aisathome-llama" "$st/enable.log" 2>/dev/null || fail "$1: not disabled: $(cat "$st/enable.log" 2>/dev/null)"
  states "$1" inactive inactive
}
# states <name> <node> <llama>: the services' ActiveState at the end.
states() {
  local n l; n="$(cat "$st/aisathome-node.state" 2>/dev/null)" l="$(cat "$st/aisathome-llama.state" 2>/dev/null)"
  [[ "$n $l" = "$2 $3" ]] || fail "$1: node $n, llama $l; want node $2, llama $3"
}
slow() { echo 5 > "$st/tps"; }

# A first install whose speed test fails: stopped and left disabled (start at boot is never turned on).
fresh; slow
inst -- --anonymous --enable-at-boot --gateway-url "$gwa"
want_code "first install, slow: stopped and disabled" 1; has "first install, slow: stopped and disabled" "so the installer stopped the node"
unbooted "first install, slow: stopped and disabled"
grep -q "^POST /v1/node/register" "$st/a.log" 2>/dev/null && fail "first install, slow: stopped and disabled: registered"
grep -q "^enable aisathome-gpu-init" "$st/enable.log" && fail "first install, slow: stopped and disabled: enabled at boot"

# A: the one-line update of a running linked node, speed test fails: running again, start at boot unchanged.
seed "$gwa" "$toka"; slow
tty_inst "[Y/n]" $'y\r' --
want_code "update, slow: running again, boot unchanged" 1; has "update, slow: running again, boot unchanged" "the node runs again as before it"
booted "update, slow: running again, boot unchanged"; states "update, slow: running again, boot unchanged" active active
token_is "update, slow: running again, boot unchanged" "$toka" "$gwa"
[[ "$(tail -n 1 "$st/systemctl.log")" = "start aisathome-node token.env:here gw:$gwa" ]] || fail "update, slow: running again, boot unchanged: $(cat "$st/systemctl.log")"
# The same for a node that was paused (both services stopped): it stays stopped, start at boot unchanged.
seed "$gwa" "$toka"; echo inactive > "$st/aisathome-node.state"; echo inactive > "$st/aisathome-llama.state"; slow
inst -- --keep-token
want_code "update of a stopped node, slow: stays stopped, boot unchanged" 1; has "update of a stopped node, slow: stays stopped, boot unchanged" "the node is stopped as it was before it"
booted "update of a stopped node, slow: stays stopped, boot unchanged"; states "update of a stopped node, slow: stays stopped, boot unchanged" inactive inactive

# C: the one-line update of a node from before v0.6.0 (its token is moved aside), speed test fails before the
# link question: the token and its node.json come back, and the node ends as in A.
seed "$gwa" "$toka" -; slow
tty_inst "[Y/n]" $'y\r' --
want_code "update before v0.6.0, slow: token back, running again, boot unchanged" 1
booted "update before v0.6.0, slow: token back, running again, boot unchanged"; states "update before v0.6.0, slow: token back, running again, boot unchanged" active active
[[ "$(tok_env)" = "AISATHOME_NODE_TOKEN=$toka" && "$(json "$conf/node.json" node_id)" = box-1 && ! -e "$conf/token.env.unlinked" ]] ||
  fail "update before v0.6.0, slow: token back, running again, boot unchanged: token.env $(tok_env | head -c 30), node id $(json "$conf/node.json" node_id)"
[[ "$(tail -n 1 "$st/systemctl.log")" = "start aisathome-node token.env:here gw:$gwa" ]] || fail "update before v0.6.0, slow: token back, running again, boot unchanged: $(cat "$st/systemctl.log")"

# D: a gateway change that links, speed test fails: a's token and node.json come back, the node ends as in A.
seed "$gwa" "$toka"; slow
inst -- --gateway-url "$gwb" --link
want_code "gateway change, slow: token back, running again, boot unchanged" 1
booted "gateway change, slow: token back, running again, boot unchanged"; states "gateway change, slow: token back, running again, boot unchanged" active active
token_is "gateway change, slow: token back, running again, boot unchanged" "$toka" "$gwa"; never_sent "gateway change, slow" b "$toka"
[[ "$(tail -n 1 "$st/systemctl.log")" = "start aisathome-node token.env:here gw:$gwa" ]] || fail "gateway change, slow: token back, running again, boot unchanged: $(cat "$st/systemctl.log")"

# No GPU (llama-server ran on the CPU) on an update: stopped and disabled, as on a first install.
seed "$gwa" "$toka"; echo "warning: no usable GPU found, --gpu-layers option will be ignored" > "$st/journal"
inst -- --keep-token
want_code "update, no GPU: stopped and disabled" 1; has "update, no GPU: stopped and disabled" "ran on the CPU, so the installer stopped it"
unbooted "update, no GPU: stopped and disabled"; token_is "update, no GPU: stopped and disabled" "$toka" "$gwa"
# The same with a gateway change: a's token comes back, and the node is not started again (it would put
# llama-server back on the CPU).
seed "$gwa" "$toka"; echo "warning: no usable GPU found, --gpu-layers option will be ignored" > "$st/journal"
inst -- --gateway-url "$gwb" --link
want_code "gateway change, no GPU: token back, stopped and disabled" 1
unbooted "gateway change, no GPU: token back, stopped and disabled"; token_is "gateway change, no GPU: token back, stopped and disabled" "$toka" "$gwa"
grep -q "^start aisathome-node" "$st/systemctl.log" && fail "gateway change, no GPU: token back, stopped and disabled: started: $(cat "$st/systemctl.log")"
rm -f "$st/journal"

# A speed test that failed (HTTP 500 on a generation while /health answers) on an update: stopped and
# disabled, as on a first install, never back in front of the gateway.
seed "$gwa" "$toka"; echo -1 > "$st/tps"
inst -- --keep-token
want_code "update, speed test failed: stopped and disabled" 1; has "update, speed test failed: stopped and disabled" "the speed test failed"
unbooted "update, speed test failed: stopped and disabled"; token_is "update, speed test failed: stopped and disabled" "$toka" "$gwa"
grep -q "^start aisathome-node" "$st/systemctl.log" && fail "update, speed test failed: stopped and disabled: started: $(cat "$st/systemctl.log")"

# An update whose slow speed test is followed by a start that systemd refuses: it says so, not "runs again".
seed "$gwa" "$toka"; slow; touch "$st/start-fails"
inst -- --keep-token
want_code "update, slow, start refused: says it did not start" 1
has "update, slow, start refused: says it did not start" "the node did not start again: sudo systemctl start aisathome-node"
lacks "update, slow, start refused: says it did not start" "runs again"; booted "update, slow, start refused: says it did not start"

# An engine that never answers /health. Out of GPU memory on an update: stopped, start at
# boot unchanged. On a first install: stopped and disabled. llama-server that fell back to the CPU and then
# could not allocate: stopped and disabled on an update too (the no-GPU case, not out of GPU memory).
seed "$gwa" "$toka"; echo bad > "$st/health"
echo "cudaMalloc failed: out of memory" > "$st/journal"
inst -- --keep-token
want_code "update, out of GPU memory: stopped, boot unchanged" 1; has "update, out of GPU memory: stopped, boot unchanged" "ran out of GPU memory"
booted "update, out of GPU memory: stopped, boot unchanged"; states "update, out of GPU memory: stopped, boot unchanged" inactive inactive
fresh; echo bad > "$st/health"; echo "cudaMalloc failed: out of memory" > "$st/journal"
inst -- --anonymous --enable-at-boot --gateway-url "$gwa"
want_code "first install, out of GPU memory: stopped and disabled" 1; unbooted "first install, out of GPU memory: stopped and disabled"
seed "$gwa" "$toka"; echo bad > "$st/health"
printf '%s\n' "warning: no usable GPU found, --gpu-layers option will be ignored" "llama_model_load: error loading model: unable to allocate CPU buffer" > "$st/journal"
inst -- --keep-token
want_code "update, CPU fallback then out of memory: stopped and disabled" 1
has "update, CPU fallback then out of memory: stopped and disabled" "ran on the CPU, so the installer stopped it"
unbooted "update, CPU fallback then out of memory: stopped and disabled"
rm -f "$st/journal" "$st/health"; echo 30 > "$st/tps"

# ---- Releases and rollback (install.sh "Releases and rollback") ------------------------------------
# A bundle as build-release.sh packs it, in a folder of its own: each install from one makes a release folder,
# moves current to it and keeps the one before as previous; the rollback runs previous's own install.sh.
opt=/opt/aisathome-node
bundle_at() {
  rm -rf "$1"; mkdir -p "$1/bin" "$1/lib"
  cp "$here/install.sh" "$here/uninstall.sh" "$here/rollback.sh" "$1/"
  cp "$tmp/llama/bin/llama-server" "$1/bin/"; cp "$node_bin" "$1/bin/aisathome-node"
  printf '%s\n' llama_cpp_tag=b1 "compute_caps=8.6 8.9 12.0" min_driver=535.0 min_driver_cc12=570.0 cuda_version=12.8 > "$1/BUILD-INFO"
  echo "${1##*/}" > "$1/lib/libggml-test.so"   # which bundle a release's files came from
}
# binst <bundle> [VAR=value...] -- <args>: the bundle's install.sh, as a volunteer runs it.
binst() {
  local b="$1" env=(); shift
  while [[ $# -gt 0 && "$1" != "--" ]]; do env+=("$1"); shift; done
  shift
  out="$(env UI_PORT=off "${env[@]}" "${model_env[@]}" bash "$b/install.sh" "$@" 2>&1)"; code=$?
}
rollback() { out="$(env UI_PORT=off "${model_env[@]}" bash /usr/local/sbin/aisathome-node-rollback "$@" 2>&1)"; code=$?; }
cur() { readlink "$opt/current"; }
prev() { readlink "$opt/previous" 2>/dev/null || true; }
nrel() { find "$opt/releases" -mindepth 1 -maxdepth 1 -type d | wc -l; }
# src: which bundle the files of the release that runs came from.
src() { cat "$opt/lib/libggml-test.so" 2>/dev/null; }
# layout_ok <name>: bin and lib go through current to a release folder with the programs and its installer.
layout_ok() {
  [[ "$(readlink "$opt/bin")" = current/bin && "$(readlink "$opt/lib")" = current/lib && -x "$opt/bin/aisathome-node" &&
     -x "$opt/bin/llama-server" && -f "$opt/current/install.sh" && -f "$opt/lib/libggml-test.so" ]] ||
    fail "$1: layout: $(find "$opt" -maxdepth 3 -printf '%p%l ' 2>&1)"
}
bundle_at "$tmp/b1"; bundle_at "$tmp/b2"; bundle_at "$tmp/b3"; bundle_at "$tmp/b4"

fresh
binst "$tmp/b1" -- --link --gateway-url "$gwa"
want_code "releases: first install" 0; layout_ok "releases: first install"
r1="$(cur)"; [[ "$r1" == releases/* && -z "$(prev)" && "$(nrel)" = 1 && -e "$opt/$r1/.passed" && "$(src)" = b1 ]] || fail "releases: first install: current $r1, previous $(prev), $(nrel) folders"
[[ -x /usr/local/sbin/aisathome-node-rollback ]] || fail "releases: first install: no aisathome-node-rollback"
rollback --keep-token
want_code "rollback with no previous" 1; has "rollback with no previous" "no previous release"
binst "$tmp/b2" -- --keep-token
want_code "releases: update" 0; layout_ok "releases: update"; r2="$(cur)"
[[ "$r2" != "$r1" && "$(prev)" = "$r1" && "$(nrel)" = 2 && "$(src)" = b2 ]] || fail "releases: update: current $r2, previous $(prev), $(nrel) folders"
token_is "releases: update" "$toka" "$gwa"
binst "$tmp/b3" -- --keep-token
want_code "releases: second update" 0; r3="$(cur)"
[[ "$(prev)" = "$r2" && "$(nrel)" = 2 && ! -e "$opt/$r1" ]] || fail "releases: second update: previous $(prev), $(nrel) folders, $r1 still there: $([[ -e "$opt/$r1" ]] && echo yes)"

# Rollback: the previous release installs again as it was, the node keeps its token; a second one goes forward.
: > "$st/systemctl.log"
rollback --keep-token
want_code "rollback" 0; has "rollback" "Rolling back to ${r2#releases/}"; layout_ok "rollback"
[[ "$(cur)" = "$r2" && "$(prev)" = "$r3" && "$(nrel)" = 2 && "$(src)" = b2 ]] || fail "rollback: current $(cur), previous $(prev), $(nrel) folders"
token_is "rollback" "$toka" "$gwa"
grep -q "^restart aisathome-node token.env:here gw:$gwa" "$st/systemctl.log" || fail "rollback: the node was not restarted: $(cat "$st/systemctl.log")"
rollback --keep-token
want_code "rollback again" 0; [[ "$(cur)" = "$r3" && "$(prev)" = "$r2" && "$(src)" = b3 ]] || fail "rollback again: current $(cur), previous $(prev)"

# A failed update (speed test failed) keeps the last good release as previous, also when it is retried with
# another release; the release that failed is not kept.
echo -1 > "$st/tps"
binst "$tmp/b4" -- --keep-token
want_code "releases: failed update" 1; rf="$(cur)"
[[ "$(prev)" = "$r3" && ! -e "$opt/$rf/.passed" && "$(src)" = b4 ]] || fail "releases: failed update: current $rf, previous $(prev)"
binst "$tmp/b1" -- --keep-token
want_code "releases: failed update retried, fails again" 1
[[ "$(prev)" = "$r3" && ! -e "$opt/$rf" ]] || fail "releases: failed update retried: previous $(prev), $rf still there"
echo 30 > "$st/tps"
rollback --keep-token
want_code "rollback after failed updates" 0; [[ "$(cur)" = "$r3" && "$(src)" = b3 ]] || fail "rollback after failed updates: current $(cur)"
# What it rolled back to was previous; the release that failed is gone, so there is nothing left to roll back to.
[[ -z "$(prev)" ]] || fail "rollback after failed updates: previous $(prev), want none"
rollback --keep-token
want_code "rollback with nothing left" 1; has "rollback with nothing left" "no previous release"

# The kept release's installer with other programs named (--node-bin) stages a new folder, not that one.
before="$(cur)"
out="$(env UI_PORT=off "${model_env[@]}" bash "$opt/current/install.sh" --keep-token --node-bin "$node_bin" 2>&1)"; code=$?
want_code "releases: kept installer, --node-bin" 0
[[ "$(cur)" != "$before" && "$(prev)" = "$before" ]] || fail "releases: kept installer, --node-bin: current $(cur), previous $(prev)"

# A rollback across a family change: from a Muse release back to the Qwen one before it serves Qwen again and
# drops the family setting; forward again, the Muse release's installer is told its family.
bundle_at "$tmp/bm"; cp "$tmp/llama-muse/bin/llama-server" "$tmp/bm/bin/"
printf '%s\n' llama_cpp_tag=b13681 "compute_caps=8.6 8.9 12.0" min_driver=535.0 min_driver_cc12=570.0 cuda_version=12.8 model_family=muse > "$tmp/bm/BUILD-INFO"
fresh
binst "$tmp/b1" -- --link --gateway-url "$gwa"
want_code "family rollback: qwen" 0
binst "$tmp/bm" "${draft_env[@]}" -- --keep-token --family muse
want_code "family rollback: muse" 0; [[ "$(cat "$conf/model-family")" = muse && "$(src)" = bm ]] || fail "family rollback: muse not installed"
out="$(env UI_PORT=off "${model_env[@]}" "${draft_env[@]}" bash /usr/local/sbin/aisathome-node-rollback --keep-token 2>&1)"; code=$?
want_code "family rollback: back to qwen" 0
[[ "$(src)" = b1 && ! -e "$conf/model-family" && "$(models_entry)" = "qwen3.8-27b deep,agent 196608" ]] || fail "family rollback: back to qwen: $(src), $(models_entry), family $(cat "$conf/model-family" 2>&1)"
out="$(env UI_PORT=off "${model_env[@]}" "${draft_env[@]}" bash /usr/local/sbin/aisathome-node-rollback --keep-token 2>&1)"; code=$?
want_code "family rollback: forward to muse" 0
[[ "$(src)" = bm && "$(cat "$conf/model-family" 2>&1)" = muse && "$(models_entry)" = "muse-glimmer-1.5-30b agent-muse 196608" ]] || fail "family rollback: forward: $(src), $(models_entry)"

# An install from before the layout (bin/ and lib/ as plain folders) moves into releases/ as previous, which
# cannot be rolled back to.
seed "$gwa" "$toka"
mkdir -p "$opt/bin" "$opt/lib"; cp "$node_bin" "$opt/bin/aisathome-node"; cp "$tmp/llama/bin/llama-server" "$opt/bin/"
echo old > "$opt/lib/libold.so"; echo "llama_cpp_tag=b1" > "$opt/BUILD-INFO"
binst "$tmp/b1" -- --keep-token
want_code "releases: migrate" 0; layout_ok "releases: migrate"; has "releases: migrate" "cannot be rolled back to"
[[ "$(prev)" == releases/legacy-* && -f "$opt/$(prev)/lib/libold.so" && -f "$opt/$(prev)/BUILD-INFO" && ! -e "$opt/lib/libold.so" ]] ||
  fail "releases: migrate: previous $(prev): $(find "$opt/releases" -printf '%p ' 2>&1)"
before="$(cur)"
rollback --keep-token
want_code "rollback to a legacy release" 1; has "rollback to a legacy release" "has no installer of its own"
[[ "$(cur)" = "$before" ]] || fail "rollback to a legacy release: current moved to $(cur)"

# A migration cut after current pointed at the legacy folder and bin/ moved in (lib/ still a plain folder):
# the next install finishes it, keeping that folder as previous.
rm -rf "$opt"; mkdir -p "$opt/releases/legacy-cut/bin" "$opt/lib"
cp "$node_bin" "$opt/releases/legacy-cut/bin/aisathome-node"; cp "$tmp/llama/bin/llama-server" "$opt/releases/legacy-cut/bin/"
: > "$opt/releases/legacy-cut/.passed"; ln -s releases/legacy-cut "$opt/current"; echo old > "$opt/lib/libold.so"
binst "$tmp/b2" -- --keep-token
want_code "releases: cut migration" 0; layout_ok "releases: cut migration"
[[ "$(prev)" = releases/legacy-cut && -f "$opt/releases/legacy-cut/lib/libold.so" && -x "$opt/releases/legacy-cut/bin/aisathome-node" && "$(src)" = b2 ]] ||
  fail "releases: cut migration: previous $(prev): $(find "$opt/releases" -printf '%p ' 2>&1)"

if [[ $fails -gt 0 ]]; then echo "handoff: $fails failure(s)"; exit 1; fi
echo "handoff: all tests passed"
