---
title: Update your node
description: Nodes installed with the installer update themselves and roll back a release that does not work; how to turn that off, update by hand or roll back yourself.
---

New releases are listed on [GitHub](https://github.com/aisathome/aisathome/releases); each
one says what changed and whether nodes need it. The node's [local page](/node/operate/#local-ui)
also says when a newer release is out, with how to update.

## Automatic updates

A node installed with the Linux installer or the Windows installer updates itself, from the first
release that brings automatic updates on. Its updater (a service of its own: `aisathome-node-updater`)
asks the node's gateway every few hours which release is the latest, and installs a newer one only
when the release's `MANIFEST` is signed by the project's release key (kept offline, never on a server
or in the build), has not expired and is newer than the installed release. Then:

1. It waits a random time, up to four hours, so that the network's nodes do not all update at once.
2. It downloads the release's installer (Windows) or bundle (Linux, the one for your card) and checks
   it against the signed manifest.
3. It pauses the node for new requests and waits until the ones it is serving have finished (at most
   15 minutes).
4. It runs the new release's own installer, which keeps the node's token, settings, model and
   counters, as an update by hand does.
5. The new release runs the speed test and must connect to the gateway within 30 minutes. If it
   does not, the updater **rolls back** to the release before and does not install that release by
   itself again; the local page and `aisathome-node updater status` say why.

It does not install a release that changes the model your node serves (a large download) or that needs
a step it does not know: the local page says so, and you update by hand (below). One exception: when a
release changes the network's default model and says its installers carry out the move, a node that
serves the default (you never chose a model family) moves to the new one by itself if its card has a tier
of the new model and the disk has room for its files; it then allows up to three hours before it rolls
back. If not, it waits for an update by hand. A node you stopped is not updated
until it runs again. Nodes in containers and BOINC tasks are not updated this way, nor a Windows node
installed outside Program Files. On Linux the update writes a new node.json, as an update by hand without
options does: if you installed with a node.json of your own (`--node-config`), turn automatic updates off.

| | Linux | Windows (an administrator's terminal) |
|---|---|---|
| What it did and plans | `sudo aisathome-node updater status` | `& "$env:ProgramFiles\AIsAtHome\aisathome-node.exe" updater status` |
| Turn it off (or `on` again) | `sudo aisathome-node updater off` | `& "$env:ProgramFiles\AIsAtHome\aisathome-node.exe" updater off` |
| Update now, without the wait | `sudo aisathome-node updater now` | `& "$env:ProgramFiles\AIsAtHome\aisathome-node.exe" updater now` |
| Roll back the last update | `sudo aisathome-node-rollback` | `& "$env:ProgramFiles\AIsAtHome\aisathome-node.exe" rollback` |

The setting is kept across updates. A rollback installs the release before the current one again;
run it again to go forward. The updater's log: `journalctl -u aisathome-node-updater` and
`/var/lib/aisathome-node-updater/install.log` on Linux, `updates\updater.log` in the program folder on
Windows.

**Updating a 24 GB Linux node to v0.7.0 turns MTP on**, also on a node where an earlier installer
stored `off`: installers before v0.7.0 stored `off` for every node that made no choice, so the new
installer reads it as no choice. MTP (speculative decoding with the model's multi-token-prediction
head) makes the node write about 1.7-1.9x faster, adds a 1.4 GB download and needs 21,000 MiB free on
the card; without the room the node runs without it and the installer says why. To keep it off, run
the installer with `--speculation off` (or `none`); that choice is remembered on later updates. See
[model settings](/node/presets/#speculative-decoding-mtp).

Also from v0.7.0 on Linux: the engine (`llama-server`) runs as its own user, `aisathome-llama`, which
now owns `/var/lib/aisathome-node/models` (scripts of your own that read that folder need to allow
for it), and the installer puts the uninstaller at `/usr/local/sbin/aisathome-node-uninstall`.

**From v0.6.0, a node token works only with the gateway that issued it.** Every token the node
gets from v0.6.0 on carries a record of that gateway; a token from an earlier release has none, so
the agent no longer uses it. A node installed before v0.6.0 is therefore **linked again** on its
update to v0.6.0: it gets a new node token and a new node id on your account. Later updates keep
the token.

## By hand, with the installer (systemd)

The one-line install updates a node that is there already:

```bash
curl -fsSL https://aisathome.org/node.sh | sh
```

It finds the installed node, says **Existing node found: updating it, keeping its settings** with the
installed and the new version, runs the installer's checks and asks before it changes anything. Then
it runs the new release's installer as an update: the node keeps its token (linked to your account
or without one), its node id and gateway, the model, the local password, the counters and whether it
starts at boot; the update never makes it a node without an account by itself. A node installed
before v0.6.0 is linked again (below): the installer asks at your terminal.

**By hand**, to read each step first: download the new bundle, check it and run its installer:

```bash
base=https://github.com/aisathome/aisathome/releases/latest/download
curl -fLO $base/aisathome-node-bundle-linux-amd64.tar.xz && curl -fLO $base/SHA256SUMS \
  && grep ' aisathome-node-bundle-linux-amd64.tar.xz$' SHA256SUMS | sha256sum -c - \
  && tar -xJf aisathome-node-bundle-linux-amd64.tar.xz && cd aisathome-node-bundle-linux-amd64 \
  && sudo ./install.sh && aisathome-node status
```

The one-line install takes the bundle for the machine's card again at every update. By hand, a
card older than the RTX 30 series (compute capability 7.0, 7.5 or 8.0) updates with the bundle it
was installed from: `aisathome-node-bundle-linux-amd64-cuda-old` for
`aisathome-node-bundle-linux-amd64` in the commands above
([which bundle](/node/install/#1-download-and-check)).

**A node installed before v0.6.0:** the installer moves its token aside (to
`/etc/aisathome-node/token.env.unlinked`) and asks **Link this node to your account? [Y/n]**:
answer **y** (installers before v0.7.0 ask for a node token: press **Enter**), and the update ends
with linking the node to your account, as at a [first install](/node/install/#3-link-it-to-your-account):
open the link it prints in your browser, sign in, check the code and approve (`--link` skips the
question). The node gets a new node token and a new node id; press **This is my machine** on it
under **Your nodes** on your [account page](/account). The old node stays listed there.

**A node installed with v0.6.0 or later:** the installer keeps the installed token without asking
(installers before v0.7.0 ask: press Enter to keep it); `--keep-token` (`sudo ./install.sh
--keep-token`) says so for scripts. `--keep-token` stops with a
message when the installed token has no record of its gateway, or another gateway's; link the node
then (`--link`).

The installer keeps:

- the gateway, the node id and the engine address (`upstream`, from `/etc/aisathome-node/node.json`),
  and the token when it is kept (above); pass `--node-id` or `--gateway-url` to change the first two;
- the model, which it checks again (about a minute); a release that pins another model
  downloads it (v0.3.0: `UD-IQ4_XS`, 14.3 GB, replaces `UD-Q4_K_M`; v0.4.0: a 16 GB
  card's tier runs `UD-Q3_K_XL`, 13.1 GB, in its place; the old file is replaced once the new
  one is verified, so you need about 16 GB free in `/var/lib` for the update);
- the local UI's password, its port or `off` (unless you give `UI_PORT`), the counters and whether
  the node starts at boot.

It checks the card for its [tier](/node/presets/) again (the memory your running node
holds counts as free), replaces the binaries and the services, then restarts the node and
runs the speed test before it connects again. The node is offline for a
few minutes while the model loads again and the speed test runs, and an answer it is writing at that moment is cut
off. To avoid that, **Pause** it in the [local UI](/node/operate/#local-ui) first, wait until
no request is in flight, update, then **Resume**: a pause lasts across restarts. (The automatic
updater does this itself.)

Two things are not kept. If you wrote other settings into `node.json` yourself, pass
`--node-config` again. If you installed with settings in the environment (such as
`CTX_PER_SLOT=65536`), set them again.

`aisathome-node -version` prints the installed version. The local UI shows it too, and so
does **Your nodes** on your [account page](/account) while the node is connected.

If you [built llama.cpp yourself](/node/install/#build-it-yourself), rebuild it if the
release notes say so, and run the installer as you did at first, for example with
`--node-release latest`: a node installed before v0.6.0 is linked again (above); a later one keeps
its token with `--keep-token`.

## By hand, on Windows

Download the newer installer from [Install on Windows](/node/windows/) (you can
[check it](/node/windows/#check-the-download) there) and run it over the installed one. It
keeps the settings, the local password and the node's state, and closes the tray icon while it
updates. A node set up with v0.6.0 or later keeps its token too.

A node set up before v0.6.0 does not connect after the update: its token has no record of the
gateway that issued it. The node's page asks for the setup again; in its last step, **Link to my
account** links the node in your browser (it gets a new node token and a new node id; press **This
is my machine** on it on your account page).

## Without systemd (containers)

A node in a container, for example on a rented GPU, does not use the installer. Update it by
swapping the bundle directory:

1. Download the new bundle and check it against `SHA256SUMS` (above), then unpack it next to
   the old one.
2. Stop `aisathome-node` and `llama-server`.
3. Move the old directory aside and put the new one in its place (or point your start
   script at the new one).
4. Start both again, as before, and check that the node connects.

`node.json`, the token and the model live outside the bundle, so they stay as they are.
Keep the old directory until the node has connected, so you can go back.

From v0.6.0 the agent uses a token only together with the gateway that issued it. If your start
script passes the token in `AISATHOME_NODE_TOKEN`, pass that gateway beside it in
`AISATHOME_TOKEN_GATEWAY` (`wss://api.aisathome.org/v1/node/connect` for a token from
aisathome.org); a token in `node.json` needs `token_gateway` beside it. It must be the same address
as the config's `gateway_url`. Without it the agent does not start and says why.

From v0.4.0 the agent exits with an error when it has had no working link to the gateway for
5 minutes (see [Troubleshooting](/node/operate/#troubleshooting)), so your start script must
start it again whenever it exits, for example in a loop with a pause of a few seconds.
